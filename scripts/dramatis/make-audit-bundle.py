#!/usr/bin/env python3
"""Build a single-file audit bundle for the Dramatis platform.

Every part of the project is concatenated into one Markdown file with a
per-file manifest (sha256, size, line count), a component index, and a
credential-literal scan, so an auditor can read or grep the whole
codebase in one place.

The bundle contains PROPRIETARY SOURCE. It is written outside any git
working tree by default and the script refuses to write inside a
repository unless the target is already git-ignored (or --allow-in-repo
is given, which then adds the ignore rule itself).

Components (defaults):
  platform-go       the proprietary Go backend
  platform-python   memory worker + age sidecars (proprietary)
  web-client        the first-party web client
  security-toolkit  PyProtect SDK: the Python security tooling in use
  security-tests    PyProtectedDemo adversarial suite
  release-tooling   release/audit scripts in this repository
  aegis             off-host security sensor/watcher, rules, containment

The NixOS system configuration (configuration.nix, modules/, features.nix,
home.nix, hosts/) is deliberately excluded: it is deployment config, not
platform code. Add it with --include-nixos-config.

Usage:
  make-audit-bundle.py                      # default bundle
  make-audit-bundle.py --include-nixos-config
  make-audit-bundle.py --exclude-proprietary
  make-audit-bundle.py --list-components
"""

from __future__ import annotations

import argparse
import datetime as dt
import hashlib
import os
import re
import subprocess
import sys
from dataclasses import dataclass, field
from pathlib import Path

REPO_ROOT = Path(os.environ.get("REPO_ROOT", "/home/mst/nixos"))
WEB_ROOT = Path(os.environ.get("WEB_ROOT", "/home/mst/Projects/character-platform-ui"))
PYPROTECT_ROOT = Path(os.environ.get("PYPROTECT_ROOT", "/home/mst/PyProtect"))
DEMO_ROOT = Path(os.environ.get("DEMO_ROOT", "/home/mst/PyProtectedDemo"))

PRIVATE_HOMES = Path.home() / "audit"

SKIP_DIR_NAMES = {
    ".git", ".hg", ".svn", "node_modules", "vendor", "dist", "build",
    "out", "result", "result-1", "result-1-man", "result-man",
    "__pycache__", ".pytest_cache", ".mypy_cache", ".ruff_cache",
    ".hypothesis", ".venv", "venv", ".tox", ".cache", ".mypy", ".ruff",
    "artifacts", "keys", "keyvault", "test-results", "coverage",
    ".next", ".turbo", ".parcel-cache", ".gradle", "target", "bin",
    "obj", ".eggs", "site-packages", "nix-store",
}

SKIP_NAME_PREFIXES = ("result-", ".env", "id_rsa", "id_ed25519")

SKIP_FILE_SUFFIXES = {
    ".pyc", ".pyo", ".pyd", ".so", ".o", ".a", ".dylib", ".dll", ".exe",
    ".zip", ".tar", ".gz", ".xz", ".bz2", ".zst", ".7z", ".rar",
    ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".ico", ".svg",
    ".woff", ".woff2", ".ttf", ".otf", ".eot", ".mp3", ".mp4", ".wav",
    ".avi", ".mov", ".pdf", ".db", ".sqlite", ".sqlite3", ".bin", ".elf",
    ".gguf", ".onnx", ".pth", ".tar", ".safetensors", ".pt", ".lock",
}

SKIP_FILE_NAMES = {
    ".env", "credentials", "secrets", "id_rsa", "id_ed25519",
    "vault-master.secret", "vault-api.secret", "build-audit.pass",
}

SECRET_SUFFIXES = {".pem", ".key", ".secret", ".pass", ".p12", ".pfx", ".crt", ".cer"}

TEXT_SUFFIXES = {
    ".go", ".py", ".pyi", ".pyx", ".pxd", ".nix", ".ts", ".tsx", ".js",
    ".jsx", ".mjs", ".cjs", ".json", ".jsonc", ".md", ".mdx", ".sh",
    ".bash", ".zsh", ".fish", ".css", ".scss", ".sass", ".less", ".html",
    ".htm", ".sql", ".toml", ".yaml", ".yml", ".ini", ".cfg", ".conf",
    ".txt", ".po", ".patch", ".diff", ".proto", ".graphql", ".svelte",
    ".vue", ".tf", ".hcl", ".envrc", ".make", ".mk",
}

TEXT_NAMES = {
    "Makefile", "Dockerfile", "README", "LICENSE", "COPYING", "NOTICE",
    "flake.lock", "pnpm-lock.yaml", "package-lock.json", "yarn.lock",
    "Cargo.lock", "go.sum", "go.mod", ".gitignore", ".gitattributes",
    ".editorconfig", ".env.example", "AGENTS.md", "CONTRIBUTING.md",
}

LANG_BY_SUFFIX = {
    ".go": "go", ".py": "python", ".pyi": "python", ".pyx": "python",
    ".nix": "nix", ".ts": "typescript", ".tsx": "tsx", ".js": "javascript",
    ".jsx": "jsx", ".mjs": "javascript", ".cjs": "javascript",
    ".json": "json", ".jsonc": "json", ".md": "markdown", ".mdx": "markdown",
    ".sh": "bash", ".bash": "bash", ".zsh": "bash", ".css": "css",
    ".scss": "scss", ".html": "html", ".htm": "html", ".sql": "sql",
    ".toml": "toml", ".yaml": "yaml", ".yml": "yaml", ".txt": "text",
    ".po": "text", ".patch": "diff", ".diff": "diff", ".proto": "proto",
    ".graphql": "graphql", ".lock": "text", ".sum": "text", ".mod": "text",
    ".patch2": "diff",
}

MAX_FILE_BYTES = 2 * 1024 * 1024


@dataclass(frozen=True)
class Component:
    name: str
    roots: tuple[Path, ...]
    proprietary: bool
    description: str


@dataclass
class FileEntry:
    component: str
    path: Path
    display: str
    language: str
    size: int
    lines: int
    sha256: str
    text: str
    redactions: list[str] = field(default_factory=list)


@dataclass
class Skipped:
    path: str
    reason: str
    size: int = 0


@dataclass
class SecretValue:
    source: str
    value: str


SECRET_VALUE_MIN_LEN = 8
SECRET_DIR_NAMES = {"keys", "keyvault"}
SECRET_FILE_SUFFIXES = {".secret", ".pass"}
PUBLIC_SUFFIXES = {".pub", ".pub.pem"}


COMPONENTS: tuple[Component, ...] = (
    Component(
        "platform-go",
        (REPO_ROOT / "platform",),
        True,
        "Proprietary Go backend (API, store, enforcement, review portal).",
    ),
    Component(
        "platform-python",
        (
            REPO_ROOT / "memory-worker",
            REPO_ROOT / "scripts" / "age",
            REPO_ROOT / "scripts" / "agevision",
        ),
        True,
        "Proprietary Python runtime: memory worker and age-assurance sidecars.",
    ),
    Component(
        "web-client",
        (WEB_ROOT,),
        False,
        "First-party web client (TypeScript/React).",
    ),
    Component(
        "security-toolkit",
        (PYPROTECT_ROOT,),
        False,
        "PyProtect SDK: the Python security tooling used by this project.",
    ),
    Component(
        "security-tests",
        (DEMO_ROOT,),
        False,
        "PyProtectedDemo: adversarial suite exercising the security tooling.",
    ),
    Component(
        "release-tooling",
        (REPO_ROOT / "scripts" / "dramatis",),
        False,
        "Release and audit tooling in the NixOS repository.",
    ),
    Component(
        "aegis",
        (
            REPO_ROOT / "security",
            REPO_ROOT / "pkgs" / "aegis",
            REPO_ROOT / "scripts" / "aegis",
            REPO_ROOT / "modules" / "aegis.nix",
            REPO_ROOT / "modules" / "aegis-matrix.nix",
            REPO_ROOT / ".github" / "workflows" / "aegis-containment.yml",
            REPO_ROOT / "docs" / "AEGIS.md",
        ),
        True,
        "Aegis: off-host security sensor/watcher, detection rules, containment "
        "workflow, and NixOS integration.",
    ),
)

NIXOS_CONFIG_COMPONENT = Component(
    "nixos-config",
    (REPO_ROOT,),
    False,
    "NixOS system configuration (excluded by default; opt in with --include-nixos-config).",
)


def sha256_bytes(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def git_root(path: Path) -> Path | None:
    current = path.resolve()
    for candidate in [current, *current.parents]:
        if (candidate / ".git").exists():
            return candidate
    return None


def is_skipped_dir(name: str) -> bool:
    if name in SKIP_DIR_NAMES:
        return True
    return name.startswith(SKIP_NAME_PREFIXES) and name not in TEXT_NAMES


def classify(path: Path) -> tuple[bool, str]:
    """Return (include, reason)."""
    name = path.name
    lowered = name.lower()
    if name in SKIP_FILE_NAMES:
        return False, "known secret file"
    if lowered.endswith(tuple(SECRET_SUFFIXES)):
        return False, "key or certificate material"
    if any(lowered.endswith(suffix) for suffix in SKIP_FILE_SUFFIXES):
        return False, "binary or generated artifact"
    suffix = path.suffix.lower()
    if suffix in TEXT_SUFFIXES or name in TEXT_NAMES:
        return True, ""
    if not suffix and name in TEXT_NAMES:
        return True, ""
    return False, "not a text source type"


def language_for(path: Path) -> str:
    suffix = path.suffix.lower()
    if suffix in LANG_BY_SUFFIX:
        return LANG_BY_SUFFIX[suffix]
    if path.name in ("Makefile", "Dockerfile"):
        return "makefile"
    if path.name == "go.mod":
        return "gomod"
    return "text"


def collect(
    component: Component,
    skips: list[Skipped],
    secret_values: list[SecretValue],
) -> list[FileEntry]:
    entries: list[FileEntry] = []
    for root in component.roots:
        if not root.exists():
            skips.append(Skipped(str(root), "component root missing"))
            continue
        if root.is_file():
            candidates = [root]
        else:
            candidates = sorted(root.rglob("*"))
        for path in candidates:
            if path.is_dir():
                continue
            if path.is_symlink():
                skips.append(Skipped(str(path), "symlink"))
                continue
            if root.is_file():
                # Individual files are labelled from the repository root so
                # the manifest still shows where they live.
                try:
                    relative = path.relative_to(REPO_ROOT)
                except ValueError:
                    relative = Path(path.name)
            else:
                relative = path.relative_to(root)
            in_secret_dir = any(part in SECRET_DIR_NAMES for part in relative.parts[:-1])
            if in_secret_dir:
                skips.append(Skipped(str(path), "secret material directory"))
                harvest_secret_values(path, secret_values)
                continue
            if any(is_skipped_dir(part) for part in relative.parts[:-1]):
                continue
            include, reason = classify(path)
            if not include:
                skips.append(Skipped(str(path), reason))
                if reason == "key or certificate material":
                    harvest_secret_values(path, secret_values)
                continue
            try:
                data = path.read_bytes()
            except OSError as error:
                skips.append(Skipped(str(path), f"unreadable: {error}"))
                continue
            if len(data) > MAX_FILE_BYTES:
                skips.append(Skipped(str(path), f"larger than {MAX_FILE_BYTES} bytes", len(data)))
                continue
            if b"\x00" in data:
                skips.append(Skipped(str(path), "binary content", len(data)))
                continue
            text = data.decode("utf-8", errors="replace")
            lines = text.count("\n") + (1 if text and not text.endswith("\n") else 0)
            display = str(relative)
            entries.append(
                FileEntry(
                    component=component.name,
                    path=path,
                    display=display,
                    language=language_for(path),
                    size=len(data),
                    lines=lines,
                    sha256=sha256_bytes(data),
                    text=text,
                )
            )
    return entries


def harvest_secret_values(path: Path, secret_values: list[SecretValue]) -> None:
    """Record the values of excluded secret files.

    The bundle must never carry material that was excluded for being a
    secret, and the values must not reappear elsewhere in the audited
    tree either. Both checks run against these harvested values.
    """
    lowered = path.name.lower()
    if lowered.endswith(".pub") or lowered.endswith(".pub.pem"):
        return
    if not (
        path.suffix.lower() in SECRET_FILE_SUFFIXES
        or "private" in lowered
        or path.suffix.lower() == ".key"
    ):
        return
    try:
        data = path.read_text(errors="replace")
    except OSError:
        return
    for line in data.splitlines():
        candidate = line.strip()
        if len(candidate) < SECRET_VALUE_MIN_LEN:
            continue
        if candidate.startswith("-----") or candidate.startswith("#"):
            continue
        secret_values.append(SecretValue(str(path), candidate))


def redact_secret_values(
    entries: list[FileEntry],
    secret_values: list[SecretValue],
) -> list[tuple[str, str, str]]:
    """Replace excluded secret values in bundled text.

    The bundle must not carry key material even when the audited code
    merely documents it. Every replacement is recorded so the auditor
    sees where a value was withheld.
    """
    findings: list[tuple[str, str, str]] = []
    if not secret_values:
        return findings
    for entry in entries:
        for secret in secret_values:
            if secret.value in entry.text:
                entry.text = entry.text.replace(
                    secret.value, "«REDACTED:excluded-secret-value»"
                )
                entry.redactions.append(secret.source)
                findings.append(
                    (
                        entry.component,
                        f"{entry.display}: value from excluded key material "
                        f"({secret.source}) was redacted from this bundle",
                        "excluded_secret_value",
                    )
                )
    return findings


def verify_no_secret_values(path: Path, secret_values: list[SecretValue]) -> None:
    """Hard guarantee: the written bundle carries no excluded secret value."""
    if not secret_values:
        return
    data = path.read_text(errors="replace")
    for secret in secret_values:
        if secret.value in data:
            raise SystemExit(
                f"refusing to publish bundle: value from {secret.source} is "
                f"still present in {path}"
            )


def fence_for(text: str) -> str:
    longest = max((len(match) for match in re.findall(r"`+", text)), default=0)
    return "`" * max(3, longest + 1)


def load_secret_scanner():
    """Load PyProtect's scanner module standalone (stdlib only)."""
    import importlib.util

    module_path = PYPROTECT_ROOT / "src" / "pyprotect" / "compiler" / "secrets.py"
    if not module_path.is_file():
        return None
    spec = importlib.util.spec_from_file_location("pyprotect_secrets", module_path)
    if spec is None or spec.loader is None:
        return None
    module = importlib.util.module_from_spec(spec)
    sys.modules["pyprotect_secrets"] = module
    spec.loader.exec_module(module)
    return module


def scan_for_secrets(entries: list[FileEntry]) -> list[tuple[str, str, str]]:
    scanner = load_secret_scanner()
    if scanner is None:
        return []
    findings: list[tuple[str, str, str]] = []
    for entry in entries:
        for finding in scanner.scan_text(entry.text, f"{entry.component}/{entry.display}"):
            findings.append((entry.component, finding.describe(), finding.rule))
    return findings


def ensure_output_allowed(out: Path, allow_in_repo: bool) -> None:
    repo = git_root(out.parent)
    if repo is None:
        return
    ignore = repo / ".gitignore"
    ignored = False
    if ignore.is_file():
        try:
            result = subprocess.run(
                ["git", "-C", str(repo), "check-ignore", "-q", str(out)],
                capture_output=True,
                check=False,
            )
            ignored = result.returncode == 0
        except OSError:
            ignored = False
    if ignored:
        return
    if not allow_in_repo:
        raise SystemExit(
            f"refusing to write inside the git repository at {repo}: the audit\n"
            f"bundle contains proprietary source and must never be committed.\n"
            f"Write it outside the repository, or pass --allow-in-repo to add a\n"
            f".gitignore rule for it automatically."
        )
    existing = ignore.read_text().splitlines() if ignore.is_file() else []
    pattern = f"/{out.name}"
    if pattern not in existing:
        with ignore.open("a") as handle:
            if existing and existing[-1] != "":
                handle.write("\n")
            handle.write(
                f"{pattern}\n"
                f"# Audit bundles contain proprietary source; never commit them.\n"
            )
    result = subprocess.run(
        ["git", "-C", str(repo), "check-ignore", "-q", str(out)],
        capture_output=True,
        check=False,
    )
    if result.returncode != 0:
        raise SystemExit(f"failed to git-ignore {out}; aborting")


def write_bundle(
    out: Path,
    components: list[Component],
    entries: list[FileEntry],
    skips: list[Skipped],
    secret_findings: list[tuple[str, str, str]],
) -> None:
    proprietary = [c for c in components if c.proprietary]
    by_component: dict[str, list[FileEntry]] = {}
    for entry in entries:
        by_component.setdefault(entry.component, []).append(entry)

    total_lines = sum(entry.lines for entry in entries)
    total_bytes = sum(entry.size for entry in entries)
    stamp = dt.datetime.now().astimezone().strftime("%Y-%m-%d %H:%M:%S %Z")

    out.parent.mkdir(parents=True, exist_ok=True)
    try:
        os.chmod(out.parent, 0o700)
    except OSError:
        pass
    with out.open("w", encoding="utf-8") as handle:
        write = handle.write

        write("# Dramatis platform — audit bundle\n\n")
        write(
            "> **CONFIDENTIAL — CONTAINS PROPRIETARY SOURCE.**\n"
            ">\n"
            "> This file is a concatenation of project source for audit purposes.\n"
            "> It contains proprietary code"
        )
        if proprietary:
            write(
                " ("
                + ", ".join(component.name for component in proprietary)
                + ")"
            )
        write(
            ".\n"
            ">\n"
            "> Do not commit it, upload it, attach it to a public issue, or share\n"
            "> it outside the audit channel. The generator refuses to write inside\n"
            "> a git repository unless the target is git-ignored.\n\n"
        )

        write(f"Generated: {stamp}\n")
        write(f"Generator: `scripts/dramatis/make-audit-bundle.py`\n")
        write(f"Files: {len(entries)}  |  Lines: {total_lines:,}  |  "
              f"Bytes: {total_bytes:,}\n\n")

        write("## Components\n\n")
        write("| Component | Files | Lines | Proprietary | Description |\n")
        write("| --- | ---: | ---: | :---: | --- |\n")
        for component in components:
            group = by_component.get(component.name, [])
            write(
                f"| `{component.name}` | {len(group)} | "
                f"{sum(entry.lines for entry in group):,} | "
                f"{'yes' if component.proprietary else 'no'} | "
                f"{component.description} |\n"
            )
        write("\n")

        write("## Credential-literal scan\n\n")
        if not secret_findings:
            write(
                "No credential-shaped literals found (PyProtect "
                "`pyprotect.compiler.secrets` over every bundled file), and no "
                "value from excluded key material reappears in the audited code.\n\n"
            )
        else:
            write(
                f"**{len(secret_findings)} finding(s).** These are credential-shaped\n"
                "literals in the audited code; confirm each is a fixture and not a\n"
                "live secret. Findings tagged `excluded_secret_value` mark a place\n"
                "where the audited code quoted a value from an excluded key file:\n"
                "the value was redacted from this bundle and the file carries a\n"
                "redaction notice.\n\n"
            )
            for component, description, rule in secret_findings:
                write(f"- `{component}` — {description} _(rule: {rule})_\n")
            write("\n")

        write("## Manifest\n\n")
        write("| Component | File | Lines | Bytes | SHA-256 |\n")
        write("| --- | --- | ---: | ---: | --- |\n")
        for component in components:
            for entry in by_component.get(component.name, []):
                write(
                    f"| `{component.name}` | `{entry.display}` | {entry.lines} | "
                    f"{entry.size} | `{entry.sha256}` |\n"
                )
        write("\n")

        write("## Skipped files\n\n")
        if not skips:
            write("Nothing skipped.\n\n")
        else:
            write(f"{len(skips)} path(s) excluded by the generator's rules:\n\n")
            for skipped in sorted(skips, key=lambda item: item.path):
                size = f" ({skipped.size} bytes)" if skipped.size else ""
                write(f"- `{skipped.path}` — {skipped.reason}{size}\n")
            write("\n")

        write("---\n\n")
        for component in components:
            group = by_component.get(component.name, [])
            banner = " — PROPRIETARY" if component.proprietary else ""
            write(f"## Component: `{component.name}`{banner}\n\n")
            write(f"{component.description}\n\n")
            for entry in group:
                write(
                    f"### `{component.name}/{entry.display}`\n\n"
                    f"lines: {entry.lines} | bytes: {entry.size} | "
                    f"sha256: `{entry.sha256}`\n\n"
                )
                if entry.redactions:
                    write(
                        "> **Redacted:** this file mentioned a value from "
                        "excluded key material. The value was replaced with "
                        "`«REDACTED:excluded-secret-value»`.\n\n"
                    )
                fence = fence_for(entry.text)
                write(f"{fence}{entry.language}\n")
                write(entry.text)
                if entry.text and not entry.text.endswith("\n"):
                    write("\n")
                write(f"{fence}\n\n")


def main() -> int:
    parser = argparse.ArgumentParser(
        description="Combine the project into one audit bundle (Markdown).")
    parser.add_argument("--out", type=Path, default=None,
                        help="output path (default: ~/audit/dramatis-audit-<stamp>.md)")
    parser.add_argument("--include-nixos-config", action="store_true",
                        help="also bundle the NixOS system configuration")
    parser.add_argument("--exclude-proprietary", action="store_true",
                        help="omit the proprietary components")
    parser.add_argument("--allow-in-repo", action="store_true",
                        help="permit writing inside a git repository (adds a "
                             ".gitignore rule for the output)")
    parser.add_argument("--list-components", action="store_true",
                        help="print the component table and exit")
    args = parser.parse_args()

    if args.list_components:
        for component in COMPONENTS:
            print(f"{component.name:18} proprietary={component.proprietary!s:5} "
                  f"{', '.join(str(root) for root in component.roots)}")
        print(f"{NIXOS_CONFIG_COMPONENT.name:18} proprietary=False "
              f"(opt in: --include-nixos-config)")
        return 0

    components = list(COMPONENTS)
    if args.include_nixos_config:
        components.append(NIXOS_CONFIG_COMPONENT)
    if args.exclude_proprietary:
        components = [c for c in components if not c.proprietary]

    stamp = dt.datetime.now().astimezone().strftime("%Y%m%d-%H%M%S")
    out = args.out or (PRIVATE_HOMES / f"dramatis-audit-{stamp}.md")
    out = out.expanduser()
    ensure_output_allowed(out, args.allow_in_repo)

    skips: list[Skipped] = []
    secret_values: list[SecretValue] = []
    entries: list[FileEntry] = []
    for component in components:
        found = collect(component, skips, secret_values)
        entries.extend(found)
        print(f"{component.name}: {len(found)} files", file=sys.stderr)

    findings = scan_for_secrets(entries)
    findings.extend(redact_secret_values(entries, secret_values))
    write_bundle(out, components, entries, skips, findings)
    verify_no_secret_values(out, secret_values)

    digest = sha256_bytes(out.read_bytes())
    out.with_suffix(out.suffix + ".sha256").write_text(f"{digest}  {out.name}\n")
    try:
        os.chmod(out, 0o600)
        os.chmod(out.with_suffix(out.suffix + ".sha256"), 0o600)
    except OSError:
        pass

    print(f"bundle: {out}", file=sys.stderr)
    print(f"files: {len(entries)} lines: {sum(e.lines for e in entries):,} "
          f"secret findings: {len(findings)}", file=sys.stderr)
    print(f"sha256: {digest}", file=sys.stderr)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

# pins-resolve — expand pins.nix source specs into pins-lock.nix.
#
# Spec grammar (see pins.nix header for the user-facing doc):
#   mesa-26.2.3     EXACT version (3+ components matches that version only)
#   mesa-26.2       PREFIX: highest 26.2.x ("best match"); 1-2 components
#                   name a version LINE, not a version
#   mesa26          sugar for mesa-26 (highest 26.x)
#   mesa            latest version
#   mesa-26.2*      FLOATING prefix: re-resolved to the highest 26.2.x on
#                   every `pins resolve --refresh`, gated by the pin's
#                   condition (see below)
#   mesa->=26.2     lower bound: highest version >= 26.2
#   mesa-<27        upper bound: highest version < 27
#   mesa->=26.2-<26.3   range
#   nixpkgs@2026-09-19  date snapshot (closest master rev before the date)
#   nixpkgs/<rev>  / https://…   passthrough rev or URL
#
# Resolution: the nixpkgs commit history for the package's file (see
# PKG_PATHS) provides a "pkg: old -> new" timeline; the best match picks
# the introducing commit's rev. The tarball hash comes from
# `nix flake prefetch`. Output lands in pins-lock.nix (committed, like
# flake.lock); fixed pins are never re-resolved unless their spec changes.
#
# Gating: when a glibc-compat pin re-resolves (spec change, --refresh on a
# floating pin, or --re-resolve), the candidate is verified before the lock
# is updated: the pin's gatePkg (the option its apply provides, e.g.
# config.hardware.graphics.package) is evaluated + realised against the
# provisional lock, and its depLibGlob symbol requirements are compared
# with the binary's RUNPATH glibc — the same measurement `pins check`
# makes. An incompatible candidate is rejected and the previous lock entry
# kept. --force skips the gate.
"""Resolve pins.nix source specs into pins-lock.nix."""
import argparse
import glob as globmod
import json
import os
import re
import subprocess
import sys
import time
from urllib.request import Request, urlopen

COMMITS_API = "https://api.github.com/repos/NixOS/nixpkgs/commits"
ARCHIVE_URL = "https://github.com/NixOS/nixpkgs/archive/{rev}.tar.gz"

# nixpkgs source path per package name. Extend when pinning new packages;
# unknown names must use a nixpkgs/<rev> or URL passthrough spec.
PKG_PATHS = {
    "mesa": "pkgs/development/libraries/mesa",
}


def die(msg):
    print(f"pins: {msg}", file=sys.stderr)
    sys.exit(2)


def say(msg):
    print(f"pins: {msg}", file=sys.stderr)


# ---------------------------------------------------------------- specs


def parse_spec(spec):
    """Parse a source spec into a clause dict, or die."""
    if spec.startswith("nixpkgs@"):
        return {"kind": "date", "date": spec[len("nixpkgs@"):]}
    if spec.startswith("nixpkgs/"):
        return {"kind": "rev", "rev": spec[len("nixpkgs/"):].removesuffix(".tar.gz")}
    if spec.startswith("http://") or spec.startswith("https://"):
        return {"kind": "url", "url": spec}

    # bounds: NAME-(>=A) and/or NAME-(<B), combinable with '-'
    m = re.match(r"^(?P<name>[A-Za-z][A-Za-z0-9-]*?)-(?P<rest>>=.*|<.*)$", spec)
    if m:
        tokens = m.group("rest").split("-")
        clause = {"kind": "bounds", "name": m.group("name"), "ge": None, "lt": None}
        for t in tokens:
            bm = re.fullmatch(r"(>=|<)(\d[\d.]*)", t)
            if not bm:
                die(f"bad bound '{t}' in spec '{spec}'")
            if bm.group(1) == ">=":
                clause["ge"] = bm.group(2)
            else:
                clause["lt"] = bm.group(2)
        if clause["ge"] is None and clause["lt"] is None:
            die(f"bounds spec '{spec}' has no >= or < bound")
        return clause

    # explicit separator: NAME-VERSION[*]
    # Version semantics (matching the grammar doc above): a full version
    # (3+ components) is EXACT — mesa-26.2.3 matches 26.2.3 and nothing
    # else. A 1-2 component version is a line PREFIX — mesa-26.2 means
    # "the highest 26.2.x". For a floating prefix use the trailing *
    # (mesa-26.2.3*), for arbitrary lines use bounds (mesa->=26.2.3-<26.2.4).
    m = re.match(r"^(?P<name>[A-Za-z][A-Za-z0-9-]*?)-(?P<ver>\d[\d.]*?)(?P<star>\*)?$", spec)
    if m and m.group("ver"):
        kind = "exact" if m.group("ver").count(".") >= 2 else "prefix"
        return {
            "kind": kind,
            "name": m.group("name"),
            "ver": m.group("ver"),
            "float": bool(m.group("star")),
        }
    if m:
        return {
            "kind": "latest",
            "name": m.group("name"),
            "ver": None,
            "float": bool(m.group("star")),
        }

    # sugar without separator: NAME + digits glued (mesa26) — only when the
    # whole string is NOT itself a known package name.
    if spec not in PKG_PATHS:
        m = re.match(r"^(?P<name>[A-Za-z]+?)(?P<ver>\d[\d.]*?)(?P<star>\*)?$", spec)
        if m:
            return {
                "kind": "prefix",
                "name": m.group("name"),
                "ver": m.group("ver"),
                "float": bool(m.group("star")),
            }

    # bare name (mesa, mesa*) or name* float
    m = re.match(r"^(?P<name>[A-Za-z][A-Za-z0-9-]*?)(?P<star>\*)?$", spec)
    if m:
        return {"kind": "latest", "name": m.group("name"), "ver": None,
                "float": bool(m.group("star"))}

    die(f"cannot parse source spec: '{spec}'")


def vkey(v):
    return tuple(int(x) if x.isdigit() else 0 for x in v.split("."))


def spec_matches(clause, version):
    k = vkey(version)
    if clause["kind"] == "exact":
        return k == vkey(clause["ver"])
    if clause["kind"] == "prefix":
        p = vkey(clause["ver"])
        return k[: len(p)] == p
    if clause["kind"] == "latest":
        return True
    if clause["kind"] == "bounds":
        if clause["ge"] is not None and not k >= vkey(clause["ge"]):
            return False
        if clause["lt"] is not None and not k < vkey(clause["lt"]):
            return False
        return True
    return False


# ---------------------------------------------------------------- github


def gh_json(url):
    req = Request(url, headers={
        "Accept": "application/vnd.github+json",
        "User-Agent": "pins-resolver",
    })
    tok = os.environ.get("GITHUB_TOKEN")
    if tok:
        req.add_header("Authorization", f"Bearer {tok}")
    try:
        with urlopen(req, timeout=30) as r:
            return json.load(r)
    except Exception as e:  # noqa: BLE001
        die(f"github api failed for {url}: {e}")


def version_timeline(pkg, path):
    """All versions introduced on master, newest-first, as bump entries."""
    bumps = []
    rx = re.compile(rf"^{re.escape(pkg)}: (\S+) -> (\S+?)(?: \(#\d+\))?$")
    for page in range(1, 4):
        data = gh_json(f"{COMMITS_API}?path={path}&per_page=100&page={page}")
        if not data:
            break
        for c in data:
            if "commit" not in c:
                continue
            subj = c["commit"]["message"].splitlines()[0]
            m = rx.match(subj)
            if m:
                bumps.append({
                    "version": m.group(2),
                    "rev": c["sha"],
                    "date": c["commit"]["committer"]["date"],
                })
        if len(data) < 100:
            break
    if not bumps:
        die(f"no '{pkg}: old -> new' commits found at {path} "
            f"(wrong package name or path? extend PKG_PATHS)")
    return bumps


def select_bump(clause, timeline):
    """Best-match bump entry for a clause (highest matching version)."""
    matching = [b for b in timeline if spec_matches(clause, b["version"])]
    if not matching:
        known = ", ".join(sorted({b["version"] for b in timeline}, key=vkey)[-8:])
        die(f"no version matching spec in {clause['name']} timeline; "
            f"recent versions: {known}")
    return max(matching, key=lambda b: vkey(b["version"]))


def rev_closest_before(date):
    data = gh_json(f"{COMMITS_API}?until={date}T00:00:00Z&per_page=1")
    if not data:
        die(f"no nixpkgs master commit before {date}")
    return data[0]["sha"]


# ---------------------------------------------------------------- nix


def prefetch_github_rev(rev):
    r = subprocess.run(
        ["nix", "flake", "prefetch", "--json", f"github:NixOS/nixpkgs/{rev}"],
        capture_output=True, text=True)
    if r.returncode != 0:
        die(f"prefetch failed for rev {rev}: {r.stderr.strip()[-200:]}")
    return json.loads(r.stdout)["hash"]


def prefetch_url(url):
    r = subprocess.run(["nix-prefetch-url", url], capture_output=True, text=True)
    if r.returncode != 0:
        die(f"prefetch failed for {url}: {r.stderr.strip()[-200:]}")
    h = subprocess.run(["nix", "hash", "convert", "--to", "sri",
                        f"sha256:{r.stdout.strip()}"],
                       capture_output=True, text=True)
    return h.stdout.strip()


def resolve_spec(spec):
    """spec -> lock fields (url, sha256, rev, resolvedVersion, sourceDate)."""
    clause = parse_spec(spec)
    if clause["kind"] == "date":
        rev = rev_closest_before(clause["date"])
        return {"url": ARCHIVE_URL.format(rev=rev), "sha256": prefetch_github_rev(rev),
                "rev": rev, "resolvedVersion": f"nixpkgs@{clause['date']}",
                "sourceDate": clause["date"]}
    if clause["kind"] == "rev":
        rev = clause["rev"]
        return {"url": ARCHIVE_URL.format(rev=rev), "sha256": prefetch_github_rev(rev),
                "rev": rev, "resolvedVersion": f"nixpkgs/{rev[:12]}", "sourceDate": ""}
    if clause["kind"] == "url":
        return {"url": clause["url"], "sha256": prefetch_url(clause["url"]),
                "rev": "", "resolvedVersion": "", "sourceDate": ""}

    name = clause["name"]
    if name not in PKG_PATHS:
        die(f"package '{name}' has no nixpkgs path mapping — add it to "
            f"PKG_PATHS in the pins resolver, or use a nixpkgs/<rev> spec")
    bump = select_bump(clause, version_timeline(name, PKG_PATHS[name]))
    return {"url": ARCHIVE_URL.format(rev=bump["rev"]),
            "sha256": prefetch_github_rev(bump["rev"]),
            "rev": bump["rev"], "resolvedVersion": bump["version"],
            "sourceDate": bump["date"][:10]}


# ---------------------------------------------------------------- gate


LAST_EVAL_ERROR = []


def nix_eval_raw(root, path):
    global LAST_EVAL_ERROR
    target = f"{root}.{path}"
    r = subprocess.run(["nix", "eval", "--raw", target],
                       capture_output=True, text=True)
    if r.returncode != 0:
        LAST_EVAL_ERROR = [l for l in (r.stderr or "").strip().splitlines() if l.strip()][-3:]
        return None
    return r.stdout.strip()


def eval_attr(root, attr):
    """Resolve a "config.x" / "pkgs.x" attrpath from pins.nix conventions."""
    if attr.startswith("config."):
        return nix_eval_raw(root, attr)
    if attr.startswith("pkgs."):
        return nix_eval_raw(root, attr)
    return nix_eval_raw(root, attr)


def realize(out):
    if os.path.exists(out):
        return
    r = subprocess.run(["nix", "build", "--no-link", out],
                       capture_output=True, text=True)
    if r.returncode != 0 or not os.path.exists(out):
        subprocess.run(["nix-store", "-r", out], capture_output=True, text=True)
    if not os.path.exists(out):
        die(f"could not realise store path: {out}")


def elf_glibc(binary):
    r = subprocess.run(["readelf", "-d", binary], capture_output=True, text=True)
    vs = re.findall(r"glibc-(\d+\.\d+)", r.stdout)
    return max(vs, key=vkey) if vs else None


def pkg_max_glibc(out, lib_glob):
    files = globmod.glob(os.path.join(out, lib_glob))
    if not files:
        return None
    vs = []
    for chunk in (subprocess.run(["objdump", "-T", *files],
                                 capture_output=True, text=True).stdout or "").splitlines():
        vs += re.findall(r"GLIBC_2\.(\d+)", chunk)
    vs = [f"2.{x}" for x in vs]
    return max(vs, key=vkey) if vs else None


def gate(root, pin_name, cond, gate_pkg):
    """Verify a provisional resolution is loadable by the pinned binary.
    Returns (ok, reason)."""
    if not gate_pkg:
        return False, "no gatePkg set — cannot verify automatically (use --force)"
    try:
        binary_attr = cond["binaryPkg"]
        pattern = cond["binaryPattern"].split()
        lib_glob = cond["depLibGlob"]
    except KeyError as e:
        return False, f"glibc-compat pin {pin_name} missing condition field {e}"
    bin_out = eval_attr(root, f"{binary_attr}.outPath")
    if not bin_out:
        return False, f"cannot evaluate {binary_attr}: {' | '.join(LAST_EVAL_ERROR[-1:])}"
    realize(bin_out)
    binfile = next((f"{bin_out}/bin/{c}" for c in pattern
                    if os.path.exists(f"{bin_out}/bin/{c}")), None)
    if not binfile:
        return False, f"no binary matching {pattern} under {bin_out}/bin"
    glibc_bin = elf_glibc(binfile)
    if not glibc_bin:
        return False, f"no glibc RUNPATH pin in {binfile}"
    cand_out = eval_attr(root, f"{gate_pkg}.outPath")
    if not cand_out:
        hint = ("two pins applying the same option? "
                if any(("conflict" in l.lower() or "multiple times" in l.lower())
                   for l in LAST_EVAL_ERROR)
                else "")
        return False, f"cannot evaluate {gate_pkg} ({hint}{' | '.join(LAST_EVAL_ERROR[-1:])})"
    realize(cand_out)
    glibc_cand = pkg_max_glibc(cand_out, lib_glob)
    if not glibc_cand:
        return False, f"no GLIBC symbols under {cand_out}/{lib_glob}"
    if vkey(glibc_cand) <= vkey(glibc_bin):
        return True, f"candidate needs glibc {glibc_cand} <= binary's {glibc_bin}"
    return False, (f"candidate needs glibc {glibc_cand} > binary's {glibc_bin} "
                   f"— would break the pinned binary")


# ---------------------------------------------------------------- lock


def parse_lock(path):
    if not os.path.exists(path):
        return {}
    text = open(path).read()
    entries = {}
    for m in re.finditer(r"sources\.([\w-]+) = \{(.*?)\};", text, re.S):
        fields = dict(re.findall(r'(\w+) = "([^"]*)";', m.group(2)))
        entries[m.group(1)] = fields
    return entries


def emit_lock(entries):
    lines = [
        "# Generated by `pins resolve` — do not edit by hand;",
        "# re-run `pins resolve` (or `pins resolve --refresh` for floating pins) instead.",
        "{",
    ]
    for name in sorted(entries):
        e = entries[name]
        lines.append(f"  sources.{name} = {{")
        for k in ("url", "sha256", "spec", "policy", "rev", "resolvedVersion",
                  "resolvedAt", "sourceDate"):
            if k in e:
                lines.append(f'    {k} = "{e[k]}";')
        lines.append("  };")
    lines.append("}")
    return "\n".join(lines) + "\n"


def write_lock_atomic(path, entries):
    """Write the lock via a temp file + parse-back validation + rename.

    Validation: the emitted text must parse back to exactly the entries
    handed in (same names, same url/sha256/spec) — a generation bug dies
    here instead of corrupting the lock on disk. os.replace makes the
    swap atomic, so no reader (nix eval, concurrent resolve) ever sees a
    half-written file.
    """
    text = emit_lock(entries)
    tmp = path + ".tmp"
    with open(tmp, "w") as f:
        f.write(text)
    parsed = {}
    for m in re.finditer(r"sources\.([\w-]+) = \{(.*?)\};", text, re.S):
        parsed[m.group(1)] = dict(re.findall(r'(\w+) = "([^"]*)";', m.group(2)))
    if set(parsed) != set(entries):
        die(f"internal error: lock round-trip mismatch "
            f"({sorted(parsed)} != {sorted(entries)}) — not written")
    for n, e in entries.items():
        for k in ("url", "sha256", "spec"):
            if k in e and parsed.get(n, {}).get(k) != e[k]:
                die(f"internal error: lock field {n}.{k} round-trip mismatch — not written")
    os.replace(tmp, path)


# ---------------------------------------------------------------- main


def main():
    ap = argparse.ArgumentParser(prog="pins resolve",
                                 description="Expand pins.nix source specs into pins-lock.nix")
    ap.add_argument("--refresh", action="store_true",
                    help="re-resolve floating (trailing *) pins, condition-gated")
    ap.add_argument("--force", action="store_true",
                    help="skip the compatibility gate on re-resolution")
    ap.add_argument("--re-resolve", action="append", default=[], metavar="NAME",
                    help="force re-resolution of the named pin (repeatable)")
    args = ap.parse_args()

    d = os.environ.get("NIXIFIED_DIR", os.path.expanduser("~/nixos"))
    flake = os.environ.get("NIXIFIED_FLAKE", "nixos")
    root = f"{d}#nixosConfigurations.{flake}"
    lock_path = os.path.join(d, "pins-lock.nix")
    pins_path = os.path.join(d, "pins.nix")

    if not os.path.isdir(d):
        die(f"flake directory not found: {d}")

    # pin metadata from the evaluated config (source, gatePkg, condition)
    r = subprocess.run(
        ["nix", "eval", "--json", f"{root}.config.myPins", "--apply",
         'builtins.mapAttrs (_: p: { inherit (p) source gatePkg; '
         'condition = p.condition; })'],
        capture_output=True, text=True)
    if r.returncode != 0:
        die("cannot evaluate config.myPins (is pins.nix imported and valid?)")
    pins = json.loads(r.stdout)

    lock = parse_lock(lock_path)
    # Original lock content, restored verbatim if the run aborts before
    # its final write — no partially-updated lock may survive a crash.
    original_text = open(lock_path).read() if os.path.exists(lock_path) else None
    # Complete snapshot from the start: every REGISTERED pin's existing
    # entry is present in `entries` before the loop runs, so a gating
    # eval mid-loop sees the full lock (all other pins at their previous
    # values) instead of only the pins processed so far. Pins in the lock
    # but no longer in the registry are dropped, as before.
    entries = {n: dict(lock[n]) for n in pins if n in lock}
    now = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())
    dirty = False
    finalized = False

    try:
        for name in sorted(pins):
            p = pins[name]
            spec = p.get("source") or ""
            if not spec:
                entries.pop(name, None)
                say(f"{name}: no source spec (hand-written source) — lock: skipped")
                continue

            policy = "float" if spec.endswith("*") else "fixed"
            old = lock.get(name)

            needs = (
                old is None
                or old.get("spec") != spec
                or name in args.re_resolve
                or (policy == "float" and args.refresh)
            )
            if not needs:
                continue

            try:
                res = resolve_spec(spec)
            except SystemExit as e:
                if old is not None:
                    say(f"{name}: resolution failed ({e}); keeping existing lock entry")
                    entries[name] = dict(old)
                    continue
                raise

            new = {
                "url": res["url"], "sha256": res["sha256"], "spec": spec,
                "policy": policy, "rev": res["rev"],
                "resolvedVersion": res["resolvedVersion"],
                "resolvedAt": now, "sourceDate": res["sourceDate"],
            }
            say(f"{name}: resolved '{spec}' -> {res['resolvedVersion'] or res['rev'][:12]} "
                f"@ {res['rev'][:12]}")

            cond = p.get("condition") or {}
            gate_pkg = p.get("gatePkg") or ""
            # Gate when re-resolving a glibc-compat pin (gate() itself
            # rejects "no gatePkg", preserving the must-have-gatePkg rule),
            # or on first resolution when a gatePkg is available. Matches
            # the original behavior: ungated first resolutions pass, all
            # re-resolutions must gate unless --force.
            must_gate = (not args.force and cond.get("type") == "glibc-compat"
                         and (old is not None or bool(gate_pkg)))
            if must_gate and old is not None:
                # Provisional snapshot: candidate in, everything else at
                # its current value — the gate evaluates the complete lock.
                entries[name] = new
                write_lock_atomic(lock_path, entries)
                ok, why = gate(root, name, cond, gate_pkg)
                if not ok:
                    say(f"{name}: GATE REJECTED candidate ({why}) — keeping previous lock")
                    entries[name] = dict(old)
                else:
                    say(f"{name}: gate OK ({why})")
                    dirty = True
            elif must_gate:
                # First resolution of a gated pin: the candidate must pass
                # or the pin is left unresolved (never a rejected active
                # candidate in the final lock).
                entries[name] = new
                write_lock_atomic(lock_path, entries)
                ok, why = gate(root, name, cond, gate_pkg)
                if not ok:
                    entries.pop(name, None)
                    die(f"{name}: first resolution failed the compatibility gate "
                        f"({why}); pick a different spec or use --force")
                say(f"{name}: gate OK ({why})")
                dirty = True
            else:
                entries[name] = new
                dirty = True

        write_lock_atomic(lock_path, entries)
        finalized = True
    except BaseException:
        if not finalized:
            # Abort path (gate crash, die(), Ctrl-C): put the lock back
            # exactly as it was found. A provisional write must never be
            # the last write.
            if original_text is not None:
                tmp = lock_path + ".tmp"
                with open(tmp, "w") as f:
                    f.write(original_text)
                os.replace(tmp, lock_path)
            else:
                try:
                    os.remove(lock_path)
                except FileNotFoundError:
                    pass
            say("aborted — pins-lock.nix restored to its pre-resolve state")
        raise

    say(f"wrote {lock_path}")

    if os.path.isdir(os.path.join(d, ".git")):
        subprocess.run(["git", "-C", d, "add", "pins-lock.nix"],
                       capture_output=True, text=True)
        say("git: staged pins-lock.nix (flake evaluation only sees tracked files)")
    if not dirty:
        say("nothing changed (all fixed pins match their lock entries)")
    print(f"pins-lock: {lock_path}")


if __name__ == "__main__":
    sys.exit(main())

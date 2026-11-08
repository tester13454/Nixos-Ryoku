#!/usr/bin/env bash
# Build a distributable Aegis release.
#
# Aegis is our own code, so unlike the backend this ships as source: an
# operator on a watcher VPS without the private flake still needs to read and
# audit exactly what runs. The tarball is signed with the same minisign key as
# the platform releases, and it is published to the private release repository
# so the code never has to leave the private repo to be deployed.
#
# Required environment:
#   AEGIS_VERSION        release version, e.g. 0.1.0
#   AEGIS_MINISIGN_KEY   minisign secret-key path (outside any repository)
# Optional:
#   AEGIS_SRC            source root (default: <repo>/security)
#   AEGIS_OUT            output directory (default: a temporary directory)
#   AEGIS_SKIP_SIGN      set to 1 to stage the tarball unsigned
#   SOURCE_DATE_EPOCH    reproducible archive timestamp
#   AEGIS_PYPROTECT_SRC  PyProtect checkout for the embedded-secret scan
#                        (default: $HOME/PyProtect)
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
src="${AEGIS_SRC:-$repo_root/security}"
version="${AEGIS_VERSION:?Set AEGIS_VERSION, e.g. 0.1.0}"
key="${AEGIS_MINISIGN_KEY:-}"
out="${AEGIS_OUT:-$(mktemp -d /tmp/opencode/aegis-release-XXXXXX)}"

required_tools="git tar xz sha256sum nix python3"
if [ "${AEGIS_SKIP_SIGN:-0}" != "1" ]; then
  : "${AEGIS_MINISIGN_KEY:?Set AEGIS_MINISIGN_KEY to a minisign secret key outside any repository}"
  key="$AEGIS_MINISIGN_KEY"
  required_tools="$required_tools minisign"
fi
for tool in $required_tools; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "make-aegis-release: missing required tool: $tool" >&2
    exit 1
  fi
done

if [ ! -f "$src/pyproject.toml" ] || [ ! -d "$src/aegis" ]; then
  echo "make-aegis-release: $src does not look like the Aegis source root" >&2
  exit 1
fi

case "$key" in
  "$repo_root"/*)
    echo "make-aegis-release: signing key must live outside the repository" >&2
    exit 1
    ;;
esac

case "$out" in
  "$repo_root"/*)
    echo "make-aegis-release: release output must live outside the repository" >&2
    exit 1
    ;;
esac

base="aegis-${version}"
work="$(mktemp -d /tmp/opencode/aegis-build-XXXXXX)"
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/stage/${base}" "$out"

cp -r "$src/aegis" "$work/stage/${base}/aegis"
cp -r "$src/rules" "$work/stage/${base}/rules"
cp "$src/pyproject.toml" "$work/stage/${base}/pyproject.toml"
find "$work/stage" -name '__pycache__' -type d -prune -exec rm -rf {} +
find "$work/stage" -name '*.pyc' -delete
printf '%s\n' "$version" > "$work/stage/${base}/VERSION"

# --- Embedded-secret scan (fail closed over exactly what ships) -----------
pyprotect_src="${AEGIS_PYPROTECT_SRC:-$HOME/PyProtect}"
if [ ! -f "$pyprotect_src/src/pyprotect/compiler/secrets.py" ]; then
  echo "make-aegis-release: PyProtect not found at $pyprotect_src (set AEGIS_PYPROTECT_SRC)" >&2
  exit 1
fi
export AEGIS_PYPROTECT_SECRETS="$pyprotect_src/src/pyprotect/compiler/secrets.py"
if ! python3 - "$work/stage/${base}" <<'PYEOF'
import importlib.util
import os
import sys
from pathlib import Path

spec = importlib.util.spec_from_file_location(
    "pyprotect_secrets", Path(os.environ["AEGIS_PYPROTECT_SECRETS"]))
secrets = importlib.util.module_from_spec(spec)
sys.modules["pyprotect_secrets"] = secrets
spec.loader.exec_module(secrets)
scan_text = secrets.scan_text

root = Path(sys.argv[1]).resolve()
findings = []
scanned = 0
for path in sorted(root.rglob("*")):
    if not path.is_file() or path.is_symlink():
        continue
    rel = path.relative_to(root)
    if any(part in ("__pycache__", ".pytest_cache", ".git") for part in rel.parts):
        continue
    try:
        data = path.read_bytes()
    except OSError:
        continue
    if b"\x00" in data or len(data) > 4 * 1024 * 1024:
        continue
    scanned += 1
    findings.extend(scan_text(data.decode("utf-8", errors="replace"), str(rel)))
if findings:
    for finding in findings:
        print(f"SECRET {finding.describe()}", file=sys.stderr)
    sys.exit(1)
print(f"secret-scan: {scanned} files clean")
PYEOF
then
  echo "make-aegis-release: embedded-secret scan FAILED — release aborted" >&2
  exit 1
fi

(
  cd "$work/stage"
  find "$base" -print0 | LC_ALL=C sort -z | tar --null --no-recursion \
    --owner=0 --group=0 --mtime="@${SOURCE_DATE_EPOCH:-0}" \
    -cJf "$out/${base}.tar.xz" -T -
)

# The release is intentionally source; the only artifacts that must never
# appear are VCS metadata and bytecode.
if tar -tf "$out/${base}.tar.xz" | grep -E '(^|/)\.git($|/)|\.pyc$|__pycache__' >/dev/null; then
  echo "make-aegis-release: release archive contains build/VCS artifacts" >&2
  rm -f "$out/${base}.tar.xz"
  exit 1
fi

(cd "$out" && sha256sum "${base}.tar.xz" > "${base}.tar.xz.sha256")

if [ "${AEGIS_SKIP_SIGN:-0}" = "1" ]; then
  tarball_hash="$(nix hash file --sri "$out/${base}.tar.xz")"
  cat > "$out/${base}.nix-config.txt" <<EOF
# UNSIGNED STAGED RELEASE. Sign first:
#   minisign -S -m ${out}/${base}.tar.xz -s <key> -x ${out}/${base}.tar.xz.minisig
aegisVersion = "${version}";
aegisSourceUrl = "PUT_PRIVATE_RELEASE_URL_HERE/${base}.tar.xz";
aegisSourceHash = "${tarball_hash}";
aegisSignatureUrl = "PUT_PRIVATE_RELEASE_URL_HERE/${base}.tar.xz.minisig";
aegisSignatureHash = "SIGN_THEN_NIX_HASH_FILE_HERE";
EOF
  printf 'release tarball (UNSIGNED): %s/%s.tar.xz\n' "$out" "$base"
  exit 0
fi

minisign -S -m "$out/${base}.tar.xz" -s "$key" -x "$out/${base}.tar.xz.minisig"

tarball_hash="$(nix hash file --sri "$out/${base}.tar.xz")"
signature_hash="$(nix hash file --sri "$out/${base}.tar.xz.minisig")"

cat > "$out/${base}.nix-config.txt" <<EOF
# Copy these values into the deploying watcher configuration.
aegisVersion = "${version}";
aegisSourceUrl = "PUT_PRIVATE_RELEASE_URL_HERE/${base}.tar.xz";
aegisSourceHash = "${tarball_hash}";
aegisSignatureUrl = "PUT_PRIVATE_RELEASE_URL_HERE/${base}.tar.xz.minisig";
aegisSignatureHash = "${signature_hash}";
EOF

printf 'release tarball: %s/%s.tar.xz\n' "$out" "$base"
printf 'signature: %s/%s.tar.xz.minisig\n' "$out" "$base"
printf 'config template: %s/%s.nix-config.txt\n' "$out" "$base"

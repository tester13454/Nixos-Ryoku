#!/usr/bin/env bash
# Build a distributable closed-source Dramatis backend release.
#
# Private operator tooling only. It compiles the proprietary Go source into
# hardened binaries, packages only those binaries plus release metadata, and
# signs the tarball. Source files, tests, .git metadata, and signing secrets
# are never written to the release output.
#
# Required environment:
#   DRAMATIS_SRC          private backend source directory (outside the public snapshot)
#   DRAMATIS_WORKER_BIN   compiled memory-worker directory: the
#                         lib/platform-memory-worker output of
#                         `nix build .#charplatform-memory-worker-dev`
#                         (contains the native platform-memory-worker binary
#                         plus its bundled libraries; no Python sources)
#   DRAMATIS_VERSION      release version, e.g. 0.1.0
#   DRAMATIS_MINISIGN_KEY private minisign secret-key path (outside any repository)
# Optional:
#   DRAMATIS_OUT          release output directory (default: temporary directory)
#   DRAMATIS_SKIP_SIGN    set to 1 to stage the tarball unsigned (the
#                         operator then signs it manually with the
#                         password-protected key)
#   SOURCE_DATE_EPOCH     reproducible archive timestamp
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
src="${DRAMATIS_SRC:?Set DRAMATIS_SRC to the private backend source directory}"
worker_bin="${DRAMATIS_WORKER_BIN:?Set DRAMATIS_WORKER_BIN to the compiled memory-worker directory (nix build .#charplatform-memory-worker-dev)}"
version="${DRAMATIS_VERSION:?Set DRAMATIS_VERSION, e.g. 0.1.0}"
key="${DRAMATIS_MINISIGN_KEY:?Set DRAMATIS_MINISIGN_KEY to a minisign secret key outside any repository}"
out="${DRAMATIS_OUT:-$(mktemp -d /tmp/opencode/dramatis-release-XXXXXX)}"

required_tools="go tar sha256sum nix"
if [ "${DRAMATIS_SKIP_SIGN:-0}" != "1" ]; then
  required_tools="$required_tools minisign"
fi
for tool in $required_tools; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "make-backend-release: missing required tool: $tool" >&2
    exit 1
  fi
done

case "$key" in
  "$repo_root"/*)
    echo "make-backend-release: signing key must live outside the repository" >&2
    exit 1
    ;;
esac

case "$out" in
  "$repo_root"/*)
    echo "make-backend-release: release output must live outside the repository" >&2
    exit 1
    ;;
esac

if [ ! -f "$src/go.mod" ] || [ ! -f "$src/cmd/platform/main.go" ]; then
  echo "make-backend-release: DRAMATIS_SRC does not look like the backend source tree" >&2
  exit 1
fi

if [ ! -x "$worker_bin/platform-memory-worker" ]; then
  echo "make-backend-release: DRAMATIS_WORKER_BIN must contain the compiled platform-memory-worker binary" >&2
  exit 1
fi

# The worker bundle must already be source-free (Nuitka standalone output).
if find "$worker_bin" -type f -name '*.py' -print -quit | grep -q .; then
  echo "make-backend-release: worker bundle contains Python sources" >&2
  exit 1
fi

base="charplatform-server-${version}-x86_64-linux"
work="$(mktemp -d /tmp/opencode/dramatis-build-XXXXXX)"
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/stage/bin" "$work/stage/lib/platform-memory-worker" "$work/stage/share/charplatform-server" "$out"

export CGO_ENABLED="0"
export GOFLAGS="-trimpath"
export SOURCE_DATE_EPOCH="${SOURCE_DATE_EPOCH:-0}"

go -C "$src" build -trimpath -ldflags '-s -w' -o "$work/stage/bin/platform" ./cmd/platform
if [ -f "$src/cmd/refresh-card-text/main.go" ]; then
  go -C "$src" build -trimpath -ldflags '-s -w' -o "$work/stage/bin/refresh-card-text" ./cmd/refresh-card-text
fi
cp -r "$worker_bin"/. "$work/stage/lib/platform-memory-worker/"
chmod -R u+w "$work/stage/lib/platform-memory-worker"
chmod +x "$work/stage/lib/platform-memory-worker/platform-memory-worker"
printf '%s\n' "$version" > "$work/stage/share/charplatform-server/VERSION"

tarball="$out/${base}.tar.xz"
(
  cd "$work/stage"
  find bin lib share -print0 | LC_ALL=C sort -z | tar --null --no-recursion --owner=0 --group=0 --mtime="@${SOURCE_DATE_EPOCH}" \
    -cJf "$tarball" -T -
)

# Fail closed if the archive accidentally contains source or VCS metadata.
if tar -tf "$tarball" | grep -E '(^|/)\.git($|/)|\.go$|\.py$|_test\.go$|go\.mod$|go\.sum$|(^|/)vendor(/|$)' >/dev/null; then
  echo "make-backend-release: release archive contains source artifacts" >&2
  tar -tf "$tarball" | grep -E '(^|/)\.git($|/)|\.go$|\.py$|_test\.go$|go\.mod$|go\.sum$|(^|/)vendor(/|$)' >&2 || true
  rm -f "$tarball"
  exit 1
fi

(cd "$out" && sha256sum "${base}.tar.xz" > "${base}.tar.xz.sha256")

if [ "${DRAMATIS_SKIP_SIGN:-0}" = "1" ]; then
  # Unsigned staging: the operator signs manually, e.g.
  #   minisign -S -m <tarball> -s <key>
  # then re-runs this script without DRAMATIS_SKIP_SIGN (it will reuse
  # nothing: rerun rebuilds and signs in one go), or fills in the
  # config template below after signing.
  tarball_hash="$(nix hash file --sri "$tarball")"
  cat > "$out/${base}.nix-config.txt" <<EOF
# UNSIGNED STAGED RELEASE. Sign first:
#   minisign -S -m ${tarball} -s <key> -x ${tarball}.minisig
# then paste this block with the real URL and the minisig hash.
myPlatform.release.version = "${version}";
myPlatform.release.url = "PUT_PRIVATE_RELEASE_URL_HERE/${base}.tar.xz";
myPlatform.release.hash = "${tarball_hash}";
myPlatform.release.signatureUrl = "PUT_PRIVATE_RELEASE_URL_HERE/${base}.tar.xz.minisig";
myPlatform.release.signatureHash = "SIGN_THEN_NIX_HASH_FILE_HERE";
myPlatform.release.publicKey = "PUT_MINISIGN_PUBLIC_KEY_HERE";
EOF
  printf 'release tarball (UNSIGNED): %s\n' "$tarball"
  printf 'config template: %s/%s.nix-config.txt\n' "$out" "$base"
  exit 0
fi

minisign -S -m "$tarball" -s "$key" -x "${tarball}.minisig"

tarball_hash="$(nix hash file --sri "$tarball")"
signature_hash="$(nix hash file --sri "${tarball}.minisig")"

cat > "$out/${base}.nix-config.txt" <<EOF
# Copy these values into the deploying configuration's myPlatform.release options.
myPlatform.release.version = "${version}";
myPlatform.release.url = "PUT_PRIVATE_RELEASE_URL_HERE/${base}.tar.xz";
myPlatform.release.hash = "${tarball_hash}";
myPlatform.release.signatureUrl = "PUT_PRIVATE_RELEASE_URL_HERE/${base}.tar.xz.minisig";
myPlatform.release.signatureHash = "${signature_hash}";
myPlatform.release.publicKey = "PUT_MINISIGN_PUBLIC_KEY_HERE";
EOF

printf 'release tarball: %s\n' "$tarball"
printf 'signature: %s.minisig\n' "$tarball"
printf 'config template: %s/%s.nix-config.txt\n' "$out" "$base"

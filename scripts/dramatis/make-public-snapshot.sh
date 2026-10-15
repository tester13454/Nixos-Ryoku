#!/usr/bin/env bash
# Create a distributable NixOS configuration snapshot without proprietary sources.
#
# Private checkout tooling only. The snapshot is produced with `git archive`,
# honoring export-ignore rules in .gitattributes. Download recipients get the
# deployment modules and binary-release wiring, not the backend source trees.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
out="${1:?Usage: make-public-snapshot.sh /path/outside-repo/dramatis-config.tar.xz}"

case "$out" in
  "$repo_root"/*)
    echo "make-public-snapshot: snapshot output must live outside the repository" >&2
    exit 1
    ;;
esac

work="$(mktemp -d /tmp/opencode/dramatis-snapshot-XXXXXX)"
trap 'rm -rf "$work"' EXIT

git -C "$repo_root" archive HEAD | tar -x -C "$work"

# These proprietary implementation trees must never be in the download.
for forbidden in \
  platform \
  memory-worker \
  scripts/age \
  scripts/agevision \
  pkgs/charplatform-server-dev \
  .git
do
  if [ -e "$work/$forbidden" ]; then
    echo "make-public-snapshot: forbidden path present in snapshot: $forbidden" >&2
    exit 1
  fi
done

# The binary-release installer must also refuse source-looking outputs.
if find "$work/pkgs/charplatform-server" -type f \( -name '*.go' -o -name '*.py' \) -print -quit | grep -q .; then
  echo "make-public-snapshot: binary installer contains source files" >&2
  exit 1
fi

mkdir -p "$(dirname "$out")"
(
  cd "$work"
  find . -print0 | LC_ALL=C sort -z | tar --null --no-recursion --owner=0 --group=0 --mtime='@0' -cJf "$out" -T -
)
printf 'public snapshot: %s\n' "$out"

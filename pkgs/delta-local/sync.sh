#!/usr/bin/env bash
# Sync the vendored delta-local extension into this flake.
#
# The SOURCE OF TRUTH is the delta-local checkout (~/delta-local by default):
#   src/*.js  -> build.sh -> delta-local.js -> extension/delta-local.js
# This script copies the built extension into pkgs/delta-local/extension/ so
# the NixOS configuration is self-contained (no path: flake inputs, no impure
# evaluation, no absolute $HOME paths in the store).
#
# Usage: pkgs/delta-local/sync.sh [path-to-delta-local-checkout]
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
src="${1:-$HOME/delta-local}"

if [ ! -d "$src" ]; then
  echo "delta-local checkout not found: $src" >&2
  exit 1
fi

if [ ! -x "$src/build.sh" ]; then
  echo "no build.sh in $src" >&2
  exit 1
fi

echo "building $src"
(cd "$src" && ./build.sh)

dest="$here/extension"
mkdir -p "$dest"
cp "$src/extension/manifest.json" "$src/extension/background.js" \
  "$src/extension/relay-core.js" "$src/extension/offscreen.html" "$src/extension/offscreen.js" \
  "$src/extension/delta-local.js" "$src/extension/sniffer-main.js" "$src/extension/crypto-js.js" "$dest/"

# v0.5: the solver server ships from the same checkout — one source of
# truth for the extension package (script copy) and pkgs.delta-local-solver
# (the runnable loopback SymPy service).
if [ -d "$src/server" ]; then
  mkdir -p "$here/server"
  cp "$src/server/"*.py "$here/server/"
fi

echo "synced -> $dest"
ls -l "$dest"

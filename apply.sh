#!/usr/bin/env bash
# Apply Ryoku Home Manager setup. Run with sudo.
set -euo pipefail

NIXOS_DIR=/etc/nixos
HOME_DIR=/home/mst/nixos

echo "==> 1. Removing broken inbound symlinks from /etc/nixos"
find "$NIXOS_DIR" -maxdepth 1 -type l -delete

echo "==> 2. Moving remaining root-owned files to ~/nixos"
find "$NIXOS_DIR" -maxdepth 1 -type f ! -name 'flake.lock' -exec mv -f {} "$HOME_DIR/" \;

echo "==> 3. Replacing /etc/nixos with symlink to ~/nixos"
rmdir "$NIXOS_DIR" 2>/dev/null || rm -rf "$NIXOS_DIR"
ln -s "$HOME_DIR" "$NIXOS_DIR"

echo "==> 4. Updating flake lock (adding home-manager)"
cd "$HOME_DIR"
nix flake lock --update-input home-manager

echo "==> 5. Flake check"
nix flake check .

echo "==> 6. Building system"
nixos-rebuild switch --flake .#nixos --show-trace

echo "==> DONE"
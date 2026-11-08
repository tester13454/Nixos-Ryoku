#!/usr/bin/env bash
# Apply this flake to the current machine. Run with sudo.
#
#   sudo ./apply.sh              # default host attr "nixos"
#   sudo FLAKE_ATTR=generic ./apply.sh
#
# The /etc/nixos migration (steps 1-3) is the historical Ryoku Home Manager
# onboarding; it is kept for the operator machine. For a fresh machine
# prefer scripts/setup.sh <host>, which never deletes anything and
# generates the hardware file too.
set -euo pipefail

FLAKE_ATTR="${FLAKE_ATTR:-nixos}"

NIXOS_DIR="${NIXOS_DIR:-/etc/nixos}"
TARGET_USER="${SUDO_USER:-${USER:-root}}"
TARGET_HOME="$(getent passwd "$TARGET_USER" | cut -d: -f6 || true)"
TARGET_HOME="${TARGET_HOME:-$HOME}"
HOME_DIR="${NIXOS_FLAKE_DIR:-$TARGET_HOME/nixos}"
mkdir -p "$HOME_DIR"

echo "==> 1. Removing broken inbound symlinks from $NIXOS_DIR"
find "$NIXOS_DIR" -maxdepth 1 -type l -delete

echo "==> 2. Moving remaining root-owned files to $HOME_DIR"
find "$NIXOS_DIR" -maxdepth 1 -type f ! -name 'flake.lock' -exec mv -f {} "$HOME_DIR/" \;

echo "==> 3. Replacing $NIXOS_DIR with symlink to $HOME_DIR"
# Refuse to rm -rf a directory that still has content after the move above
# (subdirectories etc.): park it next to the symlink instead.
if [ -n "$(ls -A "$NIXOS_DIR" 2>/dev/null)" ]; then
  mv "$NIXOS_DIR" "${NIXOS_DIR}.pre-nixos"
fi
ln -s "$HOME_DIR" "$NIXOS_DIR"

echo "==> 4. Updating flake lock (adding home-manager)"
cd "$HOME_DIR"
nix flake lock --update-input home-manager

echo "==> 5. Flake check"
nix flake check .

echo "==> 6. Building system"
nixos-rebuild switch --flake ".#$FLAKE_ATTR" --show-trace

echo "==> DONE"

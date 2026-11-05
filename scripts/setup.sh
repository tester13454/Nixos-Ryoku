#!/usr/bin/env bash
# Onboard this flake onto a fresh NixOS machine (new disk, new user).
#
#   sudo ./scripts/setup.sh <host>
#
# <host> is the nixosConfigurations attribute — copy hosts/_generic.nix (drop the underscore) to
# hosts/<host>.nix, edit it, `git add` it (hosts are auto-discovered from
# hosts/*.nix; no flake.nix edit is needed), then run this script. Every
# step is idempotent and prints what it does; nothing is deleted or
# overwritten.
#
# What this does, in order:
#   1. sanity: host file exists, username is not the template placeholder
#   2. /etc/nixos -> this checkout (symlink; existing dir is kept as
#      /etc/nixos.pre-nixos, never rm -rf'd)
#   3. hardware file: generate hosts/<host>-hardware.nix from this
#      machine's disks (nixos-generate-config) unless one exists already
#   4. secrets: scripts/provision-secrets.sh (fail-fast)
#   5. build + switch with --flake .#<host>
#
# After first boot: `sudo tailscale up` (if you use the dramatis remote
# access), then fill the /etc/secrets placeholders the provisioner made.
set -euo pipefail

HOST="${1:-}"
[ -n "$HOST" ] || HOST="$(hostname -s 2>/dev/null || echo nixos)"
[ -n "$HOST" ] || { echo "usage: sudo ./scripts/setup.sh <host>"; exit 1; }

REPO="$(cd "$(dirname "$0")/.." && pwd)"
HOST_FILE="$REPO/hosts/$HOST.nix"

# Plug-and-play: create the host file from the template if missing.
if [ ! -f "$HOST_FILE" ]; then
  cp "$REPO/hosts/_generic.nix" "$HOST_FILE"
  echo "==> created $HOST_FILE from template"
fi

# Auto-fill placeholders from this machine so a fresh box needs no hand-editing.
if grep -q "CHANGE_ME" "$HOST_FILE"; then
  # hostname
  sed -i "s|networking.hostName = \"nixos\";|networking.hostName = \"${HOST}\";|" "$HOST_FILE"
  # username: prefer the invoking user, fall back to the first normal user
  USER_NAME="${SUDO_USER:-${USER:-}}"
  if [ -z "$USER_NAME" ] || [ "$USER_NAME" = "root" ]; then
    USER_NAME="$(getent passwd | awk -F: '$3>=1000 && $3<65534 {print $1; exit}')"
  fi
  [ -n "$USER_NAME" ] && sed -i "s|ryoku.host.username = \"CHANGE_ME\";|ryoku.host.username = \"${USER_NAME}\";|" "$HOST_FILE"
  # cpu vendor
  if grep -qi "GenuineIntel" /proc/cpuinfo 2>/dev/null; then
    sed -i 's|myHost.cpuVendor = "amd";|myHost.cpuVendor = "intel";|' "$HOST_FILE"
  fi
  echo "==> auto-filled host identity in $HOST_FILE"
fi

grep -q "CHANGE_ME" "$HOST_FILE" && { echo "setup: hosts/$HOST.nix still has CHANGE_ME placeholders — edit it first."; exit 1; }

echo "==> 1/5 host file ok: $HOST_FILE"

NIXOS_DIR="${NIXOS_DIR:-/etc/nixos}"
if [ -L "$NIXOS_DIR" ]; then
  echo "==> 2/5 $NIXOS_DIR already a symlink ($(readlink "$NIXOS_DIR"))"
elif [ -d "$NIXOS_DIR" ] && [ -n "$(ls -A "$NIXOS_DIR" 2>/dev/null)" ]; then
  echo "==> 2/5 $NIXOS_DIR has content — moving it to ${NIXOS_DIR}.pre-nixos (nothing deleted)"
  mv "$NIXOS_DIR" "${NIXOS_DIR}.pre-nixos"
  ln -s "$REPO" "$NIXOS_DIR"
else
  rmdir "$NIXOS_DIR" 2>/dev/null || true
  ln -s "$REPO" "$NIXOS_DIR"
  echo "==> 2/5 $NIXOS_DIR -> $REPO"
fi

HW_FILE="$REPO/hosts/$HOST-hardware.nix"
if [ -f "$HW_FILE" ]; then
  echo "==> 3/5 hardware file exists: $HW_FILE (keeping it)"
else
  echo "==> 3/5 generating $HW_FILE from this machine's disks"
  nixos-generate-config --show-hardware-config > "$HW_FILE"
  # The template import must now point at the real hardware file.
  sed -i "s|./_generic-hardware.nix|./$HOST-hardware.nix|" "$HOST_FILE"
  echo "    review $HW_FILE (UUIDs, kvm-amd/kvm-intel, /swap layout) before switching"
fi

# Stage new files so flake evaluation sees them (untracked files are invisible).
if [ -d "$REPO/.git" ]; then
  git -C "$REPO" add "hosts/$HOST.nix" "hosts/$HOST-hardware.nix" 2>/dev/null || true
fi

echo "==> 4/5 secrets (fail-fast; placeholders if missing)"
"$REPO/scripts/provision-secrets.sh" || {
  echo "setup: fill the created placeholders, then re-run setup.sh (steps are idempotent)"
  exit 1
}

echo "==> 5/5 building and switching .#$HOST"
cd "$REPO"
nix flake check --no-build 2>/dev/null || echo "    (flake check skipped/failed — continuing to build)"
nixos-rebuild switch --flake ".#$HOST" --show-trace

echo "==> done. Post-boot: sudo tailscale up (dramatis hosts), then set"
echo "    myPlatform.corsOrigins in hosts/$HOST.nix to your MagicDNS name."

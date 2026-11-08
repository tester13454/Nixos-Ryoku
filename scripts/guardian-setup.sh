#!/usr/bin/env bash
# guardian-setup.sh — helper for adding a child account to the guardian.
#
#   sudo ./scripts/guardian-setup.sh <child> [dailyLimit]
#
# It does NOT change any config for you (the flake is the source of
# truth). It prints exactly what to paste into hosts/<host>.nix, with a
# generated password and its hash, and creates the child's home module
# from the template if it does not exist yet.
#
#   1. cp home/child.nix home/<child>.nix
#   2. hosts/<host>.nix:
#        my.features.guardian = true;
#        my.guardian.children.<child> = {
#          inherit (…);
#          initialHashedPassword = "<hash>";
#          dailyLimit = "2h";
#        };
#   3. sudo nixos-rebuild switch --flake ~/nixos#<host>
#   4. The child logs in at the SDDM greeter with the password below.
set -euo pipefail

CHILD="${1:-}"
LIMIT="${2:-2h}"
REPO="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

[ -n "$CHILD" ] || { echo "usage: sudo ./scripts/guardian-setup.sh <child> [dailyLimit]" >&2; exit 1; }
case "$CHILD" in
  *[!a-z0-9_-]*) echo "guardian-setup: child name must be lowercase letters/digits/_/-" >&2; exit 1 ;;
esac

if [ ! -f "$REPO/home/$CHILD.nix" ]; then
  cp "$REPO/home/child.nix" "$REPO/home/$CHILD.nix"
  # The script is meant to run under sudo, but the file it creates belongs
  # to the operator: they have to edit it and commit it.
  if [ -n "${SUDO_USER:-}" ]; then
    chown "$SUDO_USER:$(id -gn "$SUDO_USER")" "$REPO/home/$CHILD.nix" 2>/dev/null || true
  fi
  echo "created home/$CHILD.nix (from the template — edit it: apps, look, feel)"
fi

# The password is 18 random characters from the system CSPRNG.
#
# `tr` filters /dev/urandom and `head` closes the pipe after 18 bytes,
# which SIGPIPEs tr; under `set -o pipefail` that turns a successful run
# into a failure, so the pipeline runs in a subshell with pipefail off.
random_password() {
  ( set +o pipefail
    LC_ALL=C tr -dc 'A-Za-z0-9' < /dev/urandom | head -c 18
  )
}

# The hash is SHA-512 crypt ($6$), which is what NixOS's
# initialHashedPassword expects.
#
# Two things this must not assume, because this machine has neither:
# shadow's mkpasswd (the one that has --random) -- the mkpasswd here is
# whois's, which has no such flag -- and Python's crypt module, which was
# removed in 3.13. whois's mkpasswd reads the password from a file
# descriptor (-P 0 = stdin), so nothing has to be typed at a prompt.
hash_password() {
  local password="$1"
  if command -v mkpasswd >/dev/null 2>&1; then
    printf '%s' "$password" | mkpasswd -m sha-512 -P 0
  elif command -v openssl >/dev/null 2>&1; then
    printf '%s' "$password" | openssl passwd -6 -stdin
  else
    echo "guardian-setup: need mkpasswd or openssl to hash the password" >&2
    exit 1
  fi
}

PASSWORD="$(random_password)"
HASH="$(hash_password "$PASSWORD")"

cat <<EOF

=== guardian setup for '$CHILD' =========================================

  password (give this to the child, once):
      $PASSWORD

  hash for hosts/<host>.nix:

      my.guardian.children.$CHILD = {
        uid = 1500;
        initialHashedPassword = "$HASH";
        dailyLimit = "$LIMIT";
        # curfew = { from = "21:30"; to = "07:00"; };
        # appBudgets = { steam = "1h"; };
        # blockedDomains = [ ];
        # allowedDomains = [ ];
      };

  and make sure the host has:
      my.features.guardian = true;

  then:  sudo nixos-rebuild switch --flake ~/nixos#<host>

  The child logs in from the SDDM greeter. Switching between accounts
  afterwards is a keybind (see docs/GUARDIAN.md) — no password needed.
  Switch back to the owner with the same bind; the owner's session is
  locked while the child is active, so the child cannot get in.

========================================================================
EOF

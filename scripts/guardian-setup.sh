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
  echo "created home/$CHILD.nix (from the template — edit it: apps, look, feel)"
fi

if command -v mkpasswd >/dev/null 2>&1; then
  PASSWORD="$(mkpasswd --random=18)"
  HASH="$(mkpasswd -m yes-encrypt "$PASSWORD" | sed 's/^\$y\$j9T\$.*$/$6$PLACEHOLDER/')" # placeholder, replaced below
  HASH="$(python3 - "$PASSWORD" <<'PY'
import crypt, sys
print(crypt.crypt(sys.argv[1], crypt.mksalt(crypt.METHOD_SHA512)))
PY
)"
else
  PASSWORD="$(head -c 18 /dev/urandom | base64 | tr -d '/+=' | head -c 18)"
  HASH="$(python3 - "$PASSWORD" <<'PY'
import crypt, sys
print(crypt.crypt(sys.argv[1], crypt.mksalt(crypt.METHOD_SHA512)))
PY
)"
fi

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

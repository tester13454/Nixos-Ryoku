#!/usr/bin/env bash
# Provision the machine-local secrets this flake needs but never stores.
#
#   sudo ./scripts/provision-secrets.sh           # create everything missing
#   ./scripts/provision-secrets.sh --check        # fail-fast audit (used by setup.sh)
#   ./scripts/provision-secrets.sh --check <host> # same; <host> currently informational
#
# Nothing here prints a secret. Files are created 0600/0750 and only when
# absent — existing values are never overwritten or displayed.
set -euo pipefail

CHECK=0
if [ "${1:-}" = "--check" ]; then CHECK=1; fi

TARGET_USER="${SUDO_USER:-${USER:-root}}"
TARGET_HOME="$(getent passwd "$TARGET_USER" | cut -d: -f6 || true)"
TARGET_HOME="${TARGET_HOME:-$HOME}"
FAIL=0

need_root_file() { # <path> <description>
  if [ "$CHECK" -eq 1 ]; then
    if [ -s "$1" ]; then
      echo "  ok: $1"
    else
      echo "  MISSING: $1 ($2)"
      FAIL=1
    fi
  else
    if [ -s "$1" ]; then
      echo "  keep: $1 (already provisioned)"
    else
      install -d -m 0750 "$(dirname "$1")"
      : > "$1"
      chmod 0600 "$1"
      echo "  created: $1 — fill in $2, then re-run with --check"
      FAIL=1
    fi
  fi
}

need_user_file() { # <path> <description> [generator...]
  local path="$1" desc="$2"; shift 2
  if [ -s "$path" ]; then
    echo "  ok: $path"
  elif [ "$CHECK" -eq 1 ]; then
    echo "  MISSING: $path ($desc)"
    FAIL=1
  elif [ "$#" -gt 0 ]; then
    install -d -m 0700 "$(dirname "$path")"
    "$@" > "$path"
    chmod 0600 "$path"
    echo "  generated: $path ($desc)"
  else
    echo "  MISSING: $path ($desc) — create it, then re-run with --check"
    FAIL=1
  fi
}

echo "==> system secrets (/etc/secrets, root-only)"
need_root_file /etc/secrets/hermes.env "hermes-agent env, e.g. NOUS_PORTAL_API_KEY=... (see secrets/hermes.env.example)"
# Only the operator host with dramatis enabled needs the platform files;
# provision.sh creates placeholders so a fresh box fails here with guidance
# instead of mid-activation. Hosts that never enable dramatis can ignore them.
if [ -e /etc/nixos/flake.nix ] || [ -e ./flake.nix ]; then :; fi
need_root_file /etc/secrets/platform.env "PLATFORM_TOKEN_SECRET=... (see secrets/platform.env.example)"
need_root_file /etc/secrets/platform-training-pepper "random pepper, e.g. openssl rand -hex 32"
need_root_file /etc/secrets/platform-lv-api-key "Linkvertise API key (dramatis only)"
need_root_file /etc/secrets/platform-lv-callback-secret "Linkvertise callback secret (dramatis only)"

echo "==> user secrets ($TARGET_HOME)"
if [ "$(id -u)" -eq 0 ]; then
  # Run as the target user (not root) so ownership is correct from the
  # start; the lt-proxy.env template is copied from secrets/ when present
  # (the lt-proxy behind my.features.spellChecker),
  # else a bare placeholder line is written. Files are never overwritten.
  SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
  CREATED=0
  su "$TARGET_USER" -c "
    set -euo pipefail
    f='$TARGET_HOME/.config/aria2/rpc-secret'
    if [ ! -s \"\$f\" ]; then mkdir -p '$TARGET_HOME/.config/aria2'; openssl rand -hex 32 > \"\$f\"; chmod 600 \"\$f\"; echo '  generated: aria2 rpc-secret'; else echo '  ok: aria2 rpc-secret'; fi
  " || FAIL=1
  su "$TARGET_USER" -c "
    set -euo pipefail
    f='$TARGET_HOME/.config/lt-proxy.env'
    if [ ! -s \"\$f\" ]; then
      mkdir -p '$TARGET_HOME/.config'
      if [ -f '$SCRIPT_DIR/../secrets/lt-proxy.env.example' ]; then
        cp '$SCRIPT_DIR/../secrets/lt-proxy.env.example' \"\$f\"
      else
        printf 'GROQ_API_KEY=paste-your-key-here\n' > \"\$f\"
      fi
      chmod 600 \"\$f\"
      echo '  created: lt-proxy.env TEMPLATE — fill in GROQ_API_KEY (secrets/lt-proxy.env.example)' >&2
      exit 1
    fi
    grep -q '^GROQ_API_KEY=paste-your-key-here' \"\$f\" 2>/dev/null && { echo '  UNFILLED: lt-proxy.env still has the placeholder key' >&2; exit 1; }
    exit 0
  " || FAIL=1
else
  need_user_file "$TARGET_HOME/.config/aria2/rpc-secret" "aria2 RPC secret" openssl rand -hex 32
  need_user_file "$TARGET_HOME/.config/lt-proxy.env" "GROQ_API_KEY=... (see secrets/lt-proxy.env.example)"
fi

if [ "$FAIL" -ne 0 ]; then
  if [ "$CHECK" -eq 1 ]; then
    echo "FAIL: secrets missing — run 'sudo ./scripts/provision-secrets.sh', fill the placeholders, re-run --check."
    exit 1
  else
    echo "ACTION: placeholders created — fill them, then run './scripts/provision-secrets.sh --check'."
    exit 1
  fi
fi
echo "All secrets present."

#!/usr/bin/env bash
# omniroute-setup.sh — interactive provisioning of the OmniRoute gateway
# (modules/ai-repair.nix). Run with sudo, from a terminal:
#
#   sudo ./scripts/omniroute-setup.sh
#
# What it does:
#   1. asks which providers you have API keys for (menu; comma-separated)
#   2. reads each key with `read -s` — keys are never echoed, logged, or
#      written anywhere except the root-only env file
#   3. writes /etc/secrets/omniroute.env (0600 root:root) — the same
#      secret placement every other service uses (see docs/ONBOARDING.md)
#   4. restarts the gateway container (its ConditionPathExists gate opens
#      once the file exists) and health-checks the loopback endpoint
#   5. prints how to route the repair agent through the gateway
#
# The script only ever ADDS or replaces the whole file; existing contents
# are shown (as key names only) and preserved if you opt out.
set -euo pipefail

ENV_FILE=/etc/secrets/omniroute.env

[ "$(id -u)" -eq 0 ] || { echo "omniroute-setup: run with sudo (writes $ENV_FILE)" >&2; exit 1; }
[ -t 0 ] || { echo "omniroute-setup: interactive only — run from a terminal" >&2; exit 1; }

declare -A PROVIDERS=(
  [openai]="OpenAI (GPT family)"
  [anthropic]="Anthropic (Claude family)"
  [gemini]="Google Gemini"
  [groq]="Groq"
  [deepseek]="DeepSeek"
  [mistral]="Mistral"
  [xai]="xAI (Grok)"
  [openrouter]="OpenRouter (aggregator key)"
  [nvidia]="NVIDIA NIM"
  [together]="Together AI"
)

echo "================ OmniRoute gateway setup ================"

if [ -f "$ENV_FILE" ]; then
  echo "existing $ENV_FILE contains key(s):"
  grep -oE '^[A-Z_]+=' "$ENV_FILE" | sed 's/=$//;s/^/  /' || true
  read -r -p "overwrite it? [y/N] " ow
  case "${ow:-}" in y|Y|yes|YES) ;; *) echo "keeping existing file — nothing to do."; exit 0 ;; esac
fi

order=()
i=1
echo "Which providers do you have API keys for? (comma-separated numbers, e.g. 1,3)"
for k in openai anthropic gemini groq deepseek mistral xai openrouter nvidia together; do
  order[i]="$k"
  printf '  %2d) %-12s %s\n' "$i" "$k" "${PROVIDERS[$k]}"
  i=$((i + 1))
done
read -r -p "providers> " selection

tmp="$(mktemp)"
chmod 600 "$tmp"
{
  echo "# OmniRoute upstream provider keys — provisioned by scripts/omniroute-setup.sh"
  echo "# $(date -u '+%Y-%m-%d %H:%M UTC')"
} > "$tmp"
count=0
for n in ${selection//,/ }; do
  p="${order[$n]:-}"
  [ -n "$p" ] || continue
  var="$(echo "$p" | tr '[:lower:]' '[:upper:]')_API_KEY"
  read -r -s -p "API key for ${PROVIDERS[$p]} ($var): " key
  echo >&2
  if [ -z "$key" ]; then
    echo "  empty — skipping $p" >&2
    continue
  fi
  printf '%s=%s\n' "$var" "$key" >> "$tmp"
  count=$((count + 1))
done
if [ "$count" -eq 0 ]; then
  echo "no keys given — aborting, nothing written" >&2
  rm -f "$tmp"
  exit 1
fi
# Optional raw line for anything the menu does not cover.
read -r -p "add a custom KEY=VALUE line? (blank to skip): " custom
[ -n "${custom:-}" ] && printf '%s\n' "$custom" >> "$tmp"

install -d -m 0750 "$(dirname "$ENV_FILE")"
mv "$tmp" "$ENV_FILE"
chmod 600 "$ENV_FILE"
echo "wrote $count key(s) (+custom) to $ENV_FILE (0600 root:root)"

echo "==> restarting the gateway (its env-file condition is now satisfied)"
systemctl reset-failed podman-omniroute.service 2>/dev/null || true
systemctl restart podman-omniroute.service
sleep 4
if systemctl is-active --quiet podman-omniroute.service; then
  echo "    container active"
else
  echo "    container NOT active — status:" >&2
  systemctl status podman-omniroute.service --no-pager >&2 || true
  journalctl -u podman-omniroute.service -n 20 --no-pager >&2 || true
  exit 1
fi

echo "==> health-checking the loopback endpoint"
if curl -sf -m 5 http://127.0.0.1:20128/v1/models >/dev/null 2>&1; then
  echo "    endpoint healthy (models listing responds)"
else
  echo "    /v1/models did not respond yet — the gateway may still be booting;"
  echo "    re-check in a minute: curl -s http://127.0.0.1:20128/v1/models"
fi

echo
echo "Done. To route the repair agent through the gateway, set"
echo "  NIXIFIED_REPAIR_MODEL=omniroute/<model-id>"
echo "(e.g. in hosts/<name>.nix via the module env, or per run)."
echo "See docs/REPAIR.md for the safety model."

#!/usr/bin/env bash
# Full-stack E2E for the Dramatis client + facade: fresh scratch database,
# mock model backend, real HTTP + WebSocket assertions. No privilege needed;
# production is untouched (port 18088, database platform_e2e).
#
# Usage: scripts/e2e-dramatis.sh
set -euo pipefail

REPO="$(cd "$(dirname "$0")/.." && pwd)"
BIN="$HOME/.local/e2e/platform"
DB_DSN="postgres:///platform_e2e?host=/run/postgresql&user=platform"

echo "==> building platform"
(cd "$REPO/platform" && go build -o "$BIN" ./cmd/platform)

echo "==> stopping any previous scratch server"
if [ -f "$HOME/.local/e2e/platform.pid" ]; then
  kill "$(cat "$HOME/.local/e2e/platform.pid")" 2>/dev/null || true
  rm -f "$HOME/.local/e2e/platform.pid"
  sleep 2
fi

echo "==> resetting scratch database"
psql "postgres:///postgres?host=/run/postgresql&user=postgres" \
  -c "DROP DATABASE IF EXISTS platform_e2e" \
  -c "CREATE DATABASE platform_e2e OWNER platform" >/dev/null
psql "postgres:///platform_e2e?host=/run/postgresql&user=postgres" \
  -c "CREATE EXTENSION IF NOT EXISTS vector" >/dev/null

echo "==> launching scratch platform on :18088"
PLATFORM_ADDR=127.0.0.1:18088 \
PLATFORM_DB_URL="$DB_DSN" \
PLATFORM_TOKEN_SECRET=e2e-test-secret-32bytes-minimum!! \
PLATFORM_ADAPTER_MODEL=mock \
PLATFORM_ADAPTER_ADS=mock \
PLATFORM_ADAPTER_PAYMENTS=mock \
PLATFORM_COINS_ENABLED=1 \
PLATFORM_ADAPTER_GEO=mock \
PLATFORM_MODEL_DEFAULT=lightweight \
PLATFORM_RETRIEVAL_TIMEOUT=1s \
  PLATFORM_WEBAPP_DIR="${PLATFORM_WEBAPP_DIR:-$HOME/Projects/character-platform-ui/packages/client/dist}" \
  setsid "$BIN" >"$HOME/.local/e2e/platform.log" 2>&1 < /dev/null &
SRV=""
cleanup() { [ -n "$SRV" ] && kill $SRV 2>/dev/null || true; }
trap cleanup EXIT

for i in $(seq 1 30); do
  curl -sf -m 2 http://127.0.0.1:18088/healthz >/dev/null && break
  sleep 1
done
curl -sf -m 2 http://127.0.0.1:18088/healthz >/dev/null \
  || { echo "scratch platform failed to start"; tail -5 "$HOME/.local/e2e/platform.log"; exit 1; }
# The daemon outlives setsid; record its own pid for cleanup. The anchored
# pattern cannot match this shell's own command line.
SRV=$(pgrep -f "^$BIN$" | head -1)
echo "$SRV" > "$HOME/.local/e2e/platform.pid"

echo "==> running driver"
node "$REPO/scripts/e2e-dramatis.mjs" http://127.0.0.1:18088

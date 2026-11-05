#!/usr/bin/env bash
# Check llama.cpp server health and model availability.
set -u
HOST="${LLAMA_CPP_HOST:-127.0.0.1}"
PORT="${LLAMA_CPP_PORT:-8080}"
BASE="http://$HOST:$PORT"

echo "=== llama.cpp health check ==="
if ! curl -sf "$BASE/health" >/dev/null 2>&1; then
  echo "FAIL: server not reachable at $BASE"
  exit 1
fi
echo "OK: server reachable"
curl -s "$BASE/health"; echo
echo "--- models ---"
curl -s "$BASE/v1/models" | head -c 500; echo
echo "--- VRAM ---"
cat /sys/class/drm/card*/device/mem_info_vram_used 2>/dev/null | head -1
echo " bytes used"

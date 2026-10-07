#!/usr/bin/env bash
# Phase A.3 -- VRAM feasibility for the llama.cpp sidecar.
#
# The question this answers: on a 15.9GB VRAM card shared with 16GB of system
# RAM, can an embedding model and the 13B roleplay model be resident at the
# same time, and what does an embedding call cost while the 13B is loaded?
#
# If the answer is no, Phase B collapses to a single small model and the whole
# embedding plan changes, which is why this is measured before anything is
# built on top of it.
#
# Usage: ./scripts/vram-feasibility.sh <llama-cpp-out-path> [embedding-model]
set -uo pipefail

LLAMA="${1:?usage: vram-feasibility.sh <llama-cpp-out> [model-hf]}"
MODEL="${2:-Qwen/Qwen3-Embedding-0.6B-GGUF:Q8_0}"
PORT=8090
OLLAMA="${OLLAMA_HOST:-http://127.0.0.1:11434}"
LOG=/tmp/opencode/vram-sidecar.log

PASS_N=0; FAIL_N=0
ok()  { PASS_N=$((PASS_N+1)); printf '  \033[32mPASS\033[0m %s\n' "$*"; }
bad() { FAIL_N=$((FAIL_N+1)); printf '  \033[31mFAIL\033[0m %s\n' "$*"; }
info(){ printf '  \033[90m..\033[0m %s\n' "$*"; }

vram_used_mib() {
  awk '{printf "%.0f", $1/1048576}' /sys/class/drm/card1/device/mem_info_vram_used 2>/dev/null || echo 0
}
vram_total_mib() {
  awk '{printf "%.0f", $1/1048576}' /sys/class/drm/card1/device/mem_info_vram_total 2>/dev/null || echo 0
}

wait_port() {
  local port="$1" tries=0
  while [ "$tries" -lt 240 ]; do
    curl -sf -m 2 "http://127.0.0.1:$port/health" >/dev/null 2>&1 && return 0
    sleep 1; tries=$((tries+1))
  done
  return 1
}

start_sidecar() {
  setsid "$LLAMA/bin/llama-server" \
    -hf "$MODEL" --embedding --pooling last \
    --host 127.0.0.1 --port "$PORT" \
    --alias "$(echo "$MODEL" | tr '/:' '__')" \
    --parallel 2 --keep 0 \
    </dev/null >"$LOG" 2>&1 &
  disown
  wait_port "$PORT"
}

echo "VRAM total: $(vram_total_mib) MiB"

echo
echo "1. Sidecar alone"
if start_sidecar; then
  ok "sidecar loaded $MODEL and answered /health"
else
  bad "sidecar failed to come up; log tail:"
  tail -15 "$LOG" | sed 's/^/     /'
  exit 1
fi

DIM=$(curl -s -m 60 -X POST "http://127.0.0.1:$PORT/v1/embeddings" \
  -H 'Content-Type: application/json' \
  -d '{"input":"alex moved to Berlin last week"}' \
  | python3 -c 'import json,sys; d=json.load(sys.stdin); print(len(d["data"][0]["embedding"]))' 2>/dev/null)
if [ -n "$DIM" ] && [ "$DIM" -gt 0 ] 2>/dev/null; then
  ok "embeddings work, dimension=$DIM"
else
  bad "embedding call failed or returned no vector"
fi

# Batch: the worker embeds a whole batch of new cards at once.
BATCH=$(curl -s -m 120 -X POST "http://127.0.0.1:$PORT/v1/embeddings" \
  -H 'Content-Type: application/json' \
  -d '{"input":["fact one about alex","fact two about alex","fact three about alex","fact four about alex"]}' \
  | python3 -c 'import json,sys; print(len(json.load(sys.stdin)["data"]))' 2>/dev/null)
if [ "${BATCH:-0}" -ge 4 ] 2>/dev/null; then
  ok "batched embedding works ($BATCH vectors in one call)"
else
  bad "batched embedding returned ${BATCH:-0} of 4"
fi

AFTER_ALONE=$(vram_used_mib)
info "VRAM used with sidecar only: $AFTER_ALONE MiB"

echo
echo "2. With the 13B roleplay model resident in Ollama"
curl -s -m 900 "$OLLAMA/api/generate" -H 'Content-Type: application/json' \
  -d '{"model":"empath","prompt":"hello","stream":false,"keep_alive":"30m","options":{"num_predict":1}}' \
  >/dev/null 2>&1
if curl -s -m 10 "$OLLAMA/api/ps" | grep -q "empath"; then
  ok "empath (13B) is resident in Ollama"
  BOTH=$(vram_used_mib)
  info "VRAM used with both: $BOTH MiB"
  FREE=$(( $(vram_total_mib) - BOTH ))
  info "VRAM free: $FREE MiB"
  if [ "$FREE" -gt 800 ]; then
    ok "headroom remains ($FREE MiB) for a second resident model"
  else
    bad "only $FREE MiB free with both loaded; a reranker will not fit"
  fi
else
  bad "empath did not stay resident; cannot test coexistence"
fi

echo
echo "3. Embedding latency while the 13B is loaded"
# Two passes: the first may trigger a backend reload.
curl -s -m 120 -X POST "http://127.0.0.1:$PORT/v1/embeddings" \
  -H 'Content-Type: application/json' -d '{"input":"warmup"}' >/dev/null 2>&1
T0=$(date +%s%N)
curl -s -m 120 -X POST "http://127.0.0.1:$PORT/v1/embeddings" \
  -H 'Content-Type: application/json' -d '{"input":"alex moved to Berlin"}' >/dev/null 2>&1
T1=$(date +%s%N)
MS=$(( (T1 - T0) / 1000000 ))
info "single embedding with 13B resident: ${MS}ms"
if [ "$MS" -lt 2000 ]; then
  ok "embedding stays interactive under load (${MS}ms)"
else
  bad "embedding took ${MS}ms with the 13B resident; too slow for the request path"
fi

echo
echo "4. Can a second sidecar model sit alongside (reranker feasibility)?"
curl -s -m 10 "$PORT/v1/models" | python3 -c 'import json,sys; print("  resident aliases:", ", ".join(m["id"] for m in json.load(sys.stdin)["data"]))' 2>/dev/null
info "A reranker is a second 0.6B model; judge from the free-VRAM figure above."

printf '\n  %d passed, %d failed\n' "$PASS_N" "$FAIL_N"
info "sidecar log: $LOG"
[ "$FAIL_N" -eq 0 ]

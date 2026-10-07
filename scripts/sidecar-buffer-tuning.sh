#!/usr/bin/env bash
# Measure llama.cpp sidecar VRAM across buffer settings.
#
# A 0.6B embedder is ~0.7GB of weights, but the first feasibility run showed
# 8952 MiB resident. That gap is llama.cpp's default compute/context buffers,
# not the model. Since the same card has to hold the embedder, a reranker and a
# 13B chat model, reclaiming it decides whether Phase B.5 is viable.
#
# Usage: ./scripts/sidecar-buffer-tuning.sh <llama-cpp-out> [model-hf]
set -uo pipefail

LLAMA="${1:?usage: sidecar-buffer-tuning.sh <llama-cpp-out> [model-hf]}"
MODEL="${2:-Qwen/Qwen3-Embedding-0.6B-GGUF:Q8_0}"
PORT=8091
TOTAL=$(awk '{printf "%.0f", $1/1048576}' /sys/class/drm/card1/device/mem_info_vram_total)

used_mib() { awk '{printf "%.0f", $1/1048576}' /sys/class/drm/card1/device/mem_info_vram_used; }

# Each entry: "label|-b -ub -c --parallel"
CASES=(
  "defaults (llama.cpp built-in)|--parallel 2"
  "parallel 1 only|-b 4096 -ub 4096 -c 8192 --parallel 1"
  "parallel 1|-b 2048 -ub 2048 -c 4096 --parallel 1"
  "tuned small|-b 512 -ub 512 -c 2048 --parallel 1"
  "tuned minimal|-b 256 -ub 256 -c 1024 --parallel 1"
)

printf 'VRAM total: %s MiB\n\n' "$TOTAL"
printf '%-34s %12s %10s %8s\n' "config" "VRAM(MiB)" "saved" "dim"

BASELINE=""
for entry in "${CASES[@]}"; do
  label="${entry%%|*}"
  flags="${entry#*|}"

  pkill -f "llama-server.*--port $PORT" 2>/dev/null
  sleep 3

  # shellcheck disable=SC2086
  setsid "$LLAMA/bin/llama-server" -hf "$MODEL" --embedding --pooling last \
    --host 127.0.0.1 --port "$PORT" --alias emb --keep 0 $flags \
    </dev/null >/tmp/opencode/tune.log 2>&1 &
  disown

  up=""
  for _ in $(seq 1 150); do
    curl -sf -m 2 "http://127.0.0.1:$PORT/health" >/dev/null 2>&1 && { up=1; break; }
    sleep 1
  done
  if [ -z "$up" ]; then
    printf '%-34s %12s\n' "$label" "FAILED"
    continue
  fi

  dim=$(curl -s -m 90 -X POST "http://127.0.0.1:$PORT/v1/embeddings" \
    -H 'Content-Type: application/json' -d '{"input":"alex moved to Berlin"}' \
    | python3 -c 'import json,sys; print(len(json.load(sys.stdin)["data"][0]["embedding"]))' 2>/dev/null)

  v=$(used_mib)
  [ -z "$BASELINE" ] && BASELINE="$v"
  saved=$(( BASELINE - v ))
  printf '%-34s %12s %10s %8s\n' "$label" "$v" "-${saved}" "${dim:-ERR}"
done

pkill -f "llama-server.*--port $PORT" 2>/dev/null
printf '\nInterpretation: subtract the 13B roleplay model (about 6300 MiB observed)\n'
printf 'from VRAM total to get the sidecar budget. Two 0.6B sidecar models must\n'
printf 'fit in whatever is left over.\n'

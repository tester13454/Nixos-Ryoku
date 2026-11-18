#!/usr/bin/env bash
# Launch llama.cpp server with the local main model (Vulkan backend).
# Default: Gemma 4 E2B (Apache-2.0, 2B effective / Q4 2.6 GiB + 0.5 GiB vision).
set -euo pipefail

MODEL_DIR="${AI_MODELS_DIR:-$HOME/AI/models/gemma4-e2b}"
MODEL="${LLAMA_CPP_MODEL_FILE:-gemma-4-E2B-it-Q4_0.gguf}"
MMPROJ="${LLAMA_CPP_MMPROJ_FILE:-mmproj-gemma-4-E2B-it-Q8_0.gguf}"
HOST="${LLAMA_CPP_HOST:-127.0.0.1}"
PORT="${LLAMA_CPP_PORT:-8080}"
CTX="${LLAMA_CPP_CTX:-16384}"
NGL="${LLAMA_CPP_NGL:-99}"

MODEL_PATH="$MODEL_DIR/$MODEL"
MMPROJ_PATH="$MODEL_DIR/$MMPROJ"

if [ ! -f "$MODEL_PATH" ]; then
  echo "ERROR: model file not found: $MODEL_PATH" >&2
  exit 1
fi
if [ ! -f "$MMPROJ_PATH" ]; then
  echo "ERROR: mmproj file not found: $MMPROJ_PATH" >&2
  exit 1
fi

exec llama-server \
  -m "$MODEL_PATH" \
  --mmproj "$MMPROJ_PATH" \
  --jinja \
  -ngl "$NGL" \
  -fa on \
  -c "$CTX" \
  --host "$HOST" \
  --port "$PORT"

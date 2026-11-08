#!/usr/bin/env bash
# Launch llama.cpp server with Saluki model (Vulkan backend).
set -euo pipefail

MODEL_DIR="${AI_MODELS_DIR:-$HOME/AI/models/saluki}"
MODEL="${LLAMA_CPP_MODEL_FILE:-Underdog-Saluki-27B-1.0-IQ2-mix.gguf}"
MMPROJ="${LLAMA_CPP_MMPROJ_FILE:-mmproj-Underdog-Saluki-27B-1.0-Q8_0.gguf}"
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

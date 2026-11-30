#!/usr/bin/env bash
# delta-local — CLI for the local, truth-first study assistant.
#
#   delta-local path     print the unpacked extension directory
#   delta-local pack     zip the extension into ~/.local/share/delta-local/
#   delta-local brain    probe the brain endpoint and list its models
#   delta-local solver   run the local SymPy solver server (foreground)
#   delta-local launch   start the browser with the extension loaded
#
# Everything here is local: the brain probe hits the loopback model endpoint
# only, and the solver serves loopback exact math (no model, no network).
set -euo pipefail

ext="${DELTA_LOCAL_EXTENSION_DIR:-}"
base="${DELTA_LOCAL_BRAIN_BASE_URL:-http://127.0.0.1:11434/v1}"
provider="${DELTA_LOCAL_BRAIN_PROVIDER:-ollama}"
reasoner="${DELTA_LOCAL_BRAIN_REASONER:-gemma4:e4b}"
classifier="${DELTA_LOCAL_BRAIN_CLASSIFIER:-gemma4:e2b}"
solver_port="${DELTA_LOCAL_SOLVER_PORT:-20130}"

cmd="${1:-help}"

case "$cmd" in
  path)
    echo "$ext"
    ;;

  pack)
    out_dir="${XDG_DATA_HOME:-$HOME/.local/share}/delta-local"
    mkdir -p "$out_dir"
    out="$out_dir/delta-local-$(date +%Y%m%d).zip"
    (cd "$ext" && zip -q -r "$out" .)
    echo "$out"
    ;;

  brain)
    echo "provider  : $provider"
    echo "endpoint  : $base"
    echo "reasoner  : $reasoner"
    echo "classifier: $classifier"
    echo
    echo "models:"
    if curl -fsS --max-time 5 "$base/models" | jq -r '.data[]?.id'; then
      :
    else
      echo "  (endpoint unreachable — a 401 means the gateway wants an API key;"
      echo "   set it once in the extension's Brain tab, it stays in localStorage)"
    fi
    ;;

  solver)
    port="${2:-$solver_port}"
    if command -v delta-local-solver >/dev/null 2>&1; then
      echo "delta-local solver on http://127.0.0.1:$port (Ctrl-C to stop)"
      exec delta-local-solver --port "$port"
    fi
    echo "delta-local-solver is not on PATH — it is the pkgs.delta-local-solver package" >&2
    echo "(nix profile install .#delta-local-solver, or enable my.features.deltaLocalSolver" >&2
    echo " so the systemd user service runs it for you)" >&2
    exit 1
    ;;

  launch)
    profile="${XDG_DATA_HOME:-$HOME/.local/share}/delta-local/profile"
    mkdir -p "$profile"
    echo "starting chromium with the extension from $ext"
    exec chromium \
      --user-data-dir="$profile" \
      --load-extension="$ext" \
      --disable-extensions-except="$ext" \
      "$@"
    ;;

  *)
    cat <<'EOF'
delta-local — local truth-first study assistant

  path     print the unpacked extension directory
  pack     zip the extension into ~/.local/share/delta-local/
  brain    probe the local brain endpoint and list its models
  solver   run the local SymPy solver server in the foreground
  launch   start the browser with the extension loaded

The extension is loaded unpacked for development. Nothing is uploaded: the
correct answer is read from the platform's own payload inside your tab, and
the local model only labels complexity, writes wrong answers and teaches.
The solver (delta-local solver) computes unreleased answers with exact local
math and verifies itself against the platform once it does release them.
EOF
    ;;
esac

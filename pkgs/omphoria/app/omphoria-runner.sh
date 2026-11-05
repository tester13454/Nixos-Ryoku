#!/@bash@/bin/bash -e
export PATH="@coreutils@/bin:@omp@/bin:$PATH"
export OMPHORIA_HOST="${OMPHORIA_HOST:-127.0.0.1}"
export OMPHORIA_PORT="${OMPHORIA_PORT:-8935}"
export OMPHORIA_WORKSPACE="${OMPHORIA_WORKSPACE:-$HOME/nixos}"
export OMPHORIA_MODEL="${OMPHORIA_MODEL:-ollama/saluki:latest}"
export OMPHORIA_THINKING="${OMPHORIA_THINKING:-off}"
APP_ROOT="@appRoot@"
export OMPHORIA_CONFIG="$APP_ROOT/omphoria.yml"
export OMPHORIA_OMPPATH="@omp@/bin/omp"

kill_backend() {
  if [ -n "${backend_pid:-}" ]; then
    kill "$backend_pid" 2>/dev/null || true
  fi
}
trap kill_backend EXIT INT TERM

"@pythonEnv@/bin/python" "$APP_ROOT/omphoria.py" &
backend_pid=$!

# wait for the backend's HTTP socket
for i in $(seq 1 50); do
  if curl -s "http://${OMPHORIA_HOST}:${OMPHORIA_PORT}/api/config" >/dev/null 2>&1; then
    break
  fi
  sleep 0.2
done

# open an app-style chromium window when a chromium-family browser is
# available (helium first: the desktop browser here); else fall back to
# the default handler.
if command -v helium >/dev/null 2>&1; then
  helium --app="http://${OMPHORIA_HOST}:${OMPHORIA_PORT}"
elif command -v chromium >/dev/null 2>&1; then
  chromium --app="http://${OMPHORIA_HOST}:${OMPHORIA_PORT}"
elif command -v google-chrome >/dev/null 2>&1; then
  google-chrome --app="http://${OMPHORIA_HOST}:${OMPHORIA_PORT}"
else
  xdg-open "http://${OMPHORIA_HOST}:${OMPHORIA_PORT}"
fi

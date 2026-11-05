# Running ai-overlay

## Start

1. (Optional) Start llama.cpp:
   ```
   scripts/launch-llama.sh
   ```
   Wait for "model loaded" / listening on 8080 (~20 s).

2. Health check:
   ```
   scripts/health-check.sh
   ```

3. Launch overlay:
   ```
   export LLAMA_CPP_URL=http://127.0.0.1:8080
   ai-overlay
   ```
   Or with Gemini: `export GEMINI_API_KEY=...; ai-overlay`

## Stop
- Overlay: close windows or `ai-overlay-cmd` quit; before-quit stops audio + engine + screen monitor.
- llama.cpp: `pkill -f llama-server` or Ctrl+C in its terminal.

## Troubleshooting

- **Port 8080 in use**: another process (proxy/ollama). Use `LLAMA_CPP_PORT=8081` and set `LLAMA_CPP_URL` accordingly.
- **Model not found**: check `AI_MODELS_DIR` and file names; verify files exist and sizes (~7.9 GB + 629 MB).
- **Vulkan not found / no GPU**: ensure mesa/radv available; `llama-server --list-devices` should show Vulkan0. ROCm/HIP backend not shipped in this build; Vulkan is used.
- **OCR empty**: tesseract may need `--psm` tuning; set `AI_OVERLAY_OCR_BIN` to a custom worker. Check `tesseract --version`.
- **Engine sidecar fails to load Voz/Who**: ensure `AI_OVERLAY_ENGINE_BIN` points to a built binary; check stderr.
- **Audio capture fails**: verify `pactl get-default-sink` / `pw-record` available; PipeWire running.
- **Screen capture fails**: `slurp`/`grim` must be installed; on Wayland.
- **Tests**: `node --test test/node/*.test.js` (174) + `python3 -m pytest test/python/` (16).
- **Nix build**: `nix build .#ai-overlay` from `/home/mst/nixos`.

## Performance
Run `scripts/benchmark.py` with the server up. See README measured section.

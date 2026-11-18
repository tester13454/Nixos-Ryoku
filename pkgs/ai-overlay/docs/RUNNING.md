# Running ai-overlay

## Start

1. (Optional) Start llama.cpp with the default local model:
   ```
   scripts/launch-llama.sh
   ```
   It loads `~/AI/models/gemma4-e2b/gemma-4-E2B-it-Q4_0.gguf` plus the
   `mmproj-gemma-4-E2B-it-Q8_0.gguf` vision projector on the Vulkan backend.
   Wait for "model loaded" / listening on 8080.

2. Health check:
   ```
   scripts/health-check.sh
   ```

3. Launch overlay:
   ```
   export LLAMA_CPP_URL=http://127.0.0.1:8080
   ai-overlay
   ```
   Or with Gemini: `export GEMINI_API_KEY=...; ai-overlay`. Provider priority is
   Gemini → llama.cpp → Ollama.

## Stop

- Overlay: close windows or `ai-overlay-cmd quit`; `before-quit` stops audio +
  engine + screen monitor and saves a non-empty session.
- llama.cpp: `pkill -f llama-server` or Ctrl+C in its terminal.

## Settings and features

- Gear icon (or "⋯" menu → Settings, key `9`) opens the onboarding screen:
  profile, languages, behavior toggles (auto-answer, transcribing notice,
  hidden-from-capture, Smart Mode, Ambient Chat), shortcut table and Data tools.
- Smart Mode (`AI_OVERLAY_SMART_MODE=1`) does one web search before each answer
  and shows clickable Sources. Ambient Chat stops recording when toggled on; starting a session turns it off.
- "⋯" menu actions: say-next (key `5`), summary (`6`), action items (`7`),
  web search (`8`), Settings (`9`), plus History/Notes/View action items.
- Open the dashboard from Settings → Data to browse, search, resume, delete and
  ask about saved sessions.
- Clear the live context with `ai-overlay-cmd clear-context` or Settings → Data
  → Clear context.

## Commands

`ai-overlay-cmd <cmd> [arg]` writes to the command file the app watches. A plain
`arg` becomes `text`; a JSON arg (`{...}`) is merged in, so you can pass a fixed
capture `region`:

```
ai-overlay-cmd ask 'what should I say?'
ai-overlay-cmd capture '{"region":"0,0,100,100"}'
ai-overlay-cmd quit
ai-overlay-cmd clear-context
```

Full command list and Hyprland binds: [SHORTCUTS.md](SHORTCUTS.md).

## Troubleshooting

- **Port 8080 in use**: another process (proxy/ollama). Use `LLAMA_CPP_PORT=8081`
  and set `LLAMA_CPP_URL` accordingly.
- **Model not found**: check `AI_MODELS_DIR` and file names; verify
  `gemma-4-E2B-it-Q4_0.gguf` (~2.6 GiB) and
  `mmproj-gemma-4-E2B-it-Q8_0.gguf` (~0.5 GiB) exist.
- **Empty answers from Gemma 4 E2B**: the provider disables thinking
  (`enable_thinking=false`) and caps generation; if the server template ignores
  that flag, shorten the prompt. A reply that exhausted its budget is taken from
  `reasoning_content` where available.
- **Vulkan not found / no GPU**: ensure mesa/radv available;
  `llama-server --list-devices` should show Vulkan0. ROCm/HIP is not shipped in
  this build.
- **OCR empty**: tesseract may need `--psm` tuning; set `AI_OVERLAY_OCR_BIN` to
  a custom worker. Check `tesseract --version`.
- **Engine sidecar fails to load Voz/Who**: ensure `AI_OVERLAY_ENGINE_BIN`
  points to a built binary; check stderr.
- **Audio capture fails**: verify `pactl get-default-sink` / `pw-record` are
  available and PipeWire is running. Pin explicit devices with
  `AI_OVERLAY_SYSTEM_SOURCE` (sink name or a full `*.monitor` source) and
  `AI_OVERLAY_MIC_SOURCE` (source name) — useful when EasyEffects or a null sink
  sits in front of the default device.
- **Transcript stays empty while listening**: check the engine sidecar is alive;
  on CPU-only hardware a 5 s chunk can outlast the interval, but ticks are
  serialized with unique chunk files so slow transcription is safe. Watch for
  the `engine unavailable` toast (falls back to faster-whisper).
- **Screen capture fails**: `slurp`/`grim` must be installed; capture is
  Wayland-first (Hyprland `noscreenshare` for stealth). X11/macOS are not
  targeted.
- **Wrong display**: set `AI_OVERLAY_DISPLAY` to a display index or `cursor` to
  place the pill/panel; the default is the primary display.
- **Tests**: `node --test test/node/*.test.js` (190) +
  `python3 -m pytest test/python/` (16).
- **Nix build**: `nix build .#ai-overlay` from `/home/mst/nixos`.

## Performance

Run `scripts/benchmark.py` with the server up. Existing recorded numbers were
for the old 27B Saluki model and do not describe Gemma 4 E2B; see the README
benchmarks note.

## End-to-end verification (Xvfb + CDP)

A full E2E pass uses a real `llama-server` with Gemma 4 E2B, a packaged build,
and CDP to drive the renderer. The observed 23-check pass covered: boot state,
all 10 panel views, settings/profile/language round-trip, listening, live
speech transcription from a PipeWire virtual source, insight generation,
ask/say-next/summary/action-items, all eight menu actions, command-file
hide/show, end-session flow, Markdown export, session history/dashboard and
zero renderer exceptions. A negative pass with a deliberately missing engine
binary verified immediate error toasts (no 240 s silent wait), and a cold
resume→ask plus multi-line command-watcher check passed.

Reproduce (adjust store paths/ports):

```bash
Xvfb :99 -screen 0 1280x900x24 &
LLAMA_CPP_PORT=18080 scripts/launch-llama.sh &
pactl load-module module-pipe-source source_name=e2e_src \
  file=/tmp/e2e.fifo format=s16 rate=16000 channels=1
mkfifo /tmp/e2e.fifo
DISPLAY=:99 LLAMA_CPP_URL=http://127.0.0.1:18080 \
  AI_OVERLAY_MIC_SOURCE=e2e_src ai-overlay --remote-debugging-port=9222
# drive http://127.0.0.1:9222/json/list with CDP Runtime.evaluate;
# feed 16 kHz mono s16 speech into /tmp/e2e.fifo
```

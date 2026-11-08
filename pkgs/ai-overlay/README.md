# ai-overlay

A transparent, always-on-top AI meeting/interview overlay for NixOS + Hyprland.
Two surfaces: a small draggable **pill** (session controls) and a docked **panel**
(session column + glass insight card). The overlay is invisible to screen
sharing via Hyprland's `noscreenshare` window rule.

## Run

```
export GEMINI_API_KEY=...   # optional; otherwise Ollama at 127.0.0.1:11434
ai-overlay
```

Hotkeys are driven by `ai-overlay-cmd` (Electron's `globalShortcut` is a no-op
on Wayland): bind in Hyprland to `ai-overlay-cmd hide|show|toggle-stealth|...`.

## Architecture

- Electron 43 renders the UI (CSS `backdrop-filter` for the glass look).
- Speech runs in a Node sidecar (`app/engine/worker.js`): **Voz** transcribes,
  **Who** diarizes per speaker. A faster-whisper worker (`app/stt/`) is the
  offline fallback.
- Capture: `pactl` + `pw-record` (system monitor + mic, 5 s chunks).
- Vision: `slurp` + `grim`. LLM: Gemini (BYOK) or local Ollama.

## States

Pill: idle, listening, hidden-from-capture, minimized.
Panel: answer, why (expanded), more (menu), stealth (code), transcript, end-confirm.

## Dev gallery

`ai-overlay --gallery` opens a page showing every state side by side.

## Assumptions and things I could not match

- The mockups were provided as images; I matched layout from them. Where the
  text spec and the mockups disagreed, the text spec won (e.g. the pill's
  timer is display-only and has no click action).
- "Mic toggle (labeled On/Off)" and the "'Live' indicator" are rendered as two
  adjacent controls (round mic icon + Off/Live status chip) to match the sheet.
- Global shortcuts are configurable through Hyprland bindings and env vars, not
  through an in-app settings panel (not yet built).
- The "setting that shows participants a message that an assistant is
  transcribing" defaults to on and is toggled by the small "transcribing" badge
  in the session header; there is no full settings screen yet.
- The panel reserves its own column in the renderer; the OS-level window is
  still positioned by Electron. On multi-monitor setups the window lands on the
  primary display.
- macOS is not targeted yet (content protection is a no-op there too until
  wired).
- No secrets are stored in the repo; BYOK keys come from the environment.


## Real-time AI engine (llama.cpp + Saluki)

### Model files
Download to `~/AI/models/saluki` (configurable via `AI_MODELS_DIR`):
- `Underdog-Saluki-27B-1.0-IQ2-mix.gguf` (~7.89 GB)
- `mmproj-Underdog-Saluki-27B-1.0-Q8_0.gguf` (~629 MB)

### Launch the model server (Vulkan backend)
```
scripts/launch-llama.sh
```
Configurable env vars: `AI_MODELS_DIR`, `LLAMA_CPP_HOST` (default 127.0.0.1),
`LLAMA_CPP_PORT` (default 8080), `LLAMA_CPP_CTX` (default 16384),
`LLAMA_CPP_NGL` (default 99), `LLAMA_CPP_MODEL_FILE`, `LLAMA_CPP_MMPROJ_FILE`.

Health check:
```
scripts/health-check.sh
```

### Point the overlay at llama.cpp
```
export LLAMA_CPP_URL=http://127.0.0.1:8080
ai-overlay
```
The provider layer prefers Gemini (if `GEMINI_API_KEY` set), then llama.cpp,
then Ollama. Vision uses the OpenAI-compatible `/v1/chat/completions` with
base64 image_url parts.

### OCR
Screenshots are OCR'd via `app/ocr/ocr_worker.py` (tesseract 5, word-level
bounding boxes). Override the python binary with `AI_OVERLAY_PYTHON` and the
worker path with `AI_OVERLAY_OCR_BIN`.

### MCP servers
- `mcp/math/` — wraps a COPY of delta-local's solver_server.py (original
  untouched) exposing `solve_math`.
- `mcp/search/` — DuckDuckGo HTML search exposing `web_search`.
- `mcp/util/` — `current_time`.

Config: `.omp/mcp.json`. Run servers via their `mcp_server.py` (stdio
JSON-RPC) or `run.sh` (math).

### Context engine
`app/lib/context.js` maintains a bounded rolling transcript window, screen
observations correlated by timestamp, and a compact summary of dropped
context. Sources are tagged `said` / `seen` / `inferred` / `retrieved`.

### Measured performance (RX 9060 XT, 16 GB VRAM, Vulkan)
Run `scripts/benchmark.py` (5 text + 3 vision runs) for median/p95.

- Model load: ~20 s
- VRAM used: ~12.43 GB / 16.1 GB (measured via sysfs)
- Text request (32 tokens): median 1570 ms, p95 4818 ms, min 1526 ms, max 4818 ms
- Vision request (64 tokens, 640x360 screenshot): median 2970 ms, p95 3837 ms, min 2804 ms, max 3837 ms
- Generation: ~18.5 tok/s (first run includes cache warmup; steady-state ~20 tok/s)
- Cold first request: ~4.8 s (KV cache warmup)


## Tone detection
Uses `app/stt/emotion_worker.py` with emotion2vec_plus_base (installed in `/home/mst/.venvs/emotion2vec`, model cached at `~/.cache/modelscope`). Falls back to heuristic (energy/ZCR) if unavailable. Result exposed as `session.tone` and printed as JSON. Tested: returns `angry` (0.97) on a 440 Hz tone.

## New capabilities (this pass)
- Session persistence: `session:save` / `session:load` (IPC) — transcript, insights, context saved to `session.json` in userData.
- Export notes: `session:export` writes a Markdown file to `~/ai-overlay-exports/`.
- Post-meeting summary: `summary:generate` produces a 5-8 bullet summary (decisions, action items, open questions, risks).
- Context-aware prompts: prompts now include compacted older context + currently visible screen text.
- Screen monitor: optional change-driven OCR (env `AI_OVERLAY_SCREEN_INTERVAL_MS`, default off).
- Multi-language STT: env `AI_OVERLAY_STT_LANGUAGE` (default `en`, use `auto` for detection).

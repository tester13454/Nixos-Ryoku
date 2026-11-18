# ai-overlay

A transparent, always-on-top AI meeting/interview overlay for NixOS + Hyprland.
Two surfaces: a small draggable **pill** (session controls) and a docked **panel**
(session column + glass insight card). The overlay is invisible to screen
sharing via Hyprland's `noscreenshare` window rule.

## Run

```
export GEMINI_API_KEY=...   # optional; otherwise llama.cpp (default local) or Ollama
ai-overlay
```

Provider priority: **Gemini** (`GEMINI_API_KEY`) → **llama.cpp** (`LLAMA_CPP_URL`,
the default local runtime) → **Ollama** (`OLLAMA_URL`). Hotkeys are driven by
`ai-overlay-cmd` (Electron's `globalShortcut` is a no-op on Wayland): bind in
Hyprland to `ai-overlay-cmd hide|show|toggle-stealth|...`. See
[docs/SHORTCUTS.md](docs/SHORTCUTS.md) and [docs/RUNNING.md](docs/RUNNING.md).

## Architecture

- Electron 43 renders the UI (CSS `backdrop-filter` for the glass look).
- Speech runs in a Node sidecar (`app/engine/worker.js`): **Voz** transcribes,
  **Who** diarizes per speaker. A faster-whisper worker (`app/stt/`) is the
  offline fallback.
- Capture: `pactl` + `pw-record` (system monitor + mic, 5 s chunks).
- Vision: `slurp` + `grim` on Wayland. LLM: Gemini (BYOK), local llama.cpp, or
  Ollama.

## Surfaces and states

Pill: idle, listening, hidden-from-capture, minimized. The pill can be dragged
by its grip area, which moves both overlay windows; its timer is display-only.

Panel views: answer, why (expanded reasoning), more (action menu), stealth
(code, no focus taken), transcript, end-confirm, notes, settings, action-items,
history. There is also a standalone dashboard/activity window.

## Settings and Cluely-parity features

Open Settings from the panel's gear icon or the "⋯" menu (key `9`). It doubles
as the onboarding screen:

- **Profile** — role, company, job description, resume. These feed the system
  prompt so answers are tailored without inventing facts.
- **Languages** — transcription (including `auto` detection) and output language.
- **Behavior** — auto-answer on detected questions, transcribing notice,
  hidden-from-capture, **Smart Mode**, and **Ambient Chat**. Ambient Chat is
  stops recording when enabled (Ask and screen capture still work); starting a session turns it off again.
- **Shortcuts** — edit the Hyprland bind table and copy the generated binds.
  `~/.config/ai-overlay/shortcuts.json` is now read and written by the app.
- **Data** — export notes (Markdown), clear context, open the dashboard.

**Smart Mode**: when on, each answer runs one DuckDuckGo web search first; results
are fenced as untrusted data in the prompt and listed as clickable Sources under
the card. Off by default (`AI_OVERLAY_SMART_MODE=1` to enable at startup).

**Say next** ("What should I say next?"): from the "⋯" menu (key `5`), or `Tab`
while that menu is open. Asks for exactly one speakable line (under 18 words)
instead of bullets.

**Transcript / copy**: the transcript view has a "Copy transcript" button;
answer and stealth cards offer "Copy answer"/"Copy code" (Ctrl+Enter).

**Summary and action items**: menu actions generate a 5–8 bullet meeting summary
(decisions, owners, open questions, risks) and a JSON list of action items
(`owner`, `action`, `due`) with a heuristic fallback. Action items have their own
panel view.

**Dashboard / activity**: a standalone window listing saved sessions with search,
a per-session summary, next steps, transcript, copy/resume/delete, and an "Ask AI
about this meeting" box. Open it from Settings → Data.

**Session persistence**: sessions are auto-saved every 60 s and on quit to
`<userData>/sessions/*.json`, browsable in History and the dashboard, and can be
resumed into the live overlay.

## Commands (`ai-overlay-cmd`)

Writes a JSON command to the runtime command file that the app watches.
Usage: `ai-overlay-cmd <cmd> [arg]`. A plain `arg` becomes `text`; an arg starting
with `{` is parsed as JSON extra fields, so you can pass `region` or `text`:

```
ai-overlay-cmd ask 'what should I say?'
ai-overlay-cmd ask '{"text":"what should I say?"}'
ai-overlay-cmd capture '{"region":"0,0,100,100"}'   # capture a fixed region
ai-overlay-cmd quit
ai-overlay-cmd clear-context
```

Commands: `toggle-listening`, `toggle-visibility`, `toggle-stealth`,
`toggle-pill`, `hide`, `show`, `capture`, `ask`, `transcript`, `state`,
`gallery`, `quit`, `clear-context`. Aliases include `listen`, `mic`, `stealth`,
`screenshot`, `region`, `prompt`, `answer`, `pill`.

## Dev gallery

`ai-overlay --gallery` opens a page showing every state side by side.
`--shoot <dir>` writes PNGs of each surface and quits.

## Real-time AI engine (llama.cpp + Gemma 4 E2B)

The default main model is **Gemma 4 E2B** (Apache-2.0), replacing the earlier
Underdog Saluki 27B. The provider sends `chat_template_kwargs.enable_thinking =
false` (otherwise the thinking model can spend the whole token budget on
reasoning and return nothing), `temperature: 0.2` and `max_tokens: 256`;
`extractText` falls back to `reasoning_content` if a reply runs out mid-thought.
Prompts are tuned for the 2B model — short windows (200 transcript words, 1,000
profile chars, 300 insight chars) keep answers scannable.

### Model files

Download to `~/AI/models/gemma4-e2b` (configurable via `AI_MODELS_DIR`):

- `gemma-4-E2B-it-Q4_0.gguf` — 4-bit text/vision weights (~2.6 GiB)
- `mmproj-gemma-4-E2B-it-Q8_0.gguf` — vision projector (~0.5 GiB)

### Launch the model server (Vulkan backend)

```
scripts/launch-llama.sh
```

Configurable env vars: `AI_MODELS_DIR`, `LLAMA_CPP_HOST` (default 127.0.0.1),
`LLAMA_CPP_PORT` (default 8080), `LLAMA_CPP_CTX` (default 16384),
`LLAMA_CPP_NGL` (default 99), `LLAMA_CPP_MODEL_FILE`, `LLAMA_CPP_MMPROJ_FILE`.

Health check: `scripts/health-check.sh`.

### Point the overlay at llama.cpp

```
export LLAMA_CPP_URL=http://127.0.0.1:8080
ai-overlay
```

Vision uses the OpenAI-compatible `/v1/chat/completions` endpoint with base64
`image_url` parts.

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
observations correlated by timestamp, and a compact summary of dropped context.
Sources are tagged `said` / `seen` / `inferred` / `retrieved`.

### Benchmarks

`scripts/benchmark.py` runs text + vision requests against a live server. The
numbers previously recorded here were measured on the old 27B Saluki model
(~12.4 GB VRAM, ~18.5 tok/s) and are **not** representative of Gemma 4 E2B; no
fresh E2B benchmark has been recorded.

## Tone detection

Optional: `app/stt/emotion_worker.py` (emotion2vec) runs only when
`AI_OVERLAY_EMOTION_PYTHON` points at a Python with the model installed; otherwise
`session.tone` stays `neutral`. No torch model is shipped in the package.

## Known limits

- No mobile client, no billing/payments, no calendar integration, and no
  proctoring-evasion features.
- Wayland-first: capture uses `grim`/`slurp`, stealth is a Hyprland
  `noscreenshare` rule, and Electron `setContentProtection` is a no-op on Linux.
  X11 and macOS are not targeted.
- Gemma 4 E2B is a 2B-class model: faster and fully local, but lower-quality
  than the old 27B on hard reasoning. Answers are tuned to be short and
  scannable, not exhaustive.
- Action items and summaries are generated live but are not included in the
  Markdown export (which writes transcript, insights and the last answer).
- Global shortcuts are configured through Hyprland bindings, not an in-app
  key-recorder; the settings screen edits the bind table and copies it.
- No secrets are stored in the repo; BYOK keys come from the environment.

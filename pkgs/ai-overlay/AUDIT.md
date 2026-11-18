# ai-overlay — Implementation Audit

## Implemented and working

- Electron 43 UI: pill (idle/listening/capture-hidden/minimized) + panel
  (answer/why/more/stealth/transcript/end-confirm/notes/settings/action-items/
  history) + standalone dashboard/activity window + gallery.
- Voz transcription + Who diarization sidecar (`app/engine/worker.js`), with a
  re-entrancy-guarded capture loop and a faster-whisper offline fallback
  (`app/stt/stt_worker.py`).
- Audio capture: `pactl` + `pw-record`, 5 s chunks, system monitor + mic; a slow
  tick can no longer clobber another tick's chunk files.
- Screen capture: `slurp` + `grim` (Wayland); optional change-driven OCR monitor,
  off by default.
- LLM providers: Gemini (BYOK) → llama.cpp (default local, OpenAI-compatible) →
  Ollama. Default local model is **Gemma 4 E2B** with `enable_thinking=false`.
- Insight detection heuristic + LLM insight card; context engine with rolling
  window, observations, summary and source tags.
- Settings/onboarding screen: profile (role/company/JD/resume), transcription and
  output language, behavior toggles (auto-answer, transcribing notice,
  capture-hidden, Smart Mode, Ambient Chat), editable Hyprland shortcut table,
  and Data actions (export, clear context, open dashboard).
- Cluely-parity actions: say-next, web search with fenced sources, summary,
  action items, transcript copy, session history and dashboard search/ask.
- Hyprland `noscreenshare` stealth, command-channel hotkeys, draggable pill.
- 190 node tests passing; 16 pytest tests in the tree.

## Implemented / changed this pass

- Replaced Underdog Saluki 27B with **Gemma 4 E2B** (Apache-2.0) as the default
  main model. Q4 weights + Q8 mmproj live in `~/AI/models/gemma4-e2b`;
  `scripts/launch-llama.sh` starts it on the Vulkan backend with `--jinja` and
  `--mmproj`. Provider defaults, example env and docs updated to match.
- Small-model tuning: `chat_template_kwargs.enable_thinking = false`,
  `temperature: 0.2`, `max_tokens: 256`, and `reasoning_content` fallback in
  `extractText`; prompt windows shortened (200 transcript words, 1,000 profile
  chars, 300 insight chars) for the 2B model.
- Added settings/onboarding UI, Smart Mode with one pre-answer web search and a
  Sources block, say-next, summary, action items, transcript copy, dashboard /
  activity window, and Quit / clear-context CLI commands.
- `ai-overlay-cmd` now accepts a JSON object as its second argument, so capture
  can take a fixed `region` and ask can take `text` without shell quoting games.

## Fixed bugs (audit findings resolved)

- `captureTick` re-entrancy guard + unique per-tick chunk files: a transcription
  slower than the 5 s interval used to make overlapping ticks record into the
  same system.wav/mic.wav, so Voz only ever saw "no samples to transcribe".
- Engine worker serializes every command through a queue; concurrent transcribe
  calls leaked native threads and could wedge inference.
- `capture` forwards its `region` to the vision path.
- Search results are injected into the prompt, fenced as untrusted data.
- Duplicate keys removed from `buildPayload`/`saveSession`/`answerQuestion`; the
  payload now carries `autoAnswer` for the settings view.
- Packaged launcher unsets `ELECTRON_RUN_AS_NODE` (otherwise Electron runs as
  plain Node and `--no-sandbox` aborts the launch).
- `renderer/bundle.js` regenerated after drifting stale.
- Audio targets can be pinned with `AI_OVERLAY_SYSTEM_SOURCE` /
  `AI_OVERLAY_MIC_SOURCE`.
- Transcript corrections match by speaker, not corpus index (the context window
  is capped at 200 entries, so indices drift).

## Verified

- OCR: tesseract 5 extracts text + word boxes from screenshots.
- Search: DuckDuckGo HTML returns structured results with snippets.
- Math MCP: `solve_math` validated against `2+3*4 -> 14`.
- Screen monitor: change-driven; off by default (`AI_OVERLAY_SCREEN_INTERVAL_MS`).
- Voz/Who sidecar, shutdown/audio cleanup, and provider selection covered by
  node tests.

## Partial / known limits

- Stage timing is instrumented (`app/lib/timing.js`) and summarizable in-process,
  but runs are not persisted to a file and there is no per-stage median/p95
  report; `scripts/benchmark.py` measures whole text/vision requests only.
- Tool-calling on Gemma 4 E2B is not verified and is not used by the current
  pipeline (insights/action items use system prompts + JSON answer parsing).
  The earlier Saluki tool-call check no longer applies.
- Screen OCR is opt-in (`AI_OVERLAY_SCREEN_INTERVAL_MS`, default off), and the
  change-driven loop runs only while listening.
- The Markdown export writes transcript, insights and the last answer; generated
  summaries and action items are not exported.
- Multi-monitor placement is selectable with `AI_OVERLAY_DISPLAY` (index or
  `cursor`), but pill/panel position is not persisted across restarts; dragging
  moves both windows for the current session only.
- No fresh performance benchmark for Gemma 4 E2B; the old 27B numbers in the
  README are historical only.

## Not implemented / out of scope

- Mobile client, billing/payments, calendar integration, proctoring evasion.
- macOS content protection (Electron's call is a no-op on Linux; Hyprland's
  `noscreenshare` rule does the real work) and X11 support.
- Internal key-recorder for shortcuts (Hyprland bindings + editable bind table
  instead).

## Environment constraints

- Bing Search: no API key available; DuckDuckGo used instead.
- ROCm/HIP ggml backend: not available in the installed llama.cpp; Vulkan is
  used and benchmarked.

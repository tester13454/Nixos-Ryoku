# ai-overlay — Implementation Audit

## Already implemented and working (before this pass)
- Electron 43 UI: pill (idle/listening/capture-hidden/minimized) + panel (answer/why/more/stealth/transcript/end-confirm) + gallery
- Voz transcription + Who diarization sidecar (engine/worker.js)
- faster-whisper offline fallback (app/stt/stt_worker.py)
- Audio capture: pactl + pw-record, 5 s chunks, system monitor + mic
- Screen capture: slurp + grim
- LLM providers: Gemini (BYOK) + Ollama
- Insight detection heuristic + LLM insight card
- Hyprland noscreenshare stealth, command channel hotkeys
- 164 node tests + 16 pytest tests

## Implemented this pass
- llama.cpp + Saluki provider (OpenAI-compatible), launch/health scripts, Vulkan
- Real-time context engine (app/lib/context.js) with rolling window, observations, summary, source tags, corrections, events
- OCR worker (tesseract 5) + JS helpers (frame hash, bounded queue)
- MCP servers: math (copy of delta-local solver), DuckDuckGo search, fetch, util/time
- Timing instrumentation (app/lib/timing.js)
- Search-context prompt fencing (untrusted data)
- answerWithVision now OCRs the screenshot into context
- captureTick emits timing

## Incomplete / unreliable
- Screen-change detection loop not wired into captureTick (frameChanged helper exists; opt-in via AI_OVERLAY_SCREEN_INTERVAL_MS)
- Transcript corrections not triggered by pipeline (helper exists)
- Saluki tool-calling not verified
- No stage timing persistence / median-p95 report script

## Fixed in the 0.3.4 pass (was "nothing transcribes")
- captureTick is now re-entrancy-guarded and records into unique per-tick
  chunk files: previously a transcription slower than the 5 s interval made
  overlapping ticks record into the same system.wav/mic.wav, corrupting them
  so Voz only ever answered "no samples to transcribe".
- engine worker serializes every command through a queue: concurrent
  transcribe calls on the onnxruntime/LiteRT addons leaked native threads
  (27 threads, ~9 GB repeated model reads) and could wedge inference.
- `capture` command forwards its `region` to the vision path.
- Search results are injected into the ask prompt (fenced as untrusted).
- buildPayload/saveSession/answerQuestion duplicate keys removed; payload now
  carries `autoAnswer` for the settings view.
- Packaged launcher unsets ELECTRON_RUN_AS_NODE (when set in the environment,
  Electron runs as plain Node and `--no-sandbox` aborts the launch).
- renderer/bundle.js is regenerated from lib/ (it had drifted stale).
- Audio targets can be pinned with AI_OVERLAY_SYSTEM_SOURCE / AI_OVERLAY_MIC_SOURCE.

## Missing (new development still needed)
- Post-meeting summary / action items export
- Persistent session history across restarts
- Settings UI
- Multi-monitor placement
- Multi-language transcription config
- macOS content protection

## Blocked
- Bing Search: no API key available; DuckDuckGo used instead
- ROCm/HIP ggml backend: not available in installed llama.cpp (Vulkan only); Vulkan benchmarked and used

## Verified this pass (additional)
- Saluki tool-calling: works with tool_choice="required" (emits function_call with JSON args). With "auto" it may answer directly. Harness should use system prompts + required choice for math.
- OCR: tesseract 5 extracts text + word boxes from screenshots (verified).
- Search: DuckDuckGo HTML returns structured results with snippets.
- Math MCP: solve_math validated against 2+3*4 -> 14.
- Screen monitor: change-driven, off by default (env AI_OVERLAY_SCREEN_INTERVAL_MS).

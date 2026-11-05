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
- Screen-change detection loop not wired into captureTick (frameChanged helper exists)
- Context is synchronous, not debounced event-driven scheduling (debounce timer exists but inference scheduling not wired)
- Transcript corrections not triggered by pipeline (helper exists)
- Saluki tool-calling not verified
- Search results not yet injected into prompt (helper exists)
- No stage timing persistence / median-p95 report script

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

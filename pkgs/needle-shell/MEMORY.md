# needle_shell — Session Memory / Notes

## Purpose
Offline natural-language → real CLI command layer. Deterministic weighted scoring
engine (no LLM required). 7 tools: locate, search, view, listdir, sysops, print, vram.

## Architecture (bounded tree)
main.py → core/tree_runner.py::handle()
  → core/intent_engine.py::pick_tool()  (score_tools → non-CLI reject → compound split → score → negative signals → disambiguate)
  → _extract_<tool>_params() (regex)
  → request_models/<tool>_request.py (Pydantic)
  → wrappers/<tool>_wrapper.py::build_cmd()
  → utils.run() (subprocess, list argv, no shell=True)

Config: core/config.py DEFAULTS deep-merged with ~/.config/needle_shell/keywords.yaml.
Safety: core/snapshot.py (SnapshotManager), tools/revert.py, tools/test_runner.py,
        tools/config_editor.py, agents/orchestrator.py (safe_config_change / nl_config_change).

## Key decisions & changes (this session)
- Hardcoded LLM key removed → env var NEEDLE_LLM_API_KEY (llm_router.py).
- Legacy POSIX-find paths removed: FindWrapper, FindRequest, find_search agent tool.
- Fixed listdir path extraction (word-boundary + explicit path token preference).
- Anchored greeting non-CLI patterns (prevents "grep for hello world" false reject).
- View: "last N lines" → tail, "first N" → head.
- Added Q&A routing: questions with a file target → search (case-insensitive, prefix stripped).
- Added `vram` tool for full `ai-vram` surface (status/list/unload/clear/evict/llama/tts).
- Venv + deps installed at /tmp/opencode/needle-venv (pydantic, pyyaml, requests, pytest).

## Known limitations
- sysops extractor is keyword-based; complex args may not parse.
- compound queries only honor the first clause (by design, tested).
- print requires a configured CUPS printer.
- ls tree mode falls back to `find` when `tree` binary missing.
- `_is_content_question` heuristic relies on a file-like token in the query.

## Test status
196 passed (test_intent.py + test_repair.py). test_routing.py has 0 pytest tests (standalone runner).

# needle_shell -- Technical Documentation

## Architecture Overview

needle_shell maps natural language queries to real CLI commands using a
deterministic weighted scoring engine. No LLM API is required for routing.

```
User query
    |
    v
[main.py] REPL / single-shot
    |
    v
[core/tree_runner.py :: handle()]
    |
    v
[core/intent_engine.py :: pick_tool()]
    |-- _is_non_cli()            reject conversational queries
    |-- _extract_primary_intent()  split compound queries
    |-- _score_tool() x6         weighted regex + signal scoring
    |-- _apply_negative_signals()  penalize competing tools
    |-- _disambiguate()          tiebreaker for close scores
    |
    v
[core/tree_runner.py :: _extract_<tool>_params()]
    regex extraction of structured parameters
    |
    v
[request_models/<tool>_request.py]
    Pydantic validation
    |
    v
[wrappers/<tool>_wrapper.py]
    CLI command builder
    |
    v
[utils.py :: run()]
    subprocess execution
    |
    v
Output printed to console
```

## Directory Structure

```
needle_shell/
    __init__.py             Package init
    __main__.py             python -m needle_shell entry point
    main.py                 REPL and CLI entry point
    utils.py                expand_path(), run(), has(), run_subagent()
    llm_router.py           Legacy LLM router (unused, kept for reference)
    test_intent.py          114 pytest tests for routing engine
    test_repair.py          82 pytest tests for repair/revert system
    test_routing.py         Legacy integration tests (standalone runner)

    core/
        __init__.py
        config.py           Config loader, DEFAULTS, deep_merge, save/load
        intent_engine.py    Scoring engine (the brain)
        tree_runner.py      Orchestrator: score -> extract -> build -> execute
        snapshot.py         Snapshot manager for revert/repair system

    request_models/
        __init__.py
        base.py             BaseRequest (empty Pydantic base)
        fd_request.py       FdRequest (locate via fd)
        rg_request.py       RgRequest (search via ripgrep)
        view_request.py     ViewRequest (bat/cat/head/tail)
        ls_request.py       LsRequest (eza/ls/tree)
        recent_request.py   RecentRequest (find -printf)
        du_request.py       DuRequest (disk usage)
        sys_request.py      SysRequest (system commands)
        print_request.py    PrintRequest (CUPS/lp)
        vram_request.py     VramRequest (ai-vram)

    wrappers/
        __init__.py
        base.py             BaseWrapper: expand -> build_cmd -> run
        fd_wrapper.py       fd command builder
        rg_wrapper.py       rg command builder
        view_wrapper.py     bat/cat/head/tail builder
        ls_wrapper.py       eza/ls/tree builder
        recent_wrapper.py   find -printf builder
        du_wrapper.py       du -sh builder
        sys_wrapper.py      allowlisted system commands
        print_wrapper.py    lp command builder
        vram_wrapper.py     ai-vram command builder

    tools/
        __init__.py
        keyword_manager.py  CLI tool for keyword add/remove/list/test
        test_runner.py      User test suite runner (YAML-based)
        revert.py           Revert tool (snapshot restore)
        config_editor.py    Config editor with safety snapshots

    agents/
        __init__.py
        locate.py           Needle-based locate agent (fd)
        orchestrator.py     Multi-needle orchestration (safe changes)
```

## Core Engine: intent_engine.py

### Scoring Pipeline

1. **Non-CLI fast reject**: _is_non_cli() checks regex patterns and exact
   keyword matches. Quotes are stripped before matching to avoid false
   positives from quoted search terms (e.g., grep for 'hello world').

2. **Compound query splitting**: _extract_primary_intent() splits on
   conjunctions (and, then, after, plus, followed by). The first
   sub-query is always the primary intent.

3. **Per-tool scoring**: _score_tool() evaluates each tool:
   - Regex patterns: +10 points per match (weighted)
   - Signal words: +5 points per match (word-boundary, not substring)
   - Weight multiplier: applied to both

4. **Negative signals**: _apply_negative_signals() penalizes tools:
   - Command verb ownership: if query starts with cat, penalize non-view
   - File path presence: if query has a file path, penalize listdir by -3

5. **Disambiguation**: _disambiguate() breaks ties using:
   - File extension -> view wins (.py, .js, etc.)
   - Directory path (/) -> listdir wins
   - Uppercase word (TODO, FIXME) -> search wins
   - Code symbols (error, warning) -> search wins
   - Bare command names -> their owning tool

### Key Design Decisions

- **Word-boundary matching**: Signal words use \b to avoid false positives.
  "ls" does not match inside "needle_shell".
- **Quote stripping**: Non-CLI detection strips quoted strings first so
  grep for 'hello world' is not flagged as conversational.
- **All-zero disambiguation**: When all tool scores are 0 (bare tokens like
  "utils.py"), the disambiguation loop still runs against all tools.

### Content Questions (Q&A)

Queries that combine a question with a file target (for example
"what is nuclear decay in ~/chem.md") are routed to the `search` tool via
`_is_content_question`, then the search params strip leading question phrasing
to obtain the clean content term (for example "nuclear decay") and default to
case-insensitive matching.

Regexes that remove path references or strip command prefixes use word
boundaries (`\b`) so words like "explain" are not mistaken for the preposition
"in".

## Config System: config.py

### Structure

The config has three top-level sections:
- **tools**: Per-tool signals, patterns, and weights for 6 tools
- **non_cli**: Patterns and keywords for conversational detection
- **disambiguation**: File extensions, directory hints, bare command mapping

### Merge Behavior

User config (keywords.yaml) is deep-merged with DEFAULTS:
- Dicts: recursively merged
- Lists: extended (deduplicated), not replaced
- Scalars: overwritten

### File Locations

- Built-in defaults: hardcoded in DEFAULTS dict
- User overrides: ~/.config/needle_shell/keywords.yaml
- Snapshots: ~/.config/needle_shell/snapshots/

## Param Extractors: tree_runner.py

Each tool has a dedicated _extract_<tool>_params() function that uses regex
to pull structured parameters from the natural language query.

| Extractor       | Key params extracted                                    |
|-----------------|---------------------------------------------------------|
| _extract_locate  | pattern, path, extension, hidden, max_depth             |
| _extract_search  | pattern, path, glob, ignore_case                        |
| _extract_view    | path, lines, tool (auto/bat/cat/head/tail)              |
| _extract_listdir | path, mode (ls/tree/recent/du), count, show_hidden      |
| _extract_sysops  | command, args                                           |
| _extract_print   | path, copies, landscape, duplex, media, quality, pages  |

## Request Models

All models inherit BaseRequest (Pydantic BaseModel). They define typed,
validated parameter schemas for each tool. Validation happens before
command construction, catching bad params early.

## Wrappers

All wrappers inherit BaseWrapper. The base class:
1. Expands ~ in path fields via expand_path()
2. Calls subclass build_cmd() to get command list
3. Runs via utils.run() (subprocess with timeout)

Security measures:
- ViewWrapper: allowlisted viewers (bat, cat, head, tail only)
- SysWrapper: hard allowlist of ~20 safe commands
- No shell=True anywhere

## Repair/Revert System

### Snapshot Manager (core/snapshot.py)

Tracks config + test suite state via JSON archives:
- Creates content-hash-based snapshots (SHA-256, 16-char hex)
- Stores full file content in each snapshot
- Maintains _good_state.json pointer for last known good
- Supports garbage collection with configurable retention

### Test Runner (tools/test_runner.py)

Runs user-defined test cases from YAML:
- Test format: {query: "...", expected_tool: "...", description: "..."}
- Feeds each query through pick_tool() and compares result
- Returns structured result with pass/fail/error counts
- CLI: python -m needle_shell.tools.test_runner run

### Revert Tool (tools/revert.py)

Regular Python script (not a needle tool) for safety operations:
- status: check current vs last known good
- revert: restore config + tests from last good snapshot
- snapshot_and_test: the full safe-change workflow
  1. Create safety snapshot
  2. Apply change
  3. Run tests
  4. If pass -> update good state
  5. If fail -> revert to snapshot

### Config Editor (tools/config_editor.py)

Modifies keywords.yaml with safety checks:
- Every edit auto-creates a safety snapshot
- Signal/pattern/weight management
- Non-CLI pattern management
- Reset to defaults
- CLI: python -m needle_shell.tools.config_editor add-signal locate "rust files"

### Orchestrator (agents/orchestrator.py)

Coordinates safe config changes:
- safe_config_change(): apply + test + revert-on-fail
- nl_config_change(): parse NL instruction, apply, test, revert-on-fail
- NL parser handles: add/remove/set weight/reset/non-cli
- Full status reporting

## Adding a New Tool

1. Create request_models/<tool>_request.py with Pydantic model
2. Create wrappers/<tool>_wrapper.py with build_cmd()
3. Add signals/patterns to DEFAULTS in config.py
4. Add _extract_<tool>_params() to tree_runner.py
5. Wire into _EXTRACTORS and _make_and_execute() in tree_runner.py
6. Add test cases to test_intent.py

## Test Infrastructure

| File            | Tests | Focus                                      |
|-----------------|-------|--------------------------------------------|
| test_intent.py  | 114   | Routing engine, scoring, config, extraction |
| test_repair.py  | 82    | Snapshots, test runner, revert, config editor, orchestrator |

All tests use pytest with fixtures. No hardcoded passes -- every test
genuinely validates behavior. The repair tests use tmp_path and monkeypatch
for full filesystem isolation.

# needle_shell — User Guide

## What is needle_shell?

needle_shell turns plain English into real CLI commands and runs them for you.
No API key, no internet, no LLM needed for routing — everything runs offline.

Type: "find py files in ~/Downloads"
It runs: fd --extension py . ~/Downloads

## Quick Start

```bash
# Interactive REPL
python -m needle_shell

# Single query
python -m needle_shell "grep for TODO in /home/mst"

# Test a routing decision
python -m needle_shell.orchestrator test "find py files" --expected locate
```

## The 7 Tools

| Tool     | What it does                        | Example queries                                    |
|----------|-------------------------------------|----------------------------------------------------|
| locate   | Find files by name (fd)             | "find py files", "where is main.py"                |
| search   | Search file contents (ripgrep)      | "grep for TODO", "find text error"                 |
| view     | Read file contents (bat/cat)        | "cat utils.py", "show me main.py"                  |
| listdir  | List directories (eza/ls/tree)      | "ls /home/mst", "tree src/", "recent files"        |
| sysops   | Run system commands                 | "run uptime", "ps", "free memory"                  |
| print    | Print files (CUPS/lp)               | "print utils.py", "print landscape 2 copies"       |
| vram     | VRAM + resident models (ai-vram)    | "ai-vram status", "unload model x", "llama status" |

Anything conversational ("hello", "what is the meaning of life", jokes, weather, math) is
rejected as "not a CLI query".

## VRAM & AI model management (ai-vram)

needle_shell exposes the local `ai-vram` CLI so you can manage GPU memory and resident
models with natural language.

```bash
# Status / listing
ai-vram status                  # VRAM used/total/free MiB + resident models
ai-vram list                    # resident models: name <TAB> vram MiB <TAB> expires

# Unload / clear
ai-vram unload <model>...       # unload specific models
ai-vram clear                   # unload all resident models (manual VRAM release)
ai-vram evict [--if-full N]     # evict oldest non-used resident model
                                # --if-full N = only if free < N MiB

# llama-rpc model server
ai-vram llama status            # llama-rpc model server state + free VRAM
ai-vram llama stop              # stop llama-rpc server (socket keeps port; next req restarts)

# Breeze TTS service
ai-vram tts status              # Breeze TTS service state + free VRAM
ai-vram tts stop                # stop Breeze TTS -> unloads TTS model from VRAM
```

Natural-language examples:

```bash
python -m needle_shell "ai-vram status"
python -m needle_shell "show vram status"
python -m needle_shell "list resident models"
python -m needle_shell "clear vram"
python -m needle_shell "unload model foo bar"
python -m needle_shell "evict if free below 2048"
python -m needle_shell "ai-vram evict --if-full 4096"
python -m needle_shell "llama status"
python -m needle_shell "stop llama"
python -m needle_shell "tts status"
python -m needle_shell "stop tts"
```

## Asking questions about file content (Q&A)

You can ask natural-language questions about what's inside a file. The shell routes these
to the content search tool (ripgrep) scoped to that file and returns the matching content
with line numbers:

```bash
python -m needle_shell "what is nuclear decay in ~/chem.md"
python -m needle_shell "tell me about beta decay in ~/chem.md"
python -m needle_shell "explain alpha decay in ~/chem.md"
```

## Config Customization (Manual)

Edit ~/.config/needle_shell/keywords.yaml to add your own keywords.

### Add a signal word to a tool

```yaml
tools:
  locate:
    signals:
      - find
      - files
      - rust files      # <-- add your own
    patterns:
      - \b(find|locate)\b
      - \brust\b files  # <-- add your own regex
    weight: 1.0
```

### Add a non-CLI pattern (block conversational queries)

```yaml
non_cli:
  patterns:
    - \b(my custom pattern)\b
  keywords:
    - myword
```

### Adjust tool weight (0-10, default 1.0)

```yaml
tools:
  search:
    weight: 1.5   # boost search scoring by 50%
```

After editing, run the test suite to verify nothing broke:

```bash
python -m needle_shell.tools.test_runner run
```

## Config Customization (with orchestrator)

Use the orchestrator for safe config changes with automatic testing:

```bash
# Add a signal word (tested automatically, reverted if tests fail)
python -m needle_shell.orchestrator change "add rust files to locate"

# Remove a signal
python -m needle_shell.orchestrator change "remove grep from search"

# Set weight
python -m needle_shell.orchestrator change "set weight of locate to 2.0"

# Add non-CLI pattern
python -m needle_shell.orchestrator change "add non-cli keyword myword"

# Reset to defaults
python -m needle_shell.orchestrator change "reset to defaults"
```

### How safe changes work

1. A safety snapshot is created (full config backup)
2. Your change is applied
3. The test suite runs
4. If tests PASS: change is kept, snapshot marked as "good state"
5. If tests FAIL: change is reverted, config restored from snapshot

## Config Customization (with config_editor)

Direct config editing with automatic snapshots:

```bash
# Add signal
python -m needle_shell.tools.config_editor add-signal locate "rust files"

# Remove signal
python -m needle_shell.tools.config_editor remove-signal locate "rust files"

# Add pattern (regex)
python -m needle_shell.tools.config_editor add-pattern locate "\brust\b"

# Set weight
python -m needle_shell.tools.config_editor set-weight locate 2.0

# Show current config
python -m needle_shell.tools.config_editor show

# Show user overrides only
python -m needle_shell.tools.config_editor show-user

# Reset to defaults
python -m needle_shell.tools.config_editor reset
```

## Custom Test Suite

Define your own test cases in ~/.config/needle_shell/tests/custom_tests.yaml:

```yaml
tests:
  - query: "find py files in /home/mst"
    expected_tool: "locate"
    description: "basic file finding"

  - query: "grep for TODO"
    expected_tool: "search"
    description: "code search"

  - query: "cat main.py"
    expected_tool: "view"
    description: "read a file"

  - query: "ls /home/mst/needle_shell"
    expected_tool: "listdir"
    description: "list directory"

  - query: "print utils.py"
    expected_tool: "print"
    description: "print a file"

  - query: "run uptime"
    expected_tool: "sysops"
    description: "system command"

  - query: "ai-vram status"
    expected_tool: "vram"
    description: "vram status"
```

### Manage test cases via CLI

```bash
# Run test suite
python -m needle_shell.tools.test_runner run

# Add a test case
python -m needle_shell.tools.test_runner add "find rust files" locate

# List test cases
python -m needle_shell.tools.test_runner list

# Remove a test case
python -m needle_shell.tools.test_runner remove "find rust files"
```

### Run tests via orchestrator

```bash
python -m needle_shell.orchestrator test-suite
python -m needle_shell.orchestrator test "find py files" --expected locate
```

## Repair Tool

The repair tool reverts config and test suite to the last known good state.

### Check status

```bash
python -m needle_shell.tools.revert status
```

### Revert to last known good state

```bash
python -m needle_shell.tools.revert revert
```

### Create a manual snapshot

```bash
python -m needle_shell.tools.revert snapshot
```

### List snapshots

```bash
python -m needle_shell.tools.revert list
```

### How it works

- Every config edit via config_editor creates a safety snapshot
- Every orchestrator change creates a safety snapshot + runs tests
- On test failure: snapshot is restored automatically
- On test success: snapshot is marked as "good state"
- The "good state" marker persists across future test failures
  (it represents a known-working configuration)

### Full status

```bash
python -m needle_shell.orchestrator status
```

Shows: snapshot count, current/good state, test pass rate, file locations.

## Troubleshooting

### Config file is corrupted

```bash
# Reset to built-in defaults
python -m needle_shell.tools.config_editor reset

# Or revert to last known good state
python -m needle_shell.tools.revert revert
```

### Test suite is corrupted

```bash
# Delete the test file and start fresh
rm ~/.config/needle_shell/tests/custom_tests.yaml

# Or revert to last known good state
python -m needle_shell.tools.revert revert
```

### Routing is wrong after config change

```bash
# Check what the engine picks
python -m needle_shell.orchestrator test "your query" --expected your_tool

# Revert all changes
python -m needle_shell.tools.revert revert
```

### Check what changed

```bash
# Show user overrides
python -m needle_shell.tools.config_editor show-user

# Show full merged config
python -m needle_shell.tools.config_editor show

# Check if state differs from good state
python -m needle_shell.tools.revert status
```

### Manual recovery

```bash
# List available snapshots
python -m needle_shell.tools.revert list

# Create a snapshot before experimenting
python -m needle_shell.tools.revert snapshot

# Make changes...

# Revert if needed
python -m needle_shell.tools.revert revert
```

## File Locations

| File                                              | Purpose                    |
|---------------------------------------------------|----------------------------|
| ~/.config/needle_shell/keywords.yaml              | User config overrides      |
| ~/.config/needle_shell/tests/custom_tests.yaml    | User test cases            |
| ~/.config/needle_shell/snapshots/                 | Snapshot archives          |
| ~/.config/needle_shell/snapshots/_good_state.json | Last known good marker     |
| ~/.config/needle_shell/snapshots/_current.json    | Current state pointer      |

## Environment Variables

- `NEEDLE_LLM_API_KEY` — optional key for the legacy LLM router (`llm_router.py`),
  which talks to a local Unsloth/Qwen server at http://127.0.0.1:8888/v1.
  The deterministic router does not need this.

## Running the tests

```bash
# Full suite
python -m pytest needle_shell/ -q

# Single module
python -m pytest needle_shell/test_intent.py -q
python -m pytest needle_shell/test_repair.py -q
```

## Summary

needle_shell is an offline, deterministic natural-language → CLI layer with 7 tools
(locate, search, view, listdir, sysops, print, vram), a safety/revert system around
config changes, and optional content Q&A over files. Everything runs locally.

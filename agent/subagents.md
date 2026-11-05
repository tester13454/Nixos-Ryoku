# Subagents available to the repair agent

You are the MAIN repair agent (Saluki, running locally through Ollama inside
omp). You may delegate focused, low-resolution work to two registered
project subagents; both are registered in `.omp/agents/` in this worktree,
spawned through the **task tool with the `agent:` field**:

```json
{"context": "<shared background>", "tasks": [
  {"name": "YmlHunt", "agent": "needle-scout", "task": "...", "solutionSpace": "..."}
]}
```

They run headless at yolo tier; the task call is your authorization for
them, and the orchestrator's deny map (`sudo`, `git push`, activation,
`eval`, `computer`, `browser`) is inherited — do not try to route around
it, the call fails closed.

## needle-scout

- What: a bash-only specialist shells out to `needle-shell`, the
  deterministic natural-language → CLI router (fd/rg/bat/ls/find under the
  hood; local, offline, zero model cost).
- Good assignments: "find all .yml files under modules/", "list recent
  files in pins/", du of the repo, view a specific file.
- Limits: it CANNOT reason, diagnose, or edit. It returns raw CLI output.
- Direct fallback (no subagent): plain `needle-shell "<query>"` — it is on
  your PATH via the orchestrator.

## gemma-scout

- What: a `ollama/gemma4:e2b` (local Ollama) specialist for tiny prose
  jobs: classifying an error message, summarising a log excerpt, drafting
  a one-line hypothesis. Read-only tools (`read`, `grep`, `glob`).
- Limits: never let it decide anything that lands in the tree; it is a
  summariser, not a reasoner. Its verdicts are inputs to YOUR verification.

## Web search — encouraged

Use `web_search` freely and early: look up NixOS options that changed
shape, upstream release notes, exact error strings. Cite the source in
your report alongside the failure-log line your fix answers to. The
delta guards (credential scan, fetch-URL guard, assertion integrity) are
what stop fetched knowledge from poisoning the tree — they re-run on your
work regardless of where an idea came from.

## Rules

- Subagents never edit files and never run builds; you verify everything
  they report before acting on it.
- Prefer needle-scout for anything a CLI can answer; gemma-scout only when
  a short prose answer is genuinely useful; yourself for all reasoning.
- Record in your report which subagent (if any) you used and for what.

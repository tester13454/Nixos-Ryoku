# agent/pipeline.md — how updates work here, and how repairs fit in

Condensed from docs/NIXIFIED.md (read it for the full picture). This is the
context you need to reason about a failed update.

## The update pipeline (`nixified update`)

1. `pins doctor --save-baseline` — snapshot of live-system health (graphics
   stack, audio, PAM, critical services)
2. `nix flake update` — every input moves to its newest locked rev
3. `sudo nixos-rebuild switch` — build + activate. **A failure here is what
   summoned you.** The log you were given is this step's output.
4. Pin guard (`pins apply`) — retires expired pins
5. `check-updates` — reports newer upstream versions of pkgs/* entries
6. `pins doctor --compare` — post-activation health vs the baseline;
   regressions trigger RCA (`nix store diff-closures`), a rollback offer,
   and a `pin-suggestion:` line for known culprits
7. Commit + push — **held back** when the doctor found regressions or a
   rollback happened; a known-broken `flake.lock` never reaches the remote
8. Clean — prune generations (keep 3), gc, optimise

## The state you start from

The failed update leaves the working tree with:
- a **bumped `flake.lock`** describing the update that failed to build —
  this is intentional, for inspection. Your fix may keep it (if you repair
  the config to accept the new world), revert parts of it, or add pins.
- possibly a regenerated `pins-lock.nix`
- possibly other tracked modifications

The worktree you operate in contains exactly this state, committed as the
base commit. `git diff HEAD` shows what has changed since.

## What "fixed" means

The orchestrator merges your work only when the harness is green, then a
human approves the switch, then the post-switch doctor compares live
health against the pre-update baseline. So:

- You must make the system **build and evaluate** — that is provable from
  the worktree.
- You cannot make the system **behave** — that is what the doctor and the
  human are for. Prefer fixes whose behavioral risk you can argue is low,
  and say so explicitly in your report.

## The two repair idioms

1. **Fix forward** — change the config to accept the new world (updated
   option names, new hashes, wrapper changes). Preferred when the new
   version is fine and only the config lagged.
2. **Pin back** — freeze a package at a known-good version with a
   retirement condition (docs/pins.md). Preferred when the new version is
   the problem (glibc-era breaks, re-tagged upstreams, wrapper-format
   changes). The pins-digest in agent/generated/ lists every active pin
   with its rationale — read it first; your failure class may already have
   a known fix to model after.

## Ground rules

Minimal diff, cite the log line your fix answers to, and keep secrets out
of the tree. Building is the cheap proof; `nixos-rebuild switch` and
`sudo` are available when the operator authorizes them, and a switch is
the only way to prove behavior — say what you activated.

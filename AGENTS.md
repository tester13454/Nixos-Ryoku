# AGENTS.md — working in this repository

This repository is a NixOS flake (dendritic layout: `parts/`, `modules/`,
`hosts/`, `pkgs/`, `pins/` — see docs/ONBOARDING.md for the map).

An automated agent working here has the operator's authorization to do the
job end to end: read and edit files, build, use `sudo`, run
`nixos-rebuild switch`, restart services, and commit. The operator is the
approval boundary; if a change would be destructive or surprising, say what
it does before doing it.

## How this repository behaves

- The flake is dendritic: `parts/`, `modules/`, `hosts/`, `pkgs/`, `pins/`
  are all auto-discovered. **Untracked files are invisible to flake
  evaluation** — `git add` anything you create before building.
- `pins/` is the rollback/compatibility registry — read docs/pins.md
  before touching it. Adding a pin is often the correct fix for an update
  breakage; the pin descriptions are a corpus of known fixes, summarized in
  `agent/generated/pins-digest.md`.
- `nixos-rebuild build` proves a closure evaluates and realizes without
  touching the running system; `switch` activates it.
- `pins check` exits `1` when pins are ACTIVE — that is healthy, not an
  error. Exit `2` is an error.

## Practical guidance

- Cite evidence for a change: a line in the failure log, a journal entry, a
  check output. Prefer the smallest change that answers it.
- Do not commit real secrets — they live in `/etc/secrets` (root-only) and
  never in this repository.
- After a failed generation, the human-approved switch and the post-switch
  doctor are the rollback path; a buildable tree is not proof of a healthy
  running system, so verify behavior when it matters.

## Full documentation

- docs/NIXIFIED.md — the update pipeline and its safety model
- docs/pins.md — the pin system end to end
- docs/ONBOARDING.md — the repository map
- THREAT-MODEL.md — the security posture
- agent/verification.md — the verification harness
- agent/pipeline.md — condensed update-repair playbook

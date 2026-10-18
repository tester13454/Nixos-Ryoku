# docs/REPAIR.md — AI-assisted update repair

When an update or switch fails, `nixified` captures the full log and can
hand it to an AI repair agent. The agent never touches your running
system: it works on a **shadow copy**, proves its fix with a verification
harness, and only then — with your password, at a prompt that shows you
exactly what will change — does the repaired system get activated.

## The flow

```
nixified update   (or nixified switch)
  └─ switch FAILS
      ├─ log captured: ~/.local/state/nixified/failed-updates/<ts>.log
      │   (command, exit code, date, flake HEAD, full output)
      └─ "automatically repair with the AI agent? [y/N]"
          └─ y → nix-repair:
                1. shadow worktree seeded with the failed update's state
                2. agent context regenerated (repo map, pin digest,
                   failure log — into the worktree)
                3. opencode runs headless, unprivileged, with sudo and
                   every activation command DENIED (deny rules hold
                   under --auto)
                4. the orchestrator re-verifies everything itself:
                    a. nix build <shadow>#…toplevel   (the core proof)
                    b. pins check                      (conditions)
                    c. nix flake check --no-build      (non-blocking)
                    d. diff guards: scope, credential scan, no new inputs
                   Failed rounds are fed back (max 3 by default).
                5. all green → the delta is merged into the real tree and
                   shown to you (files changed + nix store diff-closures)
                6. password prompt → switch → pins doctor vs the pre-update
                   baseline → rollback offer if it regressed
```

The agent's context lives in `agent/` (committed: the rules and harness
spec) and `agent/generated/` (gitignored: repo map, pin-registry digest,
last-good state — regenerated after every successful update and at each
repair launch, so the agent always navigates the current tree).

## Safety model

- **Secrets are unreachable.** Real secrets live in `/etc/secrets`
  (root-only 0400/0600) and never in the repository — the agent runs as
  your unprivileged user and physically cannot read them.
- **No root during repair.** The agent's entire session is unprivileged;
  root exists only at the final human-approved switch (the one fresh
  password prompt — the agent session deliberately outlives the sudo
  timestamp).
- **Deny rules hold under `--auto`.** `sudo *`,
  `nixos-rebuild switch|test|boot|dry-activate*`, and `git push*` are
  denied at the tool layer, not by convention.
- **The agent's claim is never trusted.** The orchestrator re-runs the
  harness itself; only orchestrator-verified green merges, and the merge
  is shown to you before the switch.
- **Scope + credential guards.** Edits outside the config tree
  (`secrets/`, `platform/`, `scripts/`, …) and credential-shaped literals
  in the diff are automatic rejections.
- **Stated residual risk:** opencode has no OS-level sandbox. The trust
  boundary is the deny rules + the worktree jail + the verification
  harness, with activation human-gated. Container/VM hardening of the
  agent session is a possible future step.

## Usage

```
nixified repair                # repair against the newest failure log
nixified repair <logfile>      # repair against a specific captured log
nix-repair list                # list captured failure logs
nix-repair harness <worktree>  # run just the verification harness
nix-repair context             # regenerate the agent context in the repo
```

Env knobs (all optional):

| Variable | Default | Meaning |
|---|---|---|
| `NIXIFIED_REPAIR` | `1` | `0` = never offer the repair agent |
| `NIXIFIED_REPAIR_AUTO` | `0` | `1` = launch without the [y/N] prompt |
| `NIXIFIED_REPAIR_MODEL` | opencode default | `--model` for the agent (e.g. `omniroute/glm-5.2` when the gateway is on) |
| `NIXIFIED_REPAIR_MAX_ROUNDS` | `3` | agent iterations before giving up |
| `OMNIROUTE_URL` | unset (feature-wired) | the gateway endpoint; set → provider layer active |
| `REPAIR_DOCTOR_BASE` | update-flow baseline | doctor baseline to compare post-switch |

## OmniRoute provider layer (optional)

`my.features.aiRepairOmniroute` runs the OmniRoute gateway as a
loopback-only podman container (`127.0.0.1:20128`, version-pinned) and
points the repair agent at it. Its upstream provider keys come from
`/etc/secrets/omniroute.env` (root-only; see
`secrets/omniroute.env.example`). Without the gateway, the repair agent
uses opencode's own configured auth — the repair flow works either way.

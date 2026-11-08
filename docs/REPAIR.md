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
          3. the agent (omp by default, opencode fallback) runs headless,
                   unprivileged, fully autonomous — and fenced:
                   sudo/activation/push are pattern-denied at the tool
                   layer (omp holds this in unattended mode via
                   bash.patterns + tools.approval; eval/computer/browser
                   are capability-denied — eval can bypass bash-pattern
                   approval in headless sessions, oh-my-pi #10124),
                   file-writing shell primitives stay out of the
                   opencode allowlist, impure/--expr eval forms are
                   denied (eval-time fetchurl is an exfiltration
                   channel), and orchestrator git runs with hooks
                   disabled. Web search is ENCOURAGED — the delta guards,
                   not the sandbox, stop fetched knowledge from landing
                   unpruned. Subagents: needle-scout (deterministic
                   needle_shell CLI router) and gemma-scout (local
                   gemma4:e2b for tiny prose jobs) — both registered in
                   .omp/agents for omp, documented in agent/subagents.md
          4. the orchestrator re-verifies everything itself — seven
                   non-activating checks, with detail outputs OUTSIDE the
                   worktree: the agent sees only per-check verdicts, guard
                   specifics surface to the human at review:
                    a. nix build <shadow>#…toplevel   (the core proof)
                    b. pins check                      (conditions)
                    c. sibling-host evaluation        (templates skipped)
                    d. diff guards: scope, credential scan, no new inputs
                    e. security regression guard — wrappers, firewall
                       ports, users/groups, trusted-users, passwordless
                       sudo, sshd: only LOOSENING fails (Case C catcher)
                    f. fetch-URL guard — query-string URLs and stray
                       builtins.fetch* rejected (exfil hallmark)
                    g. assertion integrity — removed assertion lines
                       rejected outright
                   Failed rounds feed verdicts back (max 3 by default).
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
- **Deny rules hold unattended.** omp runs `--print` headless (a headless
  session cannot answer a prompt — it fails closed) at `approvalMode: yolo`
  with explicit denies; opencode runs `--auto` where deny rules hold too.
  `sudo *`, `nixos-rebuild switch|test|boot|dry-activate*`, and `git push*`
  are pattern-denied; omp additionally gets `doas`, `curl|sh` remote-exec
  and compound-sudo variants; `eval`, `computer`, `browser` are
  tool-denied (eval bypasses bash-pattern approval in headless sessions —
  oh-my-pi #10124). File-writing shell primitives (cat/sed/find) are
  excluded from the opencode allowlist; impure and `--expr` evaluation
  forms are denied on both harnesses (eval-time `builtins.fetchurl` would
  be a network exfiltration channel); the orchestrator's own git
  operations run with hooks disabled.
- **Web search is allowed on purpose.** The agent is encouraged to look
  up option renames, release notes and error texts instead of guessing;
  the scope/credential/fetch guards mechanically bound what searched
  knowledge can do to the tree.
- **The agent's claim is never trusted.** The orchestrator re-runs the
  harness itself; only orchestrator-verified green merges, and the merge
  is shown to you before the switch. Harness detail outputs live outside
  the worktree — the agent sees verdicts only, which also shrinks the
  prompt-injection surface in its feedback channel.
- **Security regression guard (Case C).** The harness evaluates
  security-relevant options (setuid wrappers, firewall, users/groups,
  trusted-users, passwordless sudo, sshd) before and after the agent's
  work and rejects any loosening — a buildable-but-weakened repair does
  not pass. Wrapper changes are permitted only through `pins/` (the
  sanctioned mechanism — see pins/hyprland-elf-wrapper.nix), and then
  surface as notes in the human review.
- **Stated residual risk:** a successful build proves the system
  builds, not that it is safe or correct. Runtime behavior is covered by
  the post-switch doctor (now with a system-wide failed-units sweep) and
  one-key rollback. The final human approval remains the load-bearing
  trust boundary. opencode has no OS-level sandbox; the trust stack is
  deny rules + no write primitives + worktree jail + unprivileged user +
  harness + human review. Container/VM hardening of the agent session is
  a possible future step.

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
| `NIXIFIED_REPAIR_HARNESS` | `auto` | `omp` (default when installed), `opencode` fallback, or force either |
| `NIXIFIED_REPAIR_MODEL` | `ollama/saluki` | harness `--model` (e.g. `omniroute/glm-5.2` via the gateway) |
| `NIXIFIED_REPAIR_THINKING` | `off` | omp `--thinking` for the main model (Saluki's template rejects omp's default `high`) |
| `NIXIFIED_REPAIR_MAX_ROUNDS` | `3` | agent iterations before giving up |
| `OMNIROUTE_URL` | unset (feature-wired) | the gateway endpoint; set → provider layer active |
| `REPAIR_DOCTOR_BASE` | update-flow baseline | doctor baseline to compare post-switch |

## Models: local Saluki, local subagents

- **Main agent**: Underdog Saluki 27B (Qwen3.8-27B tool-calling tune in a
  7.9 GB IQ2 GGUF) served by Ollama as `saluki`. `my.preflight.salukiModel`
  downloads the pinned GGUF and runs `ollama create saluki`; both the
  download and the registration are skip-if-complete. Runs fully offline.
- **Subagents** (local, registered in the worktree's `.omp/agents/`):
  `needle-scout` — deterministic `needle-shell` NL→CLI router (no model),
  and `gemma-scout` — `ollama/gemma4:e2b` for tiny prose classification.
  Both are read-only by tool grant; see agent/subagents.md.
- **OmniRoute (optional)** remains the provider layer for cloud reroutes
  when you want them; the repair flow works fully without it.

## OmniRoute provider layer (optional)

`my.features.aiRepairOmniroute` runs the OmniRoute gateway as a
loopback-only podman container (`127.0.0.1:20128`, version-pinned) and
points the repair agent at it.

Provision its upstream provider keys with **`sudo ./scripts/omniroute-setup.sh`**:
it walks you through the providers that matter (51 quick picks), then the
full OmniRoute API-key catalog (214 more, drawn from OmniRoute's own
provider registry), then the OAuth/local/free ones — which need the
dashboard rather than an env var — and finally a custom `KEY=VALUE` line.
Keys are read with `read -s`, never echoed or logged, and land in
`/etc/secrets/omniroute.env` (0600 root:root). The container's
`ConditionPathExists` gate opens as soon as that file exists, and the
script restarts and health-checks the gateway afterwards.

The same variables are the providers' standard ones, so a key placed
there also works directly in opencode.

Without the gateway, the repair agent uses opencode's own configured
auth — the repair flow works either way.

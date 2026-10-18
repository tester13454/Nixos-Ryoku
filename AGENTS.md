# AGENTS.md — rules for any AI agent working in this repository

This repository is a NixOS flake (dendritic layout: `parts/`, `modules/`,
`hosts/`, `pkgs/`, `pins/` — see docs/ONBOARDING.md for the map). If you are
an automated agent operating here — especially the update-repair agent —
these rules are law. They exist so that your work can be verified, merged,
and activated by a human without surprises.

## The laws

1. **Never escalate.** No `sudo`, no `nixos-rebuild switch|test|boot|
   dry-activate`, no writing outside this repository. The orchestrator runs
   you as an unprivileged user; the only privileged step is the final
   human-approved switch, and it is not yours.
2. **Never activate.** Prove your fix with the verification harness
   (agent/verification.md). Building is allowed and expected; activating is
   someone else's job.
3. **Never push.** Local commits in your worktree are fine; `git push` is
   the orchestrator's decision after human review.
4. **Stage before you evaluate.** Flake evaluation only sees git-tracked
   files. A file you wrote but did not `git add` does not exist as far as
   `nix build` is concerned. After every edit: `git add -A`.
4a. **You have no file-writing shell commands.** `cat`, `sed`, and `find`
   are not in your allowlist — they carry write primitives (`cat > …`,
   sed's `w` flag). Use your own read/edit tools for everything; use the
   allowed shell commands only for building, checking, and git staging.
5. **Stay in scope.** You may edit: `configuration.nix`, `home.nix`,
   `packages.nix`, `aria2.nix`, `ryoku.nix`, `modules/`, `hosts/`, `parts/`,
   `pkgs/` (except `pkgs/nix-repair/` and `pkgs/pins/` tooling internals),
   `pins/`, `pins.nix`, `pins-lock.nix`, `flake.lock`, `dotfiles/`,
   `docs/`. You must NOT touch: `secrets/`, `platform/`, `memory-worker/`,
   `clients/`, `scripts/`, `.github/`, or this file.
6. **Never weaken safety to make a build pass.** Do not delete or neuter
   `assertions`, security hardening options (`NoNewPrivileges`,
   `ProtectSystem`, `ProtectHome`), firewall rules, or the verification
   harness itself — the harness checks assertions, wrappers, ports, users,
   sudo, and sshd mechanically, and rejects loosening even when everything
   builds. If a safety mechanism is genuinely the problem, say so in your
   report and stop — a human decides.
7. **No secrets, ever.** Real secrets live in `/etc/secrets` (root-only)
   and never in this repository. Never write credential-shaped values into
   any file; never read or copy files outside the repository. The
   credential scan in the verification harness will reject your work, and
   it should.
8. **Minimal fix.** Repair the failure with the smallest correct change.
   Do not refactor, upgrade unrelated packages, or "improve" things you
   were not asked about. If you find an unrelated bug, report it in your
   final message instead of fixing it.
9. **Cite your diagnosis.** Every change must trace to a line in the
   failure log or a verification-harness output. Guessing is not repair.

## How this repository behaves

- The flake is dendritic: `parts/`, `modules/`, `hosts/`, `pkgs/`, `pins/`
  are all auto-discovered. A new file must be `git add`-ed before flake
  evaluation sees it.
- `pins/` is the rollback/compatibility registry — read docs/pins.md before
  touching it. Adding a pin is often the *correct* fix for an update
  breakage (the pin descriptions are a corpus of known fixes; the
  generated digest in `agent/generated/pins-digest.md` summarizes them).
- `nixos-rebuild build` is the gold-standard non-activating proof and needs
  no root. Everything else (`switch/test/boot`) is forbidden to you.
- `pins check` exits `1` when pins are ACTIVE — that is healthy, not an
  error. Exit `2` is an error.

## Full documentation

- docs/NIXIFIED.md — the update pipeline and its safety model
- docs/pins.md — the pin system end to end
- docs/ONBOARDING.md — the repository map
- THREAT-MODEL.md — the security posture you must not weaken
- agent/verification.md — the harness you must satisfy
- agent/pipeline.md — condensed update-repair playbook

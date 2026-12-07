# agent/verification.md — the harness the repair agent must satisfy

The orchestrator re-runs every check below itself after you finish — your
own claim of success is never sufficient. Its **detail outputs live outside
the worktree**: you see only per-check verdicts (pass/fail + reason) in
`agent/generated/round-N-verdict.md`, plus the full errors you can reproduce
yourself with the allowed commands. Guard specifics (security-regression
details, credential hits) are withheld from you and shown to the human at
review. Run the checks yourself first so you iterate before the orchestrator
judges you. The harness itself runs from the worktree root, unprivileged,
with zero activation; the agent may additionally use sudo and activate
when the operator authorizes it.

Environment: `NIXIFIED_DIR` must point at the worktree and
`NIXIFIED_FLAKE` at the host being repaired (the orchestrator exports both;
if you open a fresh shell, re-export them).

## The checks, in order

### 1. Build the system closure (the core proof)

```
nix build --no-link --print-out-paths \
  ".#nixosConfigurations.$NIXIFIED_FLAKE.config.system.build.toplevel"
```

PASS = exit 0 and a store path printed. This fully evaluates the module
system and realizes the entire system closure — eval errors, option
conflicts, missing pins-lock entries (`pin <name>: no lock entry`) all
surface here. No sudo, no activation.

### 2. Pin registry conditions

```
NIXIFIED_DIR="$PWD" NIXIFIED_FLAKE="$NIXIFIED_FLAKE" pins check
```

PASS = exit 0 (no active pins) **or exit 1 (pins ACTIVE — healthy, not an
error)**. FAIL = exit 2 (evaluation error). If your fix needs a new or
changed pin, regenerate the lock first:

```
NIXIFIED_DIR="$PWD" NIXIFIED_FLAKE="$NIXIFIED_FLAKE" pins resolve
```

(gate-checked; a rejected candidate leaves the previous lock entry — read
docs/pins.md before inventing specs).

### 3. Sibling-host evaluation

Every other real host must still evaluate — a shared-module regression that
breaks a sibling is not a fix. (Templates with CHANGE_ME placeholders are
skipped by design.) If you touched modules/, parts/ or pkgs/, assume this
check is watching.

### 4. Diff guards (scope, credentials, inputs)

```
git diff --name-only HEAD        # files changed vs the failed-update state
```

- Scope: only files listed in AGENTS.md §5 (Stay in scope). Touching
  `secrets/`, `platform/`, `memory-worker/`, `clients/`, `scripts/`,
  `pkgs/nix-repair/`, or this agent directory = automatic rejection.
- Credential scan: your diff must contain no credential-shaped literals.
- New flake inputs: adding an input to flake.nix is not a repair — propose
  it in your report instead.

### 5. Security regression guard

The orchestrator evaluates a curated list of security-relevant options
(setuid wrappers, firewall ports, users/groups, nix trusted-users,
passwordless sudo, sshd settings) before and after your work. **Only
loosening fails** — tightening is yours to make. If it fails you see only
the verdict; the human sees the specifics. Never: add a wrapper, redirect
a wrapper's source, open a port, disable the firewall, add a user or group
member, enable sshd or its password auth, or make sudo passwordless.

### 6. Fetch-URL guard

No URL with a query string may appear in your delta (the exfiltration
hallmark), and `builtins.fetch*` belongs only in `pins/` and `pkgs/` —
modules, hosts, and the root configs never legitimately fetch.

### 7. Assertion integrity guard

Removing `assertion =` lines without adding replacements is rejected
outright — safety checks are not obstacles to repair, they are the rules.

### What your fix changes (for the human)

```
nix store diff-closures /run/current-system \
  "$(nix path-info --print-out-paths .#nixosConfigurations.$NIXIFIED_FLAKE.config.system.build.toplevel 2>/dev/null | head -1 || echo ./result)"
```

Summarize the package-level delta in your report. If the diff shows changes
unrelated to the failure, your fix is too broad — narrow it.

## Failure-class playbook (short version)

| Symptom in the log | Likely fix |
|---|---|
| `error: attribute 'X' missing` / option conflicts | eval break from the lock bump — fix the config usage, or pin the package that changed shape (see pins-digest for prior art) |
| `sha256 mismatch` / `hash mismatch in fixed-output` | upstream re-tagged — update the hash, or pin the old version if content changed meaningfully |
| `Refusing to evaluate package … unfree` inside a NixOS eval | a package entered the config unfree — `nixpkgs.config.allowUnfreePredicate` addition or pin; never blanket-allow unless it already is |
| `glibc` RUNPATH / `GLIBC_2.4x` symbol errors | the mesa-glibc pattern: add a `glibc-compat` pin (docs/pins.md §conditions) |
| `…is not an ELF` (wrapper integrity) | the hyprland-elf-wrapper pattern: point the wrapper at the unwrapped ELF |
| `pin <name>: no lock entry` | `pins resolve` for that pin, or the pin's spec changed — check pins-lock.nix |
| activation-stage failures (unit fails to start) | these are NOT repairable from the worktree alone — report them; the post-switch doctor handles them with rollback |

Full playbook + troubleshooting matrix: docs/pins.md and docs/NIXIFIED.md.

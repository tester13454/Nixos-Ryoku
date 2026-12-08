# nixified — the one command that manages this machine

`nixified` is the daily driver for this flake: one command that updates every
input, rebuilds and activates the system, verifies the result, commits and
pushes, and cleans the store. It wraps the `nix`/`nixos-rebuild`/`git` dance
you would otherwise type by hand — and adds two things plain commands can't
give you: a **pin registry** that protects known-fragile packages from
moving underneath you, and a **doctor** that detects when an update broke
something, rolls you back, and tells you exactly which pin to add.

    nixified update

That's the whole routine. The rest of this page explains what that command
actually does, the other subcommands, and how to drive edge cases.

---

## TL;DR — the commands you'll actually use

| You want to…                                    | Run                                  |
|---|---|
| Update everything (the normal weekly routine)   | `nixified update`                    |
| Apply config edits you just made                | `nixified switch`                    |
| Stage the next boot without switching now       | `nixified boot`                     |
| See what's dirty in the repo                    | `nixified diff`                      |
| Evaluate the flake (CI-style sanity check)      | `nixified check`                     |
| Free disk space (prune + gc + optimise)         | `nixified clean`                     |
| Manage a pin without remembering toolkit syntax | `nixified pin …` (passthrough)       |

`nixified` with no arguments prints the full usage.

---

## What `nixified update` actually does

In order, every time:

1. **Doctor baseline** — `pins doctor --save-baseline` snapshots the health of
   every pin-protected package *before* anything changes. If the update
   goes wrong, this is what "wrong" gets compared against.
2. **`nix flake update`** — bumps every input in `flake.lock`
   (nixpkgs, home-manager, NUR, ryoku, …) to the latest locked rev.
3. **`sudo nixos-rebuild switch`** — builds the new system and activates it.
   If this fails, nothing else runs; your running system is untouched.
3b. **Boot-chain re-sign** — on a machine with the Fortnite mode enabled,
   the hook runs `sudo cachyos-eac-sign`. A switch rewrites the boot manager
   and the kernel copies on the ESP and drops their Secure Boot signatures, so
   without this the next reboot is refused; signing is idempotent and never
   touches the CachyOS-signed files. Skipped everywhere else, and the switch is
   not undone if signing fails (it warns instead). `NIXIFIED_NO_SIGN=1`
   disables it.
4. **Pin guard** — `pins apply` removes any pin whose expiry condition has
   been satisfied (e.g. "keep Mesa at 26.2 until upstream fixes the Hyprland
   crash" — once nixpkgs moves past it, the pin retires itself). With
   `NIXIFIED_PINS_RESOLVE=1` it also re-resolves floating pins
   (`mesa->=26.2` style specs) to the newest matching version.
5. **`check-updates`** — compares every local package in `pkgs/*` against
   its upstream and *reports* newer versions. Nothing is bumped unless you
   ask (`NIXIFIED_UPDATES_AUTO=1` applies them, build-verified).
6. **Doctor verification** — `pins doctor --compare <baseline>`. This is the
   interesting part. If the comparison finds a regression (a pinned package
   moved and broke its gate check):
   - it prints a **root-cause analysis** (`pins doctor --rca old new`),
     diffing the two system closures;
   - it offers a **one-key rollback** to the previous generation
     (automatic with `NIXIFIED_AUTO_ROLLBACK=1`);
   - it proposes the **exact pin command** that would have prevented the
     break, and can create it for you on the spot;
    - after a rollback it **skips the commit** by default, so a broken
      `flake.lock` never reaches the remote — and declining the rollback
      holds the commit back too (`NIXIFIED_COMMIT_DESPITE_FAILURES=1`
      overrides);
7. **Commit + push** — stages `flake.lock`, `pins-lock.nix` and all *tracked*
   modifications, commits (`chore(flake): update <date>`) and pushes.
   Untracked files are deliberately left alone — downloads, secrets and
   scratch never get swept into an update commit.
8. **Clean** — prunes system + user generations down to the last
   3 (configurable), garbage-collects dead store paths, and hardlinks
   duplicate files (`nix store optimise`).

Every step prints a `==>` line as it runs, so a failed step is always visible
with the context around it.

---

## Commands in detail

### `nixified update [flake-args] [-- rebuild-args]`

The full pipeline above. Arguments before `--` go to `nix flake update`;
arguments after go to `nixos-rebuild switch`. With no `--`, everything is a
rebuild arg — so these both work:

    nixified update --show-trace
    nixified update -- --show-trace

You'll rarely need flake args, but e.g. a single-input refresh:

    nixified update --update-input nixpkgs -- --show-trace

### `nixified switch`

Rebuild and activate with **no flake update and no commit** — this is "apply
my edits". Both `nixified switch --show-trace` and
`nixified switch -- --show-trace` are accepted. On a machine with the Fortnite
mode enabled the run ends by re-signing the boot chain
(`sudo cachyos-eac-sign`), so the rebuilt boot manager still passes Secure
Boot; rebooting is the only step left for you.

### `nixified boot`

Same as `switch`, but only stages the new system for the *next* boot. Useful
for big changes you don't want to activate while a game is running.

### `nixified check`

Runs `nix flake check` on the flake directory. Note the `packages` output
currently fails on unfree licenses (pre-existing, cosmetic) — host
configurations evaluate clean.

### `nixified diff` (alias: `status`)

`git status --short --branch` + `git diff --stat` for the flake dir. Quick
"what have I touched / am I ahead of origin" glance.

### `nixified clean` (alias: `gc`)

Prune generations + `nix store gc` + `nix store optimise`. Runs
automatically at the end of `update` unless disabled.

### `nixified pin …` (alias: `pins`)

Passthrough to the pin toolkit — everything in
[docs/pins.md](pins.md) is reachable as `nixified pin check`,
`nixified pin add …`, etc., so muscle memory only needs one entry point.

---

## Environment variables

| Variable | Default | What it does |
|---|---|---|
| `NIXIFIED_DIR` | `$HOME/nixos` | Flake checkout to operate on |
| `NIXIFIED_FLAKE` | this host | Flake attr to build; the system exports `programs.nixified.flakeAttr`, which defaults to the host file name (`nixos` here, `generic` on the template) |
| `NIXIFIED_NO_COMMIT` | `0` | `1` = skip commit+push entirely |
| `NIXIFIED_NO_PUSH` | `0` | `1` = commit but don't push |
| `NIXIFIED_NO_CLEAN` | `0` | `1` = skip the prune/gc/optimise step |
| `NIXIFIED_NO_SIGN` | `0` | `1` = skip the post-switch boot-chain re-sign (Fortnite mode) |
| `NIXIFIED_KEEP_GENERATIONS` | `3` | Generations kept per profile by clean |
| `NIXIFIED_ADD_UNTRACKED` | `0` | `1` = `git add -A` instead of tracked-only (know what you're doing) |
| `NIXIFIED_MSG` | auto date | Override the commit message |
| `NIXIFIED_PINS_AUTO` | `1` | `0` = skip the pin guard after update |
| `NIXIFIED_PINS_RESOLVE` | `0` | `1` = re-resolve floating pins after update (network) |
| `NIXIFIED_DOCTOR` | `1` | `0` = skip pre/post doctor smoke tests |
| `NIXIFIED_DOCTOR_TIMEOUT` | `300` | Hard deadline (seconds) for the pre-update baseline probe; on timeout the post-update comparison falls back to a raw report instead of stalling the update |
| `NIXIFIED_AUTO_ROLLBACK` | `0` | `1` = roll back without prompting when doctor fails |
| `NIXIFIED_COMMIT_AFTER_ROLLBACK` | `0` | `1` = commit even after a rollback |
| `NIXIFIED_COMMIT_DESPITE_FAILURES` | `0` | `1` = commit even when the doctor found regressions and no rollback was done |
| `NIXIFIED_UPDATES_AUTO` | `0` | `1` = auto-apply local package bumps (default: report only) |
| `NIXIFIED_PUSH_ARGS` | *(empty)* | Extra args to `git push` |

Examples:

    NIXIFIED_NO_PUSH=1 nixified update       # try an update, review the diff, push later
    NIXIFIED_FLAKE=generic nixified switch   # work on another host from the same checkout
    NIXIFIED_AUTO_ROLLBACK=1 nixified update # unattended cron-style update: fail safe

---

## Declarative options

`nixified` is configured like everything else in this flake — under
`programs.nixified` (see `modules/nixified.nix`):

```nix
programs.nixified = {
  enable = true;               # installs it and sets defaults
  directory = ~/nixos;         # NIXIFIED_DIR (shell env still wins at runtime)
  flakeAttr = "nixos";         # NIXIFIED_FLAKE; defaults to the host file name
  autoPush = true;             # NIXIFIED_NO_PUSH=1 to skip per-run
  clean = true;                # NIXIFIED_NO_CLEAN=1 to skip per-run
  keepGenerations = 3;         # NIXIFIED_KEEP_GENERATIONS
};
```

The target follows the machine, not the alias used to build it:
`parts/hosts.nix` defaults `flakeAttr` to the host **file** name, so a
system built as `.#Dramatis` still runs `nixified switch` against
`.#nixos`. Set `programs.nixified.flakeAttr` in `hosts/<name>.nix` to
change it — `scripts/setup.sh` writes the host name it created there, so
`nixified` targets the new machine rather than whichever attr built the
installer.

---

## Recipes

**The weekly routine.**
`nixified update`. Read the output. Done. The doctor already verified
pin-protected packages and the report shows which local packages have newer
upstreams.

**I edited configuration.nix.**
`nixified diff` to sanity-check, `nixified switch` to apply. Commit manually
when you're happy — or just run `nixified update` later; it sweeps up all
tracked modifications into its commit.

**An update broke something the doctor doesn't cover.**
The doctor protects the pin registry's gates, not everything. For anything
else: `sudo nixos-rebuild switch --rollback` restores the previous
generation instantly (it's still in the store — clean keeps 3). Then file
the breakage as a pin so *next* time the doctor catches it:

    nixified pin add mesa-pin --source "mesa-26.2" --condition-type date \
      --description "roll back once nixpkgs has Hyprland >= 0.56.3"

See [docs/pins.md](pins.md) for source spec syntax and conditions.

**Updating a second host's config from this machine.**
Edit `hosts/<name>.nix`, then either copy the flake there, or build it here:

    NIXIFIED_FLAKE=generic nixified check
    nix build ~/nixos#nixosConfigurations.generic.config.system.build.toplevel

**I want to see what an update would change before committing.**
`NIXIFIED_NO_COMMIT=1 nixified update` — full pipeline, no commit. Inspect
with `nixified diff`, then commit yourself.

**Disk is full.**
`nixified clean`. Note `nix.gc` also runs weekly (7d retention) from
`configuration.nix`, so this is mostly for after big builds.

---

## The rest of the management ecosystem

`nixified` is the front door; these are the rooms:

- **`pins`** — the pin registry and doctor (`nixified pin …` for everything).
  Full guide: [docs/pins.md](pins.md).
- **`check-updates`** — upstream version checker for `pkgs/*`.
- **`scripts/provision-secrets.sh`** — fail-fast secret audit/generator;
  `--check` mode verifies everything a fresh machine needs is present.
- **`scripts/setup.sh <host>`** — onboarding a fresh machine (hardware
  generation, secrets, first switch). Guide: [docs/ONBOARDING.md](ONBOARDING.md).
- **`modules/preflight.nix`** — opt-in downloaders for multi-GB assets
  (LanguageTool n-grams, agevision models, waydroid images).
- **`nix flake check`** — full evaluation check (`nixified check`).

## Safety model, honestly stated

(When a failure does slip through, `nixified` captures the log and can
hand it to an AI repair agent that works on a shadow copy — see
[docs/REPAIR.md](REPAIR.md).)

- `update` never activates a system that didn't build.
- The doctor only protects what's in the pin registry; unprotected breakage
  is caught by *you*, and the fix is to add a pin so it's caught next time.
- A failed doctor never reaches the repo: after a rollback the commit is
  skipped, and **when regressions are detected but you decline the rollback,
  the commit is held back too** (`NIXIFIED_COMMIT_DESPITE_FAILURES=1`
  overrides) — a known-broken `flake.lock` is never pushed for other
  machines to pull.
- Rollback is one command and instant (`--rollback`), because generations
  are only pruned by `clean`/`nix.gc`, which keep 3 and 7 days respectively.
  The Limine boot menu keeps the last 10 generations (`maxGenerations`),
  always covering everything the profile retains. Between a `clean` and the
  next switch, older menu entries may reference GC'd paths — Limine's
  `hash_mismatch_panic: no` means picking one just drops back to the menu
  rather than hanging; entries refresh on the next rebuild.
- Commits are tracked-files-only by default — deliberate, so scratch files
  and secrets can't leak into an update commit. If you want everything in,
  say so explicitly with `NIXIFIED_ADD_UNTRACKED=1`.

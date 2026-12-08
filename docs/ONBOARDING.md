# Onboarding a fresh NixOS machine

One page, top to bottom. The config is multi-host and **dendritic**:
shared defaults live in `configuration.nix`, per-machine identity in
`hosts/<name>.nix`, per-machine disks in `hosts/<name>-hardware.nix`.
`flake.nix` is one line — `flake-parts` + `import-tree` auto-discover
everything from `parts/`, `modules/`, `hosts/` and `pins/` (the same
mechanism the pin registry already used). Drop a file in, `git add` it,
switch. **Untracked files are invisible to flake evaluation** — that is
the one rule to remember.

## 1. Install NixOS (any profile)

Install with the minimal installer — or with the installer USB this repo
builds, which also carries the checkout (`nix build .#usb`, see
[docs/USB.md](USB.md)). Disk layout does not need to match the
operator machine, but if you want the same btrfs subvolume layout
(`@`, `@nix`, `@swap`, `@snapshots`, `@home`), partition accordingly.
Without `/swap` (nodatacow subvolume hosting `/swap/swapfile`), the template
host file already sets `swapDevices = lib.mkForce [ ];` — remove that line
once the subvolume exists. zram swap covers you either way.

## 2. Clone the repository

```
git clone https://github.com/tester13454/Nixos-Ryoku.git ~/nixos && cd ~/nixos
```

Use `git clone`, **not** GitHub's "Download ZIP" or a release tarball: `.gitattributes`
marks several paths `export-ignore`, so archives intentionally omit `platform/`,
`memory-worker/`, `scripts/aegis`, `scripts/age` and `scripts/agevision`. A clone gets
everything (1287 tracked files).

Check you actually have a working tree before typing `sudo`:

```
ls scripts/setup.sh hosts/_generic.nix   # both must exist
```

If `ls` shows nothing but `.git`, the checkout never happened (e.g. `git init` +
`git fetch` without a checkout) — run `git checkout -f main` in that directory.

## 3. Run the guided setup

```
sudo ./scripts/setup.sh <name>
```

`setup.sh` creates `hosts/<name>.nix` from `hosts/_generic.nix` (it never
overwrites an existing host file) and writes
`programs.nixified.flakeAttr = "<name>"`, so `nixified switch/update`
rebuild `.#<name>` — the host just created, not whichever attr the machine
(or an installer image) was built from. It walks through:

1. **Identity** — hostname, primary user, home directory, CPU vendor.
2. **Features** — a preset (`minimal`, `desktop`, `gaming`, `full`, `keep`),
   then optionally every individual `my.features.*` toggle.
3. **Optional downloads/services** — the preflight flags that match the
   features you enabled, plus the persistent terminal hub.
4. **Hardware** — generates `hosts/<name>-hardware.nix` from this machine's
   actual disks.
5. **Swap** — offers a swapfile when no disk swap is active (recommended on
   ≤16 GiB machines; zram does not count).
6. **Build** — provisions secrets, evaluates, builds without activating, then
   runs `nixos-rebuild switch --flake .#<name>`.

The generated profile lists **every** toggle from `modules/features.nix` and
`modules/preflight.nix`, so it is a complete base instead of a one-flag stub.
Hosts are auto-discovered from `hosts/*.nix`; no `flake.nix` edit is needed.

### Memory-safe first build

Ryoku's Quickshell/Qt compile is the memory peak of a fresh install. The setup
script provisions swap when needed, then builds **one derivation at a time** —
several at once puts several toolchains' compilers in memory together, which is
what gets the build OOM-killed — with as many compiler threads inside it as the
RAM holds (~2 GiB each, up to one per CPU). It builds the toplevel **without
activating**, and only then runs `nixos-rebuild switch`. If the build still runs
out of memory, retry tighter:

```
sudo ./scripts/setup.sh --host <name> --jobs 1 --cores 2
```

`setup.sh` writes those numbers into the host file as `nix.settings`, so
every later rebuild on that machine builds the same way (12 CPUs / 15 GiB →
1 build × 7 threads) instead of NixOS' default of one build per CPU with every
core inside each. `modules/build-limits.nix` is the fallback for a host that
sets nothing (a deliberately small 1 × 2, since evaluation cannot see the
machine's RAM); an explicit `nix.settings` block in the host file always wins.

### Unattended / scripted use

```
sudo ./scripts/setup.sh <name> --yes --preset minimal
sudo ./scripts/setup.sh <name> --yes --preset gaming --jobs 1 --cores 2
```

`--yes` keeps an existing host's toggles and uses `minimal` for a new host.
Other flags: `--customize`, `--swap 16G`, `--no-swap`, `--skip-build`.

### Manual alternative

```
cp hosts/_generic.nix hosts/<name>.nix
git add hosts/<name>.nix
```

Edit `hosts/<name>.nix`:

- `networking.hostName` — the machine's hostname
- `ryoku.host.username` — the primary user; home defaults to `/home/<username>`
- `myHost.cpuVendor` — `"amd"` or `"intel"` (microcode + the kvm module)
- `myHost.gpuVendor` — `"amd"` (mesa only) or `"intel"` (adds the iHD VA-API
  driver and the oneVPL runtime, needed for hardware video decode/encode)
- `my.features.*` — every toggle is already present; flip what you want
- `myPlatform.corsOrigins` — leave `[]` until tailscale gives you a MagicDNS name
- `swapDevices = lib.mkForce [ ];` — delete the line once `/swap/swapfile` exists

## 4. Fill the secrets

`scripts/provision-secrets.sh` (called by setup) creates what is missing.
Setup offers to pause so you can fill them, and can continue building with
placeholders — the affected services fail until the files are filled.
Fill the placeholders it reports:

| File | Used by | Example |
|---|---|---|
| `/etc/secrets/hermes.env` | hermes-agent | `secrets/hermes.env.example` |
| `/etc/secrets/9router.env` | 9Router dashboard password | `secrets/9router.env.example` |
| `/etc/secrets/platform.env` | platform token | `secrets/platform.env.example` |
| `/etc/secrets/platform-training-pepper` | training HMAC | `openssl rand -hex 32` |
| `/etc/secrets/platform-lv-api-key` | Linkvertise (dramatis) | — |
| `/etc/secrets/platform-lv-callback-secret` | Linkvertise (dramatis) | — |
| `~/.config/aria2/rpc-secret` | aria2 RPC | generated automatically |
| `~/.config/lt-proxy.env` | lt-proxy (LanguageTool Groq proxy) | `secrets/lt-proxy.env.example` |

Verify: `./scripts/provision-secrets.sh --check`

## 5. Optional services

- **Support AI**: `my.features.supportAi = true` starts the llama-rpc model
  server and its authenticated Tailscale Funnel gateway. It is independent of
  `my.features.dramatis`, so the storefront can stay off while the support AI
  remains available to an external app such as Vercel.
- **Tailscale/dramatis**: `sudo tailscale up`, then put your MagicDNS URL in
  `myPlatform.corsOrigins` (`hosts/<name>.nix`).
- **FightPlanner**: drop the AppImage into `~/Downloads/aria2/` and re-switch;
  the launcher entry appears automatically.
- **Vader 3 Pro controller**: `hardware.vader3-pro.enable = true;` plus your
  controller's MAC in your host file.
- **Study OS**: needs `~/Study` checkout; enable via `my.features.studyos`.
- **TT-Offline (`tt`)**: enable `my.features.ttOffline` — the source ships in
  `pkgs/tt-offline/app`, all writable state lives under
  `~/.local/share/tt-offline` (auto-created). First use: export your TikTok
  cookies to `~/.local/share/tt-offline/scraper/cookies.json`. Video/music
  tools (yt-dlp/spotdl/deno) and the dev Python env come with the feature;
  the Cobalt backend it can use is the separate `my.features.cobalt`.
- **Breeze TTS 2 (`breezeTts`)**: enable `my.features.breezeTts` — the
  open-weight BreezeBlue text-to-speech model (voice design / voice clone /
  voice direction) served by the local inference runtime. The service
  (`modules/breeze-tts.nix`) runs the official runtime from
  `~/breeze_tts_workspace`; the checkpoint is provisioned by
  `my.preflight.breezeTtsModels` into `/var/lib/breeze-tts` (skip-if-present,
  ~7 GB).
- **Epic Games Launcher**: `my.features.epicGamesLauncher` — Epic's native
  Linux client (Preview since 2026-10-14), packaged from the official `.deb`
  in `pkgs/epic-games-launcher`. It is the expected delivery vehicle for
  Fortnite on Linux. The package follows Epic's current build
  automatically; when Epic publishes, the build reports the new hash to
  paste in (or run
  `nix run .#nixosConfigurations.nixos.pkgs.epic-games-launcher.updateScript`).
- **Fortnite / Easy Anti-Cheat Linux v2**: `my.features.fortniteReady` — the
  playable mode. Fortnite has been on Linux since 2026-12-02 (Proton, Epic's
  Linux launcher, EAC Linux v2). The flag builds a *separate* protected-game
  boot entry around the prebuilt, CachyOS-signed `linux-cachyos-eac` kernel
  plus the CachyOS-signed systemd-boot, and installs the boot-chain helpers
  (`cachyos-eac-install/-boot-once/-verify/-enroll-db`, `cachyos-eac-sign`)
  and the readiness checker. Your daily generation and Limine are untouched.
  Secure Boot key enrolment and the one-time `EasyAntiCheat_EOS_Setup` copy
  are manual steps; re-signing after a rebuild is not — `nixified
  switch|update|boot` end by running `cachyos-eac-sign`. The runbook is
  [docs/FORTNITE-LINUX.md](FORTNITE-LINUX.md).
- **WinBoat**: `my.features.winboat` installs WinBoat and enables the Docker
  daemon, adding the primary user to the `docker` group as upstream requires
  (that account is already in `wheel`). KVM must be enabled in firmware — the
  host's `kvm-amd`/`kvm-intel` module and `kvm` group membership come from the
  generated hardware file and `modules/host-identity.nix`. Windows is not
  provisioned by Nix: install it from WinBoat's first-run wizard (>=4 GB RAM,
  ~32 GB free disk). See <https://github.com/winboat-org/winboat>.

## 6. Preflight: opt-in asset downloads (`modules/preflight.nix`)

Some modules expect multi-GB assets on disk that nothing provisions. Each
preflight flag is default-off — enable per host in `hosts/<name>.nix`, or
nothing downloads:

| Flag | Downloads | Notes |
|---|---|---|
| `my.preflight.languagetoolNgrams` | LanguageTool n-gram archives (en ~8.9G compressed) into `/var/lib/languagetool/ngrams/<lang>/` | Skip-if-present. Pick languages via `my.preflight.ngramLanguages` (en/de/es/fr/nl). Without ngrams LanguageTool silently degrades |
| `my.preflight.agevisionModels` | Public ONNX models into `~/.agevision/models` (YuNet by default; add more via `my.preflight.agevisionSources`) | The FaceAge model is gated on Hugging Face — accept the license, download, place manually; the preflight unit fails fast with instructions until present |
| `my.preflight.waydroidImages` | Android system/vendor images via headless `waydroid init` | Only when `/var/lib/waydroid/images` is empty |
| `my.preflight.breezeTtsModels` | Breeze TTS 2 checkpoint (model shards, audio tokenizer, tokenizer) into `/var/lib/breeze-tts` | Skip-if-present; only runs when `my.features.breezeTts` is on |

Each preflight unit is a oneshot that skips whatever is already present, so
enabling a flag never re-downloads existing data.

## 7. The spell checker stack (`my.features.spellChecker`)

One flag turns on both halves of the stack:

- **LanguageTool** on `127.0.0.1:8081` — the grammar/spelling engine,
  with n-gram data (see the preflight table above). The VS Code, Obsidian
  and browser clients all talk to this one server.
- **Lexicon** (`pkgs/lexicon`) — the local-first grammar and AI writing
  assistant (upstream `github.com/AashishH15/Lexicon`,
  <https://lexicon-writer.pages.dev>). It is a Tauri desktop app whose
  Python sidecar drives a LanguageTool HTTP v2 server for the
  deterministic findings, and an LLM for rewrites, tone shifts and
  summaries. The browser extension (Chrome and Firefox builds ship in the
  same upstream release) drives the same loopback API, so text typed in
  the browser is checked too.

How they fit together:

| Piece | Where | Notes |
|---|---|---|
| `pkgs/lexicon` | the upstream `.deb`, unpacked into the store | `$out/bin/lexicon` + `$out/lib/Lexicon/…`; the tray-icon library is `dlopen`ed, so it rides in `LD_LIBRARY_PATH` rather than the RPATH |
| `modules/lexicon.nix` | the Ollama daemon + the `lexicon` gemma4 alias | `myInference.ollama.enable` runs Ollama *without* the platform's inference fleet |
| `home-lexicon.nix` | the launcher, `ai_prefs.json`, the extension README | the wrapper carries `LANGUAGETOOL_SERVER`/`OLLAMA_SERVER`/`LEXICON_INFERENCE` |
| `lexicon-llm.service` | pulls `gemma4:e4b` and creates the `lexicon` alias | one-time, ~6.6 GB; skips if the alias exists |

The sidecar listens on `127.0.0.1:18000` (8000 is the dev server). The
alias is a gemma4 with `temperature 0.7`, `num_ctx 8192` and a writing
SYSTEM prompt — deliberately not the platform's flat `0.1` extraction
alias.

The browser extension is not installed by Nix (Chrome/Firefox side-load
it themselves); `~/.local/share/lexicon/extension/README.md` has the
steps.

### The GPU is shared: the 30B is evicted when idle

The distributed llama.cpp server (`myLlamaRpc`, `modules/llama-rpc.nix`)
serves Qwen3-30B-A3B on `:38417`, splitting layers with the peer machine.
Its share of the weights stays in this card's VRAM for as long as it
runs — measured here, 14.6GB of the card's 15.9GB — which starves every
other model on the box.

So the model server is stopped after `myLlamaRpc.idleTimeoutMinutes`
without a request (30 by default), and the next request starts it again:

| Unit | Role |
|---|---|
| `llama-rpc.socket` | owns the public port `:38417`; it stays open across evictions |
| `llama-rpc-front` | started on the first connection; waits for the model, then proxies |
| `llama-server` | the model itself, on `127.0.0.1:38418` |
| `llama-rpc-idle.timer` | checks every 60s and stops the server when it is idle |

A LAN client that arrives after an idle period waits for the model to
load (~74s measured) rather than getting a refused connection. Check
what is resident with `cat /sys/class/drm/card1/device/mem_info_vram_used`
and what the models are doing with `ollama ps`.

## The live desktop medium (`hosts/live.nix`)

`hosts/live.nix` is a bootable Ryoku desktop, not an installer: a squashfs
root with a tmpfs overlay, the `live` user auto-logged into the desktop session
(Ryoku's niri session) with home-manager already applied, no password, no disk
writes.

```
nix build .#nixosConfigurations.live.config.system.build.isoImage
# → result/iso/ryoku-live-*.iso
sudo dd if=result/iso/ryoku-live-*.iso of=/dev/sdX bs=4M status=progress conv=fsync
```

It is deliberately a *separate machine* rather than `.#nixos` aimed at an ISO
builder. A live medium has no disk UUIDs, no `/swap/swapfile`, no EFI
variables worth writing, no `/etc/secrets` and no `/var/lib/ryoku`, so
`hosts/live.nix` forces those installed-system defaults off; what remains is
the real desktop (`configuration.nix` + `ryoku.nix` + `home.nix`). Everything
comes from the binary cache — nothing under `modules/` is compiled for the
image itself.

The image is large (a Ryoku closure is several GiB) because it carries the
Quickshell/Qt stack the installed system compiles. If the goal is a *faster
install* rather than a portable desktop, `nixos-anywhere --flake .#<host>
root@machine` pushes the config over SSH from a rescue system and needs no ISO
at all.

## Repairing a machine installed from an older revision

An install made before the portability fixes has no terminal in the system
profile, so the desktop comes up and no launcher entry opens a shell. Nothing
needs reinstalling — three steps.

**1. Get a shell.** The compositor is healthy; only the terminal is missing, and
systemd already runs text consoles behind it:

```sh
# Ctrl+Alt+F3 (F2–F6 also give a getty; F1 is the graphical session)
# log in with your normal user and password, then Ctrl+Alt+F1 to go back
```

If `my.persistentShell.enable` was on, `ssh <host>.local` from another machine
reaches the same account. Exploration is not blocked by the missing terminal.

**2. Update the checkout and rebuild.**

```sh
cd ~/nixos
git fetch --all
git switch fix/portability-intel-preflight-terminal   # or main once merged
git pull
sudo nixos-rebuild switch --flake ~/nixos#nixos
```

The `switch` is the only privileged step. It puts `ghostty` and `tmux` in the
system profile immediately; home-manager's activation in the same run writes the
tmux config. An Intel machine also picks up its microcode, `kvm-intel` and the
IHD/oneVPL stack on that switch (`myHost.gpuVendor = "intel"`).

**3. If the build fails with a hash or store error, check the store first.**
A mismatched store path is not a flake bug, and editing this repository cannot
fix it:

```sh
nix-store --verify-path /nix/store/<path>    # one path, unprivileged
sudo nix-store --verify --check-contents     # full audit (slow, read-only)
sudo nix store repair /nix/store/<path>      # re-substitute or rebuild it
```

Two mechanisms produce that error class, both environmental:

- a fixed-output fetch that came back truncated — GitHub rate-limits and proxy
error pages deliver a well-formed but wrong body, and the hash check catches it;
  `nix store repair` fetches it again;
- an interrupted first build. The Ryoku/Quickshell closure is multi-GB at
  `max-jobs = 1`, so a killed build or a full disk leaves a partially written
  path.

`nix.settings.auto-optimise-store = true` (`configuration.nix`) hardlinks
identical files across store paths, so one corrupted file reports as a hash
mismatch in several unrelated paths at once. That is expected, and
`--verify --check-contents --repair` is the entire fix.

The AI repair agent (`docs/REPAIR.md`) is independent of all this: `nixified`
only *offers* it after a failed switch and returns early when `nix-repair` is
not installed (`pkgs/nixified/default.nix`), so no build path requires it.

## What is intentionally NOT portable

- `~/Study`, `~/Projects/character-platform-ui`, `~/PyProtect`, model
  checkpoints under `~/.layatrain`/`~/.agevision` — private checkouts and
  gated weights; the services that need them are off by default
  (`my.features.dramatis = false`).
- `/mnt/data` — the backup target. `btrbk`/`autoScrub` detect its absence and
  skip cleanly; add the disk later and they pick it up on next switch.

## Repository map (dendritic)

| Drop a file here… | …and it becomes | Rules |
|---|---|---|
| `parts/` | a flake-parts module (host wiring, packages output, the systems matrix) | `parts/parts.nix` lists the architectures the flake declares outputs for |
| `modules/` | a NixOS module, auto-imported for every host | gate behavior behind `my.features.*` (all default off) so hosts opt in |
| `hosts/` | a machine, flake attr = filename | `*-hardware.nix` skipped by discovery; `nixos` + `Dramatis` alias the operator machine |
| `pkgs/<dir>/` | a package, in the overlay AND `.#packages` | needs `default.nix`; non-default entry files and deliberate exclusions go in `pkgs/default.nix`'s tables |
| `pins/` | a pin (config override with a retirement condition) | exists iff tracked; see docs/pins.md |

Adding a new feature: write `modules/<feature>.nix` with an option +
`mkEnableOption` wiring in `modules/features.nix`, flip the flag in
`hosts/<name>.nix`, `git add`, `nixified switch`. The systems matrix means
`.#packages` evaluates on x86_64/aarch64, linux and darwin — a machine only
ever builds its own architecture.

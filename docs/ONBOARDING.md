# Onboarding a fresh NixOS machine

One page, top to bottom. The config is multi-host: shared defaults live in
`configuration.nix`, per-machine identity in `hosts/<name>.nix`, and
per-machine disks in `hosts/<name>-hardware.nix`. `hosts/nixos.nix` is the
operator machine (exposed as both `.#nixos` and `.#Dramatis`); `hosts/generic.nix`
is the template.

## 1. Install NixOS (any profile)

Install with the minimal installer. Disk layout does not need to match the
operator machine, but if you want the same btrfs subvolume layout
(`@`, `@nix`, `@swap`, `@snapshots`, `@home`), partition accordingly.
Without `/swap` (nodatacow subvolume hosting `/swap/swapfile`), the template
host file already sets `swapDevices = lib.mkForce [ ];` — remove that line
once the subvolume exists. zram swap covers you either way.

## 2. Clone and name the host

```
git clone <this-repo> ~/nixos && cd ~/nixos
cp hosts/generic.nix hosts/<name>.nix
```

Edit `hosts/<name>.nix`:

- `networking.hostName` — must equal the flake attr you add next
- `ryoku.host.username` — the primary user; home defaults to `/home/<username>`
- `myHost.cpuVendor` — `"amd"` or `"intel"`
- `myPlatform.corsOrigins` — leave `[]` until tailscale gives you a MagicDNS name
- `swapDevices = lib.mkForce [ ];` — delete the line once `/swap/swapfile` exists

Add the host to `flake.nix`:

```nix
<name> = mkHost ./hosts/<name>.nix;
```

## 3. Run setup (does hardware + secrets + first switch)

```
sudo ./scripts/setup.sh <name>
```

It generates `hosts/<name>-hardware.nix` from this machine's actual disks
(UUIDs are never copied between machines), wires the import, provisions
secret placeholders, and runs `nixos-rebuild switch --flake .#<name>`.

## 4. Fill the secrets

`scripts/provision-secrets.sh` (called by setup) creates what is missing;
fill the placeholders it reports:

| File | Used by | Example |
|---|---|---|
| `/etc/secrets/hermes.env` | hermes-agent | `secrets/hermes.env.example` |
| `/etc/secrets/platform.env` | platform token | `secrets/platform.env.example` |
| `/etc/secrets/platform-training-pepper` | training HMAC | `openssl rand -hex 32` |
| `/etc/secrets/platform-lv-api-key` | Linkvertise (dramatis) | — |
| `/etc/secrets/platform-lv-callback-secret` | Linkvertise (dramatis) | — |
| `~/.config/aria2/rpc-secret` | aria2 RPC | generated automatically |
| `~/.config/lt-proxy.env` | lt-proxy (languagetool) | `secrets/lt-proxy.env.example` |

Verify: `./scripts/provision-secrets.sh --check`

## 5. Optional services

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

## 6. Preflight: opt-in asset downloads (`modules/preflight.nix`)

Some modules expect multi-GB assets on disk that nothing provisions. Each
preflight flag is default-off — enable per host in `hosts/<name>.nix`, or
nothing downloads:

| Flag | Downloads | Notes |
|---|---|---|
| `my.preflight.languagetoolNgrams` | LanguageTool ngram archives (en ~8.9G compressed) into `/var/lib/languagetool/ngrams/<lang>/` | Skip-if-present. Pick languages via `my.preflight.ngramLanguages` (en/de/es/fr/nl). Without ngrams LanguageTool silently degrades |
| `my.preflight.agevisionModels` | Public ONNX models into `~/.agevision/models` (YuNet by default; add more via `my.preflight.agevisionSources`) | The FaceAge model is gated on Hugging Face — accept the license, download, place manually; the preflight unit fails fast with instructions until present |
| `my.preflight.waydroidImages` | Android system/vendor images via headless `waydroid init` | Only when `/var/lib/waydroid/images` is empty |

Each preflight unit is a oneshot that skips whatever is already present, so
enabling a flag never re-downloads existing data.

## What is intentionally NOT portable

- `~/Study`, `~/Projects/character-platform-ui`, `~/PyProtect`, model
  checkpoints under `~/.layatrain`/`~/.agevision` — private checkouts and
  gated weights; the services that need them are off by default
  (`my.features.dramatis = false`).
- `/mnt/data` — the backup target. `btrbk`/`autoScrub` detect its absence and
  skip cleanly; add the disk later and they pick it up on next switch.

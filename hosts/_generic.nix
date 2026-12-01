# Template for a new machine — the leading underscore keeps it OUT of
# host discovery (import-tree skips /_ paths), so the placeholder
# assertions can never be evaluated by flake check or built by accident.
#
# You normally do not copy this by hand: `sudo ./scripts/setup.sh <name>`
# creates hosts/<name>.nix from it, asks for identity + features + build
# limits, generates the hardware file, provisions secrets, then builds.
# Copying it manually still works — set ryoku.host.username and
# myHost.cpuVendor, `git add`, and switch.
#
# Every option from modules/features.nix and modules/preflight.nix is
# listed below, so the generated host is a complete base instead of a
# one-flag stub. All toggles default to false except nixified.
{ config, lib, ... }:
{
  imports = [ ./_generic-hardware.nix ];

  # Fail-fast: the template cannot be built unchanged. setup.sh also checks,
  # but an assertion here means even a direct `nixos-rebuild --flake .#generic`
  # (or forgetting to copy the template at all) stops with instructions
  # instead of producing a machine named after a placeholder.
  assertions = [
    {
      assertion = config.ryoku.host.username != "CHANGE_ME";
      message = "hosts/_generic.nix: ryoku.host.username is still the CHANGE_ME placeholder — copy this file to hosts/<name>.nix and set a real user (or run scripts/setup.sh <name>).";
    }
  ];

  networking.hostName = "nixos";
  networking.domain = null;

  # Primary user on this machine. Home directory defaults to /home/<username>
  # (see modules/host-identity.nix); override ryoku.host.homeDirectory too
  # if your homes live elsewhere.
  ryoku.host.username = "CHANGE_ME";
  # ryoku.host.homeDirectory = "/home/CHANGE_ME";

  # Private operator checkout (mystuff builds from local source) vs public
  # install (signed release tarballs from configuration.nix myPlatform.release).
  # Fresh / redistributed machines must keep this false.
  myPlatform.usePrivateSource = false;

  # Public origin(s) of the web client, for CORS. Empty = loopback only.
  # Your tailnet MagicDNS goes here once `tailscale status` gives it to you,
  # e.g. [ "https://myhost.tail123.ts.net" ]. See docs/ONBOARDING.md.
  myPlatform.corsOrigins = [ ];

  # CPU vendor selects the right microcode + KVM module. Pick "amd" or "intel".
  myHost.cpuVendor = "amd";

  # Flake attr `nixified` rebuilds by default. setup.sh writes the host name
  # it created here; without the line, parts/hosts.nix falls back to this
  # file's name. Uncomment and point elsewhere to rebuild a different attr.
  # programs.nixified.flakeAttr = "<host>";
  # GPU vendor selects the vendor userspace stack. "amd" is mesa-only (the
  # common case); "intel" adds the iHD VA-API driver + oneVPL runtime, without
  # which hardware video decode/encode falls back to the CPU.
  myHost.gpuVendor = "amd";

  # ---------------------------------------------------------------------
  # Feature toggles (modules/features.nix)
  # ---------------------------------------------------------------------
  # All default off; setup.sh turns on the ones you choose. Comment blocks
  # are only for readability — every flag is an independent toggle.

  # Desktop / daily driver
  my.features.nixified = true;
  my.features.spellChecker = false;
  my.features.wallpaperEngine = false;
  my.features.flatpak = false;
  my.features.appImage = false;
  my.features.alarmClock = false;
  my.features.cloudflareWarp = false;

  # Gaming
  my.features.gaming = false;
  my.features.steam = false;
  my.features.obs = false;
  my.features.moonlightSunshine = false;
  my.features.vader3Pro = false;
  my.features.bedrock = false;
  my.features.epicGamesLauncher = false;
  my.features.fortniteReady = false;
  my.features.fightplanner = false;

  # Android / virtual machines
  my.features.waydroid = false;
  my.features.genymotion = false;
  my.features.blissos = false;
  my.features.winboat = false;

  # Media / downloads
  my.features.cobalt = false;
  my.features.tiktok = false;
  my.features.ttOffline = false;

  # Network / privacy
  my.features.spectrumBypass = false;

  # AI gateways and local tooling
  my.features.aiRouter = false;
  my.features.freellmapi = false;
  my.features.aiVram = false;
  my.features.needleShell = false;
  # supportAi needs a peer address in myLlamaRpc (see hosts/nixos.nix).
  my.features.supportAi = false;
  my.features.inference = false;
  my.features.aiRepair = false;
  my.features.deltaLocal = false;
  # deltaLocalSolver expects a local GGUF under ~/AI/models (docs/DELTA-LOCAL.md).
  my.features.deltaLocalSolver = false;
  my.features.omphoria = false;
  my.features.strata = false;
  my.features.rea = false;
  my.features.breezeTts = false;

  # Platform / accounts
  my.features.dramatis = false;
  my.features.aegis = false;
  my.features.guardian = false;
  my.features.studyos = false;

  # Persistent terminal hub: server-side tmux + sshd so terminal work
  # survives closed windows and device switches (docs/PERSISTENT-SHELL.md).
  my.persistentShell.enable = false;

  # ---------------------------------------------------------------------
  # Opt-in asset downloads (modules/preflight.nix)
  # ---------------------------------------------------------------------
  # All default-off because they are multi-GB. setup.sh only asks about the
  # ones that match the features you enabled.
  my.preflight.languagetoolNgrams = false;
  my.preflight.agevisionModels = false;
  my.preflight.waydroidImages = false;
  my.preflight.breezeTtsModels = false;
  my.preflight.salukiModel = false;
  # my.preflight.ngramLanguages = [ "en" ];
  # my.preflight.agevisionSources = [ ... ];

  # ---------------------------------------------------------------------
  # Build resources
  # ---------------------------------------------------------------------
  # scripts/install-to-disk.sh and scripts/setup.sh write this machine's own
  # numbers here: one derivation at a time, and as many compiler threads inside
  # it as the RAM holds (~2 GiB each, up to one per CPU). Never several
  # derivations at once — that runs several toolchains' compilers side by side
  # and is what gets a Ryoku build OOM-killed, which is how an install ends up
  # dumping you back at a root prompt. A host that sets nothing gets
  # modules/build-limits.nix' small 1 × 2 fallback. Pin it by hand like this:
  #   nix.settings = { max-jobs = 1; cores = 7; };

  # No btrfs @swap subvolume on a fresh disk until you create one
  # (see hosts/_generic-hardware.nix header). setup.sh offers to create
  # /swap/swapfile and removes this line when it does; until then zram
  # covers swap.
  swapDevices = lib.mkForce [ ];
}

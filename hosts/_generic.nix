# Template for a new machine — the leading underscore keeps it OUT of
# host discovery (import-tree skips /_ paths), so the placeholder
# assertions can never be evaluated by flake check or built by accident.
# Copy to hosts/<name>.nix (dropping the underscore), edit the values,
# git add — the host is then auto-discovered; no flake edit needed.
#
# Setup helper: ./scripts/setup.sh <name> walks through the rest
# (hardware file, provision-secrets.sh, tailscale up).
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
      message = "hosts/generic.nix: ryoku.host.username is still the CHANGE_ME placeholder — copy this file to hosts/<name>.nix and set a real user (or run scripts/setup.sh <name>).";
    }
  ];

  networking.hostName = "nixos";
  networking.domain = null;

  # Primary user on this machine. Home directory defaults to /home/<username>
  # (see modules/host-identity.nix); override ryoku.host.homeDirectory too
  # if your homes live elsewhere.
  ryoku.host.username = "CHANGE_ME";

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

  # Feature selection is per-host; every flag defaults to OFF
  # (modules/features.nix). This template enables only the management
  # helper — opt into the desktop stack (gaming/waydroid/genymotion/...)
  # by flipping the flags you want here.
  my.features.nixified = true;

  # Opt-in asset downloads (modules/preflight.nix) — all default-off because
  # they are multi-GB. Uncomment what you want:
  # my.preflight.languagetoolNgrams = true;   # en is ~8.9G compressed
  # my.preflight.agevisionModels = true;      # public ONNXs; gated FaceAge stays manual
  # my.preflight.waydroidImages = true;       # headless `waydroid init`

  # No btrfs @swap subvolume on a fresh disk until you create one
  # (see hosts/generic-hardware.nix header). Until then, zram covers swap.
  # Delete this line once /swap/swapfile exists.
  swapDevices = lib.mkForce [ ];
}

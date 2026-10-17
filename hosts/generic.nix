# Template for a new machine. Copy to hosts/<name>.nix, edit the three
# values below, regenerate the hardware file, and add the host to
# nixosConfigurations in flake.nix:
#   <name> = mkHost ./hosts/<name>.nix;
#
# Setup helper: ./scripts/setup.sh <name> walks through the rest
# (hardware file, provision-secrets.sh, tailscale up).
{ lib, ... }:
{
  imports = [ ./hardware-generic.nix ];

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

  # Opt-in asset downloads (modules/preflight.nix) — all default-off because
  # they are multi-GB. Uncomment what you want:
  # my.preflight.languagetoolNgrams = true;   # en is ~8.9G compressed
  # my.preflight.agevisionModels = true;      # public ONNXs; gated FaceAge stays manual
  # my.preflight.waydroidImages = true;       # headless `waydroid init`

  # No btrfs @swap subvolume on a fresh disk until you create one
  # (see hosts/hardware-generic.nix header). Until then, zram covers swap.
  # Delete this line once /swap/swapfile exists.
  swapDevices = lib.mkForce [ ];

  # Must match this host's key in flake.nix nixosConfigurations.
  programs.nixified.flakeAttr = "generic";
}

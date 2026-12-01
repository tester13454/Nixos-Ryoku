# parts/hosts.nix — every NixOS machine this flake can build.
#
# Hosts are discovered from hosts/*.nix (the *-hardware.nix convention
# files are excluded): adding a machine is copying hosts/_generic.nix to
# hosts/<name>.nix, editing it, and `git add` — no other file changes.
#
# Aliases: two flake attrs may point at the same host file. The operator
# machine is reachable as both `.#nixos` (its host file name, and the pins
# toolkit's default) and `.#Dramatis` (its hostname); both must exist.
#
# flakeAttr: `programs.nixified.flakeAttr` (-> NIXIFIED_FLAKE, i.e. what
# `nixified switch/update` rebuilds by default) is derived from the HOST
# FILE name, never from the alias used to build the system. An alias must
# not change the machine's identity: before this, building `.#Dramatis` made
# every shell on that machine default to `--flake .#Dramatis`. The value is
# a mkDefault, so a host file can set `programs.nixified.flakeAttr`
# explicitly — scripts/setup.sh writes the host name it just created there.
{ self, inputs, lib, ... }:

let
  hostsDir = ../hosts;

  # Discover host files: every .nix directly under hosts/ except the
  # *-hardware.nix convention files. (leaves-mode: the call itself
  # returns the file list.)
  hostFiles = builtins.filter
    (p:
      lib.hasSuffix ".nix" (toString p)
      && !lib.hasInfix "-hardware" (toString p))
    (inputs.import-tree.leaves ../hosts);

  hostName = p: lib.removeSuffix ".nix" (baseNameOf (toString p));

  fileFor = builtins.listToAttrs (map (p: {
    name = hostName p;
    value = p;
  }) hostFiles);

  # Same host file under extra attr names.
  aliases = {
    nixos = "nixos"; # pins toolkit default (NIXIFIED_FLAKE=nixos) -> operator machine
    Dramatis = "nixos"; # its hostname; an alias, not a second machine
  };

  # The canonical attr of a host: its file name, even when the system is
  # built through an alias (`.#Dramatis` -> "nixos").
  canonicalAttr = name: aliases.${name} or name;

  # Injected so it cannot drift from the host file it names. mkDefault keeps
  # an explicit `programs.nixified.flakeAttr` in the host file authoritative.
  flakeAttrShim = name: {
    programs.nixified.flakeAttr = lib.mkDefault (canonicalAttr name);
  };

  mkHost = name: file: inputs.nixpkgs.lib.nixosSystem {
    # Architecture is driven by the host's hardware file, which sets
    # nixpkgs.hostPlatform (nixos-generate-config writes the right value).
    # Passing null lets a fresh aarch64/other-arch machine evaluate without
    # editing this file — see docs/ONBOARDING.md.
    # Architecture is driven by the host's hardware file, which sets
    # nixpkgs.hostPlatform (nixos-generate-config writes the right value).
    # Passing null lets a fresh aarch64/other-arch machine evaluate without
    # editing this file — see docs/ONBOARDING.md.
    system = null;

    # Pass inputs down to other modules — unchanged from the pre-parts
    # flake; 27 modules read `inputs` from here.
    specialArgs = { inherit inputs; };

    modules = [
      inputs.ryoku.nixosModules.default
      ../ryoku.nix
      ../configuration.nix
      (flakeAttrShim name)
      file
      inputs.hermes-agent.nixosModules.default
      inputs.nur.modules.nixos.default
      self.nixosModules.custom-pkgs
      inputs.home-manager.nixosModules.home-manager
      {
        home-manager.useGlobalPkgs = true;
        home-manager.useUserPackages = true;
        home-manager.backupFileExtension = "hm-backup";
        home-manager.extraSpecialArgs = { inherit inputs; };
        # Home Manager's release check compares its own release with nixpkgs'.
        # On 2026-11-29 nixpkgs-unstable branched to 27.05, while HM master is
        # still on the 26.11 cycle (release.json) — the warning is that version
        # string lag, not an API mismatch: HM master follows nixpkgs-unstable.
        # Re-enable once home-manager's release.json reports 27.05.
        home-manager.sharedModules = [
          { home.enableNixpkgsReleaseCheck = false; }
        ];
      }
    ];
  };
in
{
  flake.nixosConfigurations =
    builtins.mapAttrs (name: file: mkHost name file) fileFor
    // builtins.mapAttrs (alias: target: mkHost alias fileFor.${target}) aliases;
}

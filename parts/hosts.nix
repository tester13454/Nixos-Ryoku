# parts/hosts.nix — every NixOS machine this flake can build.
#
# Hosts are discovered from hosts/*.nix (the *-hardware.nix convention
# files are excluded): adding a machine is copying hosts/_generic.nix to
# hosts/<name>.nix, editing it, and `git add` — no other file changes.
#
# Aliases: two flake attrs may point at the same host file. The operator
# machine is reachable as both `.#nixos` (the pins toolkit's default,
# NIXIFIED_FLAKE) and `.#Dramatis` (its hostname); both must exist.
#
# flakeAttr: `programs.nixified.flakeAttr` is derived from the attr name
# by a per-host shim below — it can no longer drift from the attr it
# names (previously hand-maintained inside each host file).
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
    Dramatis = "nixos"; # its hostname (programs.nixified.flakeAttr)
  };

  # The machine's flake attr, injected so it always matches the key.
  flakeAttrShim = name: {
    programs.nixified.flakeAttr = name;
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
      }
    ];
  };
in
{
  flake.nixosConfigurations =
    builtins.mapAttrs (name: file: mkHost name file) fileFor
    // builtins.mapAttrs (alias: target: mkHost alias fileFor.${target}) aliases;
}

# parts/overlay.nix — the custom nixpkgs overlay, built from the single
# package registry (pkgs/default.nix) plus the freebuff input passthrough
# and the nixpkgs fix layers (pkgs/fixes.nix). Applied inside every host
# via parts/hosts.nix (per-host nixpkgs, as before — hosts keep their own
# pkgs instantiation; the registry only names the paths).
{ inputs, ... }:

let
  registry = import ../pkgs { inherit (inputs) import-tree; };

  # The registry entries: same table the flake's .#packages consumes.
  registryOverlay = final: _prev:
    builtins.mapAttrs
      (_name: path: final.callPackage path { })
      registry.entries;

  # Not a callPackage: a passthrough of the llm-agents input's prebuilt.
  passthroughOverlay = final: _prev: {
    freebuff = inputs.llm-agents.packages.${final.stdenv.hostPlatform.system}.freebuff;
  };
in
{
  flake.nixosModules.custom-pkgs = {
    nixpkgs.overlays = [
      registryOverlay
      passthroughOverlay
      (import ../pkgs/fixes.nix)
    ];
  };
}

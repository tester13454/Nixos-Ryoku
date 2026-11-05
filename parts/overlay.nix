# parts/overlay.nix — the custom nixpkgs overlay, built from the single
# package registry (pkgs/default.nix) plus the freebuff input passthrough
# and the nixpkgs fix layers (pkgs/fixes.nix). Applied inside every host
# via parts/hosts.nix (per-host nixpkgs, as before — hosts keep their own
# pkgs instantiation; the registry only names the paths).
{ inputs, lib, ... }:

let
  registry = import ../pkgs { inherit (inputs) import-tree; };

  # The registry entries: same table the flake's .#packages consumes.
  registryOverlay = final: _prev:
    builtins.mapAttrs
      (_name: path: final.callPackage path { })
      registry.entries;

  # Not a callPackage: a passthrough of the llm-agents input's prebuilt.
  # Guarded so hosts whose arch llm-agents does not ship (e.g. x86_64-darwin)
  # do not break the overlay — the attr simply is absent there. The system is
  # read from _prev (base pkgs) to avoid an infinite recursion through final.
  passthroughOverlay = final: _prev:
    let
      sys = _prev.stdenv.hostPlatform.system;
      sysPkgs = (inputs.llm-agents.packages or { }).${sys} or { };
    in
    lib.optionalAttrs (sysPkgs ? freebuff) { freebuff = sysPkgs.freebuff; }
    // lib.optionalAttrs (sysPkgs ? cursor-agent) { cursor-agent = sysPkgs.cursor-agent; };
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

# parts/packages.nix — the flake's packages output, generated from the
# same registry the overlay uses (pkgs/default.nix). One table, two
# consumers: `nix build .#<name>` and `pkgs.<name>` inside every host can
# no longer drift apart.
#
# Multi-arch + flake-check: the systems matrix (parts/parts.nix) lists
# linux and darwin, x86_64 and aarch64; perSystem below runs for each.
# Unfree entries move to legacyPackages — the canonical workaround: flake
# check evaluates every `packages` attr eagerly (and has no allowUnfree
# context, so unfree derivations throw), while legacyPackages is
# enumerated lazily and `nix build .#<name>` falls back to it — so
# `nix flake check` goes green and `nix build .#genymotion` still works.
# Hosts are unaffected: the overlay applies the same entries inside each
# host's own (allowUnfree=true) nixpkgs.
{ inputs, lib, ... }:

let
  registry = import ../pkgs { inherit (inputs) import-tree; };
in
{
  perSystem = { pkgs, system, ... }:
    let
      built-pkgs = builtins.mapAttrs
        (_name: path: pkgs.callPackage path { })
        registry.entries
        # Passthrough package, same as the overlay's. Key is absent (not
        # mkIf-valueless) on non-linux systems: a defined-but-valueless
        # option breaks `nix flake show`'s enumeration.
        // lib.optionalAttrs (pkgs.stdenv.hostPlatform.isLinux
            && (inputs.llm-agents.packages or { }) ? ${system}
            && (inputs.llm-agents.packages.${system} or { }) ? freebuff) {
          freebuff = inputs.llm-agents.packages.${system}.freebuff;
        };
      free = lib.filterAttrs (_: p: !(p.meta.unfree or false)) built-pkgs;
      unfree = lib.filterAttrs (_: p: p.meta.unfree or false) built-pkgs;
    in
    {
      packages = free;
      legacyPackages = unfree;
    };
}

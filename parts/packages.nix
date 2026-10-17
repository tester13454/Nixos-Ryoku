# parts/packages.nix — the flake's packages output, generated from the
# same registry the overlay uses (pkgs/default.nix). One table, two
# consumers: `nix build .#<name>` and `pkgs.<name>` inside every host can
# no longer drift apart.
#
# Multi-arch: the systems matrix (parts/parts.nix) lists linux and darwin,
# x86_64 and aarch64; perSystem below runs for each. Packages that only
# make sense on some of those are guarded with mkIf so every listed
# system still EVALUATES (building still happens only where you ask).
{ inputs, lib, ... }:

let
  registry = import ../pkgs { inherit (inputs) import-tree; };
in
{
  perSystem = { pkgs, system, ... }: {
    packages =
      builtins.mapAttrs
        (_name: path: pkgs.callPackage path { })
        registry.entries
      # Passthrough package, same as the overlay's. Key is absent (not
      # mkIf-disabled) on non-linux systems: a defined-but-valueless
      # option breaks `nix flake show`'s enumeration.
      // lib.optionalAttrs pkgs.stdenv.hostPlatform.isLinux {
        freebuff = inputs.llm-agents.packages.${system}.freebuff;
      };
  };
}

# pins/mesa-glibc.nix — managed by the pins toolkit.
#
# One pin per file under pins/; the loader (pins.nix) auto-imports every
# tracked *.nix here via builtins.readDir, so removing a pin is deleting
# its file and adding one is creating a new file (see `pins add`).
# Each file is self-contained: metadata under myPins.<name> (consumed by
# the pins toolkit), the resolved source from pins-lock.nix, and the
# overrides it forces wrapped in mkIf <pin>.enable.
#
# The condition below uses the preset sugar (see pins.nix): target =
# "hyprland" expands to binaryPkg/binaryPattern, dep = "mesa" expands to
# depPkg/depLibGlob and (via the loader's gatePkg default) the gate the
# resolver uses to vet re-resolutions.
{ config, lib, pkgs, ... }:

let
  lock = (import ../pins-lock.nix).sources.mesa-glibc
    or (throw "pin mesa-glibc: no lock entry — run: pins resolve");

  source = import (builtins.fetchTarball {
    inherit (lock) url sha256;
  }) { inherit (pkgs.stdenv.hostPlatform) system; config.allowUnfree = true; };
in
{
  config = lib.mkMerge [
    {
      myPins.mesa-glibc = {
        enable = true;
        description = ''
          Mesa (GL driver set) pinned while Ryoku's pinned Hyprland 0.56.2
          binary still RUNPATH-binds glibc 2.42: newer mesa references
          GLIBC_2.43 symbols, gbm_create_device then fails and Hyprland
          SIGABRTs after SDDM login. Applies to 64-bit and 32-bit (Steam)
          drivers. Fixed at 26.2.3 — the newest build whose loader symbols
          the session stack can still satisfy (26.2.4+ are glibc-2.43 era).
        '';
        source = "mesa-26.2.3";
        condition = {
          type = "glibc-compat";
          target = "hyprland";
          dep = "mesa";
        };
      };
    }

    (lib.mkIf config.myPins.mesa-glibc.enable {
      hardware.graphics.package = source.mesa;
      hardware.graphics.package32 = source.pkgsi686Linux.mesa;
    })
  ];
}

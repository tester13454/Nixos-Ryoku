# modules/strata.nix — Strata local LLM inference (AMD HIP backend).
#
# Installs the released Strata artifacts (pkgs/strata):
#   * `strata-app`  — the desktop UI (AppImage wrapped in an FHS env),
#                     with a .desktop entry, launched from the app menu.
#   * `strata`      — the Terminal CLI (`strata launch`, `strata update`,
#                     ...), per docs/INSTALL.md.
#
# The engine package is NOT installed here: per docs/AMD_HIP.md the app and
# the Terminal download the engine whose GPU code covers the local card on
# first start (this host's RX 9060 XT is gfx1200, covered by the `rx9070`
# HIP package) into ~/.local/share/strata/components. What the host must
# provide is the kernel amdgpu driver and access to the render node — that
# is what this module sets up.
#
# Gated behind my.features.strata (see modules/features.nix).
{
  config,
  lib,
  pkgs,
  ...
}:

let
  cfg = config.my.features;
  user = config.ryoku.host.username;
in
{
  config = lib.mkIf (cfg.strata or false) {
    # The released app + Terminal.
    environment.systemPackages = [ pkgs.strata ];

    # Kernel amdgpu driver for the Radeon card (docs/AMD_HIP.md: "Linux:
    # the kernel's amdgpu driver, no ROCm install" — the packaged engine
    # carries its own HIP runtime).
    boot.kernelModules = [ "amdgpu" ];
    hardware.graphics.enable = lib.mkDefault true;

    # The operator needs the render node and the KFD node for HIP.
    users.users.${user}.extraGroups = [ "video" "render" ];
  };
}

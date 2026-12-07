# Genymotion Android emulator on the VirtualBox host backend.
{
  config,
  lib,
  pkgs,
  ...
}: {
  config = lib.mkIf config.my.features.genymotion {
    virtualisation.virtualbox.host = {
      enable = true;
    };

    # No overlay is needed here any more: nixpkgs c555305's
    # nixos/modules/virtualisation/virtualbox-host.nix calls
    # `boot.kernelPackages.virtualbox.override { virtualboxHardened = …; }`
    # itself, which is the upstream 0ef46068 fix. The temporary shim that
    # rebuilt `virtualbox.override` around an `args.virtualbox` parameter was
    # removed because that parameter no longer exists and evaluating it now
    # fails with `error: attribute 'virtualbox' missing`.
    systemd.services."network-addresses-vboxnet0" = {
      bindsTo = lib.mkForce [ "vboxnet0.service" ];
      after = lib.mkForce [ "network-pre.target" "vboxnet0.service" ];
    };

    environment.systemPackages = [
      pkgs.genymotion
    ];
  };
}

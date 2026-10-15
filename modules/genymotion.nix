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

    systemd.services."network-addresses-vboxnet0" = {
      bindsTo = lib.mkForce [ "vboxnet0.service" ];
      after = lib.mkForce [ "network-pre.target" "vboxnet0.service" ];
    };

    environment.systemPackages = [
      pkgs.genymotion
    ];
  };
}

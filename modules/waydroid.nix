# Waydroid Android container and host-side helper tooling.
{
  config,
  lib,
  pkgs,
  ...
}: {
  config = lib.mkIf config.my.features.waydroid {
    virtualisation.waydroid = {
      enable = true;
      package = pkgs.waydroid-nftables;
    };

    environment.systemPackages = [
      pkgs.waydroid-helper
    ];

    systemd.packages = [
      pkgs.waydroid-helper
    ];
  };
}

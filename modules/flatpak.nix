# Declarative Flatpak support and one-shot app installer.
{
  config,
  lib,
  pkgs,
  ...
}: {
  config = lib.mkIf config.my.features.flatpak {
    services.flatpak.enable = true;

    xdg.portal = {
      enable = true;
      extraPortals = [
        pkgs.xdg-desktop-portal-gtk
      ];
    };

    systemd.services.flatpak-manage = {
      description = "Add Flathub remote and install Flatpak apps";
      wantedBy = [ "multi-user.target" ];
      after = [ "network-online.target" ];
      wants = [ "network-online.target" ];
      path = [ pkgs.flatpak ];
      script = ''
        flatpak remote-add --if-not-exists flathub https://dl.flathub.org/repo/flathub.flatpakrepo || true
        flatpak install -y --noninteractive flathub us.zoom.Zoom || true
        flatpak install -y --noninteractive flathub org.vinegarhq.Sober || true
        flatpak install -y --noninteractive flathub io.github.hmlendea.geforcenow-electron || true
      '';
      serviceConfig = {
        Type = "oneshot";
        RemainAfterExit = true;
        TimeoutStartSec = "10min";
      };
    };
  };
}

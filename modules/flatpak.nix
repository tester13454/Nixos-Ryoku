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
        set -uo pipefail
        FAIL=0
        install_app() { # <app-id> — a network failure must be visible and retried
          local id="$1"
          if flatpak info "$id" >/dev/null 2>&1; then
            echo "flatpak-manage: $id already installed, skipping"
            return 0
          fi
          if ! flatpak install -y --noninteractive flathub "$id"; then
            echo "flatpak-manage: FAILED to install $id — will retry on next boot/switch" >&2
            FAIL=1
            return 0
          fi
        }
        flatpak remote-add --if-not-exists flathub https://dl.flathub.org/repo/flathub.flatpakrepo || FAIL=1
        install_app us.zoom.Zoom
        install_app org.vinegarhq.Sober
        install_app io.github.hmlendea.geforcenow-electron
        if [ "$FAIL" -eq 1 ]; then
          echo "flatpak-manage: one or more installs failed (network?) — the unit stays failed and retries on next boot" >&2
          exit 1
        fi
      '';
      serviceConfig = {
        Type = "oneshot";
        RemainAfterExit = true;
        TimeoutStartSec = "10min";
        # A failed install (network down at boot, flathub hiccup) must
        # retry by itself, not wait for the next reboot/switch. oneshot +
        # Restart=on-failure re-runs the whole script — which is
        # skip-if-installed, so completed apps are not re-downloaded.
        Restart = "on-failure";
        RestartSec = "120s";
        # ~40 minutes of retrying covers a router reboot or captive
        # portal login; after that it waits for the next boot/switch.
        StartLimitBurst = 20;
        StartLimitIntervalSec = "45min";
      };
    };
  };
}

# WinBoat — Windows apps in a KVM VM inside Docker, surfaced on the Linux
# desktop as native windows through FreeRDP RemoteApps. Windows itself is
# installed from WinBoat's first-run wizard (needs KVM in firmware, >=4 GB
# RAM and ~32 GB free disk). Upstream's Nix instructions:
# https://github.com/winboat-org/winboat#downloading
{
  config,
  lib,
  pkgs,
  ...
}: {
  config = lib.mkIf config.my.features.winboat {
    virtualisation.docker.enable = true;

    # WinBoat talks to the Docker daemon as the launching user. The primary
    # account is already in wheel, so this does not cross a new boundary.
    users.users.${config.ryoku.host.username}.extraGroups = [ "docker" ];

    environment.systemPackages = [ pkgs.winboat ];
  };
}

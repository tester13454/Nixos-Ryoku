# GameMode + GameScope/Proton tooling.
{ config, lib, pkgs, ... }:

{
  config = lib.mkIf config.my.features.gaming {
    programs.gamemode = {
      enable = true;
      enableRenice = true;
      settings = {
        general = {
          desiredgov = "performance";
          inhibit_screensaver = 1;
        };
        gpu = {
          apply_gpu_optimisations = "accept-responsibility";
          gpu_device = 0;
        };
      };
    };

    programs.gamescope = {
      enable = true;
      capSysNice = true;
    };

    programs.steam = {
      extraCompatPackages = with pkgs; [ proton-ge-bin ];
      gamescopeSession.enable = true;
    };

    environment.systemPackages = with pkgs; [
      mangohud
      goverlay
      protontricks
      winetricks
      steam-run
      lutris
      bottles
    ];
  };
}

# ~/nixos/modules/gaming.nix — GameMode + MangoHud/GameScope/Proton tooling.
# Imported from configuration.nix. After rebuild:
#   gamemoded -t          # verify optimisations apply (governor, renice, GPU)
#   gamemoded -s          # check status while a game runs
# Steam per-game Launch Options:  gamemoderun mangohud %command%
{ config, lib, pkgs, ... }:

{
  # GameMode — daemon that applies CPU governor / renice / GPU optimisations
  # on demand. Needs the NixOS module (root caps), a user package install
  # alone does nothing.
  programs.gamemode = {
    enable = true;
    enableRenice = true; # CAP_SYS_NICE so game processes can be reniced (-10)
    settings = {
      general = {
        # 0 = leave current governor alone; 1 = force performance.
        # Default upstream already requests performance; keep explicit.
        desiredgov = "performance";
        inhibit_screensaver = 1;
      };
      gpu = {
        apply_gpu_optimisations = "accept-responsibility";
        gpu_device = 0;
      };
    };
  };

  # GameScope — SteamOS session compositor / upscaler (fsr, -f fullscreen,
  # -W/-H resolution, -r refresh). Provides `gamescope` CLI + Steam session.
  programs.gamescope = {
    enable = true;
    capSysNice = true;
  };

  # Steam extras — Proton-GE + dedicated GameScope session.
  # Select Proton-GE per game: Properties -> Compatibility -> GE-Proton.
  programs.steam = {
    extraCompatPackages = with pkgs; [ proton-ge-bin ];
    gamescopeSession.enable = true;
  };

  # Tools available system-wide (host-level, work for Steam + Heroic + Lutris).
  environment.systemPackages = with pkgs; [
    mangohud # FPS overlay: `mangohud %command%` or MANGOHUD=1
    goverlay # GUI configurator for MangoHud
    protontricks # WINETRICKS for Proton prefixes (GUI + CLI)
    winetricks # base winetricks data/scripts protontricks relies on
    steam-run # `steam-run ./game-binary` for unpackaged Linux binaries
    lutris # non-Steam wine/game manager (uses system gamemode/mangohud)
    bottles # GUI Wine prefix manager for Windows apps (non-Steam executables)
  ];
}

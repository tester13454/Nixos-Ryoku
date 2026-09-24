{ config, lib, ... }:

let
  cfg = config.ryoku.host;
in
{
  options.ryoku.host = {
    username = lib.mkOption {
      type = lib.types.str;
      description = "Primary user name for this device.";
    };

    homeDirectory = lib.mkOption {
      type = lib.types.str;
      default = "/home/${cfg.username}";
      description = "Home directory for the primary user.";
    };

    flakeDirectory = lib.mkOption {
      type = lib.types.str;
      default = "${cfg.homeDirectory}/nixos";
      description = "Live NixOS flake checkout used by nixified.";
    };
  };

  config = {
    users.users.${cfg.username} = {
      isNormalUser = true;
      name = cfg.username;
      home = cfg.homeDirectory;
      extraGroups = [
        "wheel"
        "networkmanager"
        "hermes"
        "vboxusers"
        "kvm"
        "gamemode"
        "input"
        "lp"
      ];
    };

    users.extraGroups.vboxusers.members = [ cfg.username ];
    home-manager.users.${cfg.username} = import ../home.nix;
    programs.nixified.directory = cfg.flakeDirectory;
  };
}

{ config, lib, pkgs, ... }:

let
  cfg = config.my.alarmClock;
  host = config.ryoku.host;
in
{
  options.my.alarmClock = {
    enable = lib.mkEnableOption "the Loud Alarm Clock (Rust + iced) daemon and GUI";
  };

  config = lib.mkIf cfg.enable {
    environment.systemPackages = [
      (pkgs.writeShellApplication {
        name = "alarm-gui";
        runtimeInputs = [ pkgs.alarm-clock ];
        text = ''
          exec ${pkgs.alarm-clock}/bin/alarm-gui "$@"
        '';
      })
      (pkgs.writeShellApplication {
        name = "alarmd";
        runtimeInputs = [ pkgs.alarm-clock ];
        text = ''
          exec ${pkgs.alarm-clock}/bin/alarmd "$@"
        '';
      })
      (pkgs.makeDesktopItem {
        name = "alarm-clock";
        desktopName = "Alarm Clock";
        exec = "alarm-gui";
        icon = "appointment-soon";
        categories = [ "Utility" "Clock" ];
        comment = "Loud alarm clock (daemon + GUI)";
      })
    ];

    systemd.user.services.alarmd = {
      description = "Loud Alarm Clock daemon";
      wantedBy = [ "default.target" ];
      serviceConfig = {
        ExecStart = "${pkgs.alarm-clock}/bin/alarmd";
        Restart = "on-failure";
        RestartSec = 3;
      };
      environment = {
        HOME = host.homeDirectory;
        XDG_RUNTIME_DIR = "/run/user/%U";
      };
    };

    # disable legacy shell-script timer if present
    systemd.user.timers.loud-alarm.enable = lib.mkForce false;
  };
}
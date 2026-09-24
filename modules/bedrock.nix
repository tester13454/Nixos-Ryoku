{ config, lib, pkgs, inputs, ... }:

let
  cfg = config.programs.bedrock-on-linux;
  # BedrockOnLinux only ships x86_64-linux; fall back gracefully on other arches.
  upstreamPkg =
    inputs.bedrock-on-linux.packages.${pkgs.stdenv.hostPlatform.system}.default
      or null;
in
{
  options.programs.bedrock-on-linux = {
    enable = lib.mkEnableOption "Minecraft Bedrock on Linux launcher (Windows Bedrock via WINE, flake github:Wyze3306/BedrockOnLinux)";

    package = lib.mkOption {
      type = lib.types.nullOr lib.types.package;
      default = upstreamPkg;
      defaultText = "inputs.bedrock-on-linux.packages.<system>.default";
      description = "BedrockOnLinux package to install. Override for testing / pinning.";
    };
  };

  config = lib.mkIf cfg.enable {
    assertions = [
      {
        assertion = cfg.package != null;
        message = "programs.bedrock-on-linux: no package for system ${pkgs.stdenv.hostPlatform.system} (upstream only supports x86_64-linux).";
      }
    ];

    environment.systemPackages = lib.optional (cfg.package != null) cfg.package;

    # Controller navigation reads /dev/input/event*. Without this, the
    # launcher warns "No permission to read the controller" and disables
    # gamepad menu navigation. uaccess grants it to the physically
    # logged-in user; the `input` group (added for mst in configuration.nix)
    # is what the upstream warning suggests and covers remote/edge cases.
    services.udev.extraRules = ''
      SUBSYSTEM=="input", ENV{ID_INPUT_JOYSTICK}=="1", TAG+="uaccess"
      SUBSYSTEM=="input", ENV{ID_INPUT_GAMEPAD}=="1", TAG+="uaccess"
    '';
  };

  meta.maintainers = [ ];
}

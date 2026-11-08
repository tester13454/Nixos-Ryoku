# The Epic Games Store launcher — Epic's first-party native Linux client
# (Preview since 2026-10-14). This is the delivery vehicle for "Fortnite on
# Linux": Fortnite is expected to be distributed through this launcher once
# Easy Anti-Cheat Linux v2 is available for the machine.
#
# The package itself lives in pkgs/epic-games-launcher (it is built from
# Epic's official AppImage, unpacked and run in an FHS environment; there
# is no nixpkgs package for it).
{ config, lib, pkgs, ... }:

let
  cfg = config.programs.epic-games-launcher;
in
{
  options.programs.epic-games-launcher = {
    enable = lib.mkEnableOption "the Epic Games Store launcher (native Linux Preview build)";

    package = lib.mkOption {
      type = lib.types.package;
      default = pkgs.epic-games-launcher;
      defaultText = "pkgs.epic-games-launcher";
      description = "The Epic Games Launcher package to install.";
    };
  };

  config = lib.mkIf cfg.enable {
    environment.systemPackages = [ cfg.package ];
  };

  meta.maintainers = [ ];
}

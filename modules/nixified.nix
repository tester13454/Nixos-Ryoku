{ config, lib, pkgs, ... }:

let
  cfg = config.programs.nixified;
in
{
  options.programs.nixified = {
    enable = lib.mkEnableOption "nixified, the NixOS flake update+rebuild+commit helper";

    package = lib.mkPackageOption pkgs "nixified" { };

    directory = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      description = "Flake directory nixified operates on (overridable at runtime via NIXIFIED_DIR).";
    };

    flakeAttr = lib.mkOption {
      type = lib.types.str;
      default = "nixos";
      description = "Flake attribute used as --flake <dir>#<attr> (overridable via NIXIFIED_FLAKE).";
    };

    autoPush = lib.mkOption {
      type = lib.types.bool;
      default = true;
      description = "Push to git remote after a successful update (runtime override: NIXIFIED_NO_PUSH=1 skips).";
    };

    clean = lib.mkOption {
      type = lib.types.bool;
      default = true;
      description = "Run the clean step (prune generations, gc, optimise store) at the end of `nixified update` (runtime override: NIXIFIED_NO_CLEAN=1 skips).";
    };

    keepGenerations = lib.mkOption {
      type = lib.types.ints.positive;
      default = 3;
      description = "How many generations `nixified clean` keeps per profile (overridable via NIXIFIED_KEEP_GENERATIONS).";
    };
  };

  config = lib.mkIf cfg.enable {
    # Package itself comes from the overlay in flake.nix
    # (same pattern as tt-offline / tiktok-desktop).
    environment.systemPackages = [ cfg.package ];

    # Declarative defaults; shell env wins at runtime (`NIXIFIED_DIR=... nixified update`).
    environment.variables = {
      NIXIFIED_FLAKE = lib.mkDefault cfg.flakeAttr;
      NIXIFIED_KEEP_GENERATIONS = lib.mkDefault (toString cfg.keepGenerations);
    }
    // lib.optionalAttrs (cfg.directory != null) {
      NIXIFIED_DIR = lib.mkDefault cfg.directory;
    }
    // lib.optionalAttrs (!cfg.autoPush) { NIXIFIED_NO_PUSH = "1"; }
    // lib.optionalAttrs (!cfg.clean) { NIXIFIED_NO_CLEAN = "1"; };
  };

  meta.maintainers = [ ];
}

# ~/nixos/modules/dramatis-web.nix — Dramatis character-chat frontend (public AGPL fork).
#
# The client is built on the host from the separate UI repository (pnpm needs
# the lockfile and workspace sources) and installed to a versioned directory
# by scripts/deploy-dramatis-web.sh. This module only points the platform at
# the installed tree through PLATFORM_WEBAPP_DIR, so no generated bundles are
# committed anywhere and the system closure stays reproducible: the Go package
# does not depend on the web tree at build time.
#
# A future step can move the pnpm build into a fixed-output Nix derivation
# once the UI repository has its own release tags; the interface (a directory
# of static files) will not change.
{ config, lib, ... }:

let
  cfg = config.myDramatisWeb;
in
{
  options.myDramatisWeb = {
    enable = lib.mkEnableOption "Dramatis web client serving";

    webappDir = lib.mkOption {
      type = lib.types.str;
      default = "/var/lib/dramatis/dist";
      description = "Installed client tree served by the platform. Managed by scripts/deploy-dramatis-web.sh.";
    };
  };

  config = lib.mkIf cfg.enable {
    systemd.services.platform.serviceConfig.Environment = [
      "PLATFORM_WEBAPP_DIR=${cfg.webappDir}"
    ];

    systemd.tmpfiles.rules = [
      "d /var/lib/dramatis 0755 root root"
    ];
  };
}

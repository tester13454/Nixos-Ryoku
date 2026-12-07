# Cloudflare WARP Zero Trust client daemon.
{ config, lib, pkgs, ... }:
let
  cfg = config.my.features.cloudflareWarp;

  # tailscaled's coordination traffic must bypass WARP. With WARP's full
  # tunnel active the daemon never gets a control key: 30 s dial timeouts to
  # controlplane/log.tailscale.com leave it at NoState ("You are logged
  # out"), which fails tailscale-model-gateway.service and with it
  # `nixos-rebuild switch` (exit 4, 2026-12-03). Excluding the coordination
  # hosts lets both run together -- the tailnet itself rides WARP's MASQUE
  # tunnel fine.
  excludeHosts = [
    "controlplane.tailscale.com"
    "login.tailscale.com"
    "log.tailscale.com"
  ];

  excludeScript = pkgs.writeShellScript "warp-tailscale-exclusions" ''
    set -eu
    cli=${pkgs.cloudflare-warp}/bin/warp-cli
    # The daemon may still be coming up; retry briefly rather than fail the
    # unit (and with it the activation).
    n=0
    until "$cli" --accept-tos status >/dev/null 2>&1; do
      n=$((n+1))
      [ "$n" -ge 30 ] && exit 0
      sleep 1
    done
    for h in ${lib.escapeShellArgs excludeHosts}; do
      "$cli" --accept-tos tunnel host add "$h" >/dev/null 2>&1 || true
    done
  '';
in {
  config = lib.mkIf cfg {
    services.cloudflare-warp.enable = true;

    systemd.services.warp-tailscale-exclusions = {
      description = "Exclude Tailscale coordination hosts from the WARP tunnel";
      wantedBy = [ "multi-user.target" ];
      after = [ "cloudflare-warp.service" "network-online.target" ];
      wants = [ "cloudflare-warp.service" ];
      serviceConfig = {
        Type = "oneshot";
        RemainAfterExit = true;
        ExecStart = excludeScript;
      };
    };
  };
}

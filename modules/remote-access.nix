# ~/nixos/modules/remote-access.nix — Tailscale, and how the app is reached.
#
# This module used to live, together with the SillyTavern service, inside
# modules/sillytavern.nix. SillyTavern was the *only* thing that needed remote
# access, so the two became entangled and removing the frontend would have
# quietly removed the tailnet too. Splitting them is what made deleting
# SillyTavern a one-line change instead of an outage on the phone.
#
# What it provides:
#   * tailscaled, with its firewall port open (UDP 41641 for WireGuard)
#   * tailscale0 allowed to reach the platform, and nothing else
#   * tailscale funnel, mounting the platform at https://<magicDNS> so the
#     browser gets TLS with a real certificate and no port forwarding.
#     Funnel (not plain serve) is deliberate: serve is tailnet-only, while
#     funnel exposes the same hostname on the public internet, which is what
#     external validators such as Linkvertise require.
#
# What it deliberately does NOT do:
#   * add the platform to networking.firewall.allowedTCPPorts. That is
#     LAN-global. The tailnet interface rule below is scoped to tailscale0, so
#     the service is not exposed to the local network at all.

{ config, lib, pkgs, ... }:

let
  cfg = config.myRemoteAccess;
  platformPort = config.myPlatform.port;
in
{
  options.myRemoteAccess = {
    enable = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = "Reach the web app over Tailscale, without port forwarding or a domain.";
    };

    servePort = lib.mkOption {
      type = lib.types.port;
      default = 443;
      description = "HTTPS port tailscale serve listens on, on tailscale0 only.";
    };
  };

  config = lib.mkIf cfg.enable {
    services.tailscale = {
      enable = true;
      # "client" mode: exit-node routing features off. This node serves the
      # tailnet, it is not a gateway.
      useRoutingFeatures = "client";
      openFirewall = true;
    };

    # Reachable from the tailnet only. Not allowedTCPPorts, which would open it
    # to every device on the local network.
    networking.firewall.interfaces."tailscale0" = {
      allowedTCPPorts = [ cfg.servePort platformPort ];
    };

    # tailscale serve config lives in tailscaled's own state, so this only has to
    # run once per boot; it is idempotent. Absolute store paths are required --
    # a bare `tailscale` resolved against the unit's PATH and failed 203/EXEC.
    #
    # ExecStop resets ALL serve configuration, so on a switch the old mount is
    # torn down and the new one applied. That matters here: this previously
    # pointed at SillyTavern on 8000, and a stale mount would keep proxying to a
    # port nothing listens on any more, presenting a working HTTPS URL that only
    # ever returned connection refused.
    systemd.services.tailscale-serve = {
      description = "Tailscale Funnel: expose the web app on the public internet over HTTPS";
      wantedBy = [ "multi-user.target" ];
      after = [ "tailscaled.service" "platform.service" "network-online.target" ];
      wants = [ "network-online.target" ];
      serviceConfig = {
        Type = "oneshot";
        RemainAfterExit = true;
        Restart = "on-failure";
        RestartSec = 10;
        ExecStart = [
          "${lib.getExe pkgs.tailscale} funnel --https=${toString cfg.servePort} --bg --yes http://127.0.0.1:${toString platformPort}"
        ];
        ExecStop = "${lib.getExe pkgs.tailscale} funnel reset";
      };
    };

    environment.systemPackages = [ pkgs.tailscale ];
  };
}

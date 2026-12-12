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
#   * an independent Funnel mount for the authenticated model gateway. This
#     is deliberately separate from `enable`: the model endpoint must be
#     reachable from Vercel, while the storefront stack can stay off.
#
# What it deliberately does NOT do:
#   * add the platform to networking.firewall.allowedTCPPorts. That is
#     LAN-global. The tailnet interface rule below is scoped to tailscale0, so
#     the service is not exposed to the local network at all.

{ config, lib, pkgs, ... }:

let
  cfg = config.myRemoteAccess;
  platformPort = config.myPlatform.port;
  anubisCfg = config.myPlatform.anubis;
  # When Anubis is enabled it is the actual front door; funnel to it instead
  # of straight to the platform. Otherwise the platform stays directly reachable.
  upstreamPort = if anubisCfg.enable then anubisCfg.port else platformPort;

  # `after = [ "tailscaled.service" ]` only orders the units, it does not make
  # the daemon ready: when a switch also restarts tailscaled (any tailscale
  # version bump does), the funnel units are started in the same transaction
  # against a daemon whose backend has no state yet, and
  # `tailscale funnel` exits 1 with "unexpected state: NoState". The
  # RestartSec retry then succeeds, but switch-to-configuration has already
  # recorded the failed start and reports the whole activation as failed
  # (status 4) — which aborts `nixified update` before its package step.
  # Wait, bounded, for the daemon to actually answer instead.
  tailscaleReady = pkgs.writeShellApplication {
    name = "tailscale-wait-ready";
    runtimeInputs = [ pkgs.tailscale pkgs.coreutils ];
    text = ''
      for _ in $(seq 1 60); do
        if tailscale status >/dev/null 2>&1; then
          exit 0
        fi
        sleep 1
      done
      echo "tailscale-wait-ready: tailscaled did not answer within 60s" >&2
      exit 1
    '';
  };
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
      description = "HTTPS port tailscale funnel listens on, on tailscale0 only.";
    };

    modelGateway = {
      enable = lib.mkOption {
        type = lib.types.bool;
        default = false;
        description = "Expose the authenticated model gateway through Tailscale Funnel at https://<magicDNS>.";
      };

      port = lib.mkOption {
        type = lib.types.port;
        default = 8010;
        description = "Loopback port of scripts/model-gateway.mjs.";
      };
    };
  };

  config = lib.mkMerge [
    (lib.mkIf cfg.enable {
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
      allowedTCPPorts = [ cfg.servePort ] ++ lib.optionals (!anubisCfg.enable) [ platformPort ] ++ lib.optionals anubisCfg.enable [ anubisCfg.port ];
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
      after = [ "tailscaled.service" "platform.service" "network-online.target" ] ++ lib.optionals anubisCfg.enable [ "anubis.service" ];
      wants = [ "network-online.target" ];
      serviceConfig = {
        Type = "oneshot";
        RemainAfterExit = true;
        Restart = "on-failure";
        RestartSec = 10;
        ExecStartPre = "${tailscaleReady}/bin/tailscale-wait-ready";
        ExecStart = [
          "${lib.getExe pkgs.tailscale} funnel --https=${toString cfg.servePort} --bg --yes http://127.0.0.1:${toString upstreamPort}"
        ];
        ExecStop = "${lib.getExe pkgs.tailscale} funnel reset";
      };
    };

      environment.systemPackages = [ pkgs.tailscale ];
    })

    # The model gateway is intentionally a separate opt-in. Vercel cannot join
    # the tailnet, so this must use Funnel (public HTTPS), not Serve. The
    # gateway still requires its bearer token; Funnel only provides transport.
    (lib.mkIf cfg.modelGateway.enable {
      services.tailscale = {
        enable = true;
        useRoutingFeatures = "client";
        openFirewall = true;
      };

      networking.firewall.interfaces."tailscale0".allowedTCPPorts = [ cfg.modelGateway.port ];

      systemd.services.tailscale-model-gateway = {
        description = "Tailscale Funnel: expose the authenticated model gateway over HTTPS";
        wantedBy = [ "multi-user.target" ];
        after = [ "tailscaled.service" "network-online.target" ];
        wants = [ "network-online.target" ];
        serviceConfig = {
          Type = "oneshot";
          RemainAfterExit = true;
          Restart = "on-failure";
          RestartSec = 10;
          ExecStartPre = "${tailscaleReady}/bin/tailscale-wait-ready";
          ExecStart = "${lib.getExe pkgs.tailscale} funnel --https=${toString cfg.servePort} --bg --yes http://127.0.0.1:${toString cfg.modelGateway.port}";
          # Remove only this HTTPS mount; `funnel reset` would also tear down
          # the separate storefront mount if both features are ever enabled.
          ExecStop = "${lib.getExe pkgs.tailscale} funnel --https=${toString cfg.servePort} off";
        };
      };

      environment.systemPackages = [ pkgs.tailscale ];
    })
  ];
}

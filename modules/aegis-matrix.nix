# modules/aegis-matrix.nix — the tailnet-only Matrix home server behind Aegis.
#
# Aegis alerts have to survive the host, so the alert channel cannot share
# fate with it. Matrix is the on-host fan-out (a persistent room the operator
# reads from any device); Discord is the off-host witness. Synapse here is
# therefore deliberately small: loopback only, federation off, registration
# off, joined to the tailnet for client access. It is not a general-purpose
# chat server.
#
# Secrets live in /etc/secrets/aegis/matrix-secrets.yaml and are pulled in via
# extraConfigFiles, so nothing secret is ever rendered into the Nix store. The
# operator creates that file once; this module creates only its directory.
{ config
, lib
, pkgs
, ...
}:

let
  cfg = config.myAegis;
in
{
  config = lib.mkIf (cfg.enable && cfg.alerts.matrix.enable) {
    # Synapse needs a database. It shares the platform's cluster with its own
    # role, so alert history is not entangled with platform data.
    services.postgresql.ensureDatabases = [ "matrix-synapse" ];
    services.postgresql.ensureUsers = [
      {
        name = "matrix-synapse";
        ensureDBOwnership = true;
      }
    ];

    services.matrix-synapse = {
      enable = true;
      # The client reaches it over the tailnet; the server name is the value
      # baked into user ids, so it must stay stable once chosen.
      settings = {
        server_name = cfg.alerts.matrix.serverName;
        pid_file = "/run/matrix-synapse.pid";
        enable_registration = false;
        enable_registration_without_verification = false;
        report_stats = false;
        # No presence: this is an alert inbox, not a network. Federation is
        # left unconfigured and no federation listener is opened.
        presence.enabled = false;
        listeners = [
          {
            port = 8008;
            bind_addresses = [ "127.0.0.1" ];
            type = "http";
            tls = false;
            x_forwarded = false;
            resources = [ { names = [ "client" "federation" ]; compress = false; } ];
          }
        ];
        database = {
          name = "matrix-synapse";
          user = "matrix-synapse";
          host = "/run/postgresql";
        };
      };
      # macaroon_secret_key, form_secret, registration_shared_secret and the
      # PostgreSQL password (if TCP auth is used) come from this file.
      extraConfigFiles = [ "/etc/secrets/aegis/matrix-secrets.yaml" ];
    };

    systemd.services.matrix-synapse = {
      after = [ "postgresql.service" ];
      serviceConfig = {
        # Synapse holds alert history; cap it so it can never crowd out the
        # platform on this 15 GiB host.
        MemoryMax = "768M";
        MemoryHigh = "640M";
        Restart = "always";
      };
    };

    systemd.tmpfiles.rules = [
      # Parent is created by modules/aegis.nix.
      "d ${cfg.secretsDir} 0700 root root -"
    ];

    # Reachable only from the tailnet. `tailscale serve` terminates TLS on the
    # tailnet interface; nothing is bound publicly.
    networking.firewall.interfaces."tailscale0".allowedTCPPorts = [ 8008 ];
  };
}

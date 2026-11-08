# modules/aegis.nix — the Aegis security watcher.
#
# Aegis is defence *for* the Dramatis host, deliberately built to survive the
# host. The sensor reads journald, the audit log, the app audit stream and a
# hash manifest of watch paths; it signs numbered, hash-chained batches and
# only ever pushes them to the watcher. The watcher stores them append-only,
# runs JSON rules plus statistical/UEBA anomaly detection, raises alerts on
# Matrix and Discord, and *requests* (never performs) tiered containment
# through the off-host GitHub Actions executor, which holds the Tailscale
# authority. A compromised host can therefore at worst stop reporting — it
# cannot erase history, forge a verdict, or silently lift containment.
#
# Everything bundled here is our own code; there is no closed-source release
# to fetch. The Matrix server used for alerts lives in modules/aegis-matrix.nix.
{ config
, lib
, pkgs
, ...
}:

let
  cfg = config.myAegis;
  watcherUnit = "aegis-watcher.service";
  credentialsDir = "/run/credentials/${watcherUnit}";
in
{
  options.myAegis = {
    enable = lib.mkEnableOption "the Aegis security watcher (sensor + watcher + rule engine)";

    package = lib.mkOption {
      type = lib.types.package;
      default = pkgs.aegis;
      description = "The Aegis package to run.";
    };

    stateDir = lib.mkOption {
      type = lib.types.path;
      default = "/var/lib/aegis";
      description = "State directory for sensor keys, cursors and the spool.";
    };

    watcherStateDir = lib.mkOption {
      type = lib.types.path;
      default = "/var/lib/aegis-watcher";
      description = "State directory for the watcher database and checkpoints.";
    };

    sensor = {
      enable = lib.mkEnableOption "the Aegis sensor (defaults to on when Aegis is enabled)";
      flushSeconds = lib.mkOption {
        type = lib.types.int;
        default = 10;
        description = "Maximum seconds an event may wait before a batch is flushed.";
      };
      heartbeatSeconds = lib.mkOption {
        type = lib.types.int;
        default = 30;
        description = "Seconds between heartbeat events; the watcher treats silence as a signal.";
      };
      integrityInterval = lib.mkOption {
        type = lib.types.int;
        default = 300;
        description = "Seconds between integrity manifest scans.";
      };
      integrityPaths = lib.mkOption {
        type = lib.types.listOf lib.types.str;
        default = [ ];
        description = "Extra absolute paths for the integrity collector to hash.";
      };
      appAuditPath = lib.mkOption {
        type = lib.types.path;
        default = "/var/lib/aegis/app-audit.jsonl";
        description = "JSONL stream the platform appends high-value actions to.";
      };
      tetragon = {
        enable = lib.mkEnableOption "reading the Tetragon event stream";
        path = lib.mkOption {
          type = lib.types.path;
          default = "/var/log/aegis/tetragon.json";
        };
      };
    };

    watcher = {
      enable = lib.mkEnableOption "the Aegis watcher (defaults to on when Aegis is enabled)";
      watcherId = lib.mkOption {
        type = lib.types.str;
        default = "dramatis";
      };
      bindHost = lib.mkOption {
        type = lib.types.str;
        default = "127.0.0.1";
      };
      bindPort = lib.mkOption {
        type = lib.types.port;
        # NOT 8787: the guardian dashboard (modules/guardian.nix) already
        # listens there, and the watcher crashed in a bind loop
        # ("Address already in use") on any host running both stacks.
        default = 8789;
      };
      silenceSeconds = lib.mkOption {
        type = lib.types.int;
        default = 120;
        description = "Report a missing sensor after this many seconds without events.";
      };
    };

    relay = {
      enable = lib.mkEnableOption "running an Aegis relay node that forwards batches onward";
      nodeId = lib.mkOption { type = lib.types.str; default = ""; };
      bindHost = lib.mkOption { type = lib.types.str; default = "127.0.0.1"; };
      bindPort = lib.mkOption { type = lib.types.port; default = 8788; };
      routes = lib.mkOption {
        type = lib.types.attrsOf lib.types.str;
        default = { };
        description = "next_node_id -> URL for this relay's onward hops.";
      };
    };

    # Sensor Ed25519 public keys (base64) the watcher will accept batches from.
    allowedPubkeys = lib.mkOption {
      type = lib.types.listOf lib.types.str;
      default = [ ];
      description = "Base64 Ed25519 public keys of sensors allowed to submit batches.";
    };

    # Optional multi-hop relay route for the sensor to send through.
    relayPeers = lib.mkOption {
      type = lib.types.listOf (lib.types.submodule {
        options = {
          nodeId = lib.mkOption { type = lib.types.str; };
          url = lib.mkOption { type = lib.types.str; };
          publicKey = lib.mkOption { type = lib.types.str; };
        };
      });
      default = [ ];
    };

    # host label -> Tailscale device id, used by the containment request.
    devices = lib.mkOption {
      type = lib.types.attrsOf lib.types.str;
      default = { };
    };

    containment = {
      minTier = lib.mkOption {
        type = lib.types.enum [ "tier1_edge" "tier2_node" ];
        default = "tier1_edge";
        description = "Lowest containment tier the watcher may request automatically.";
      };
      github = {
        enable = lib.mkEnableOption "requesting containment through the GitHub Actions executor";
        repository = lib.mkOption { type = lib.types.str; default = ""; };
        eventType = lib.mkOption { type = lib.types.str; default = "aegis-contain"; };
      };
    };

    alerts = {
      discord.enable = lib.mkEnableOption "Discord alert delivery";
      matrix = {
        enable = lib.mkEnableOption "Matrix alert delivery";
        serverName = lib.mkOption {
          type = lib.types.str;
          default = "aegis.tailnet";
          description = "Matrix server_name baked into user ids; keep it stable.";
        };
        roomId = lib.mkOption {
          type = lib.types.str;
          default = "aegis";
          description = "Matrix room id or alias the watcher posts alerts to.";
        };
      };
      dedupSeconds = lib.mkOption { type = lib.types.int; default = 900; };
    };

    postgres = {
      enable = lib.mkEnableOption "reading the platform audit table directly";
      dsn = lib.mkOption {
        type = lib.types.str;
        default = "dbname=platform user=aegis_reader host=/run/postgresql";
      };
    };

    audit = {
      enable = lib.mkOption {
        type = lib.types.bool;
        default = true;
        description = "Enable the kernel audit subsystem with the Aegis rule set.";
      };
    };

    secretsDir = lib.mkOption {
      type = lib.types.path;
      default = "/etc/secrets/aegis";
    };
  };

  config = lib.mkIf cfg.enable {
    assertions = [
      {
        assertion = cfg.sensor.enable || cfg.watcher.enable;
        message = "myAegis: at least one of sensor/watcher must be enabled.";
      }
      {
        assertion = !cfg.containment.github.enable || cfg.containment.github.repository != "";
        message = "myAegis.containment.github.repository must be set when the executor is enabled.";
      }
    ];

    users.users.aegis = {
      isSystemUser = true;
      group = "aegis";
      home = cfg.stateDir;
      description = "Aegis security watcher";
    };
    users.groups.aegis = { };

    systemd.tmpfiles.rules = [
      "d ${cfg.stateDir} 0750 aegis aegis -"
      "d ${cfg.watcherStateDir} 0750 aegis aegis -"
      "d ${cfg.secretsDir} 0700 root root -"
      # Empty placeholders so the units start before the operator installs
      # real tokens; an empty secret disables that notifier.
      "f ${cfg.secretsDir}/matrix-token 0600 root root -"
      "f ${cfg.secretsDir}/discord-webhook 0600 root root -"
      "f ${cfg.secretsDir}/github-dispatch-token 0600 root root -"
    ];

    # ----------------------------------------------------------------------
    # Generated configuration.
    # ----------------------------------------------------------------------
    environment.etc."aegis/sensor.json".text = builtins.toJSON {
      host = cfg.watcher.watcherId;
      state_dir = cfg.stateDir;
      key_file = "${cfg.stateDir}/sensor-ed25519.key";
      salt_file = "${cfg.stateDir}/redaction-salt";
      batch = { max_events = 500; flush_seconds = cfg.sensor.flushSeconds; };
      heartbeat_seconds = cfg.sensor.heartbeatSeconds;
      watcher =
        if cfg.relayPeers != [ ] then
          {
            url = "http://${cfg.watcher.bindHost}:${toString cfg.watcher.bindPort}/ingest";
            timeout = 20;
            relay = map (peer: {
              node_id = peer.nodeId;
              url = peer.url;
              public_key = peer.publicKey;
            }) cfg.relayPeers;
          }
        else
          {
            url = "http://${cfg.watcher.bindHost}:${toString cfg.watcher.bindPort}/ingest";
            timeout = 20;
            relay = [ ];
          };
      sources = {
        journald = { enabled = true; since = "-2 min"; max_lines = 2000; };
        auditd = { enabled = true; path = "/var/log/audit/audit.log"; };
        tetragon = { enabled = cfg.sensor.tetragon.enable; path = cfg.sensor.tetragon.path; };
        integrity = {
          enabled = true;
          interval = cfg.sensor.integrityInterval;
          paths = cfg.sensor.integrityPaths;
        };
        appaudit = { enabled = true; path = cfg.sensor.appAuditPath; };
        postgres = {
          enabled = cfg.postgres.enable;
          dsn = cfg.postgres.dsn;
        };
      };
    };

    environment.etc."aegis/watcher.json".text = builtins.toJSON {
      watcher_id = cfg.watcher.watcherId;
      state_dir = cfg.watcherStateDir;
      key_file = "${cfg.watcherStateDir}/watcher-ed25519.key";
      rules_dir = "${cfg.package}/share/aegis/rules";
      checkpoint_seconds = 900;
      silence_seconds = cfg.watcher.silenceSeconds;
      hosts = [ cfg.watcher.watcherId ];
      allowed_pubkeys = cfg.allowedPubkeys;
      allowed_pubkeys_file = "${cfg.stateDir}/sensor-ed25519.pub";
      bind = {
        host = cfg.watcher.bindHost;
        port = cfg.watcher.bindPort;
      };
      relay = {
        enabled = cfg.relay.enable;
        node_id = cfg.relay.nodeId;
        key_file = "${cfg.watcherStateDir}/relay-x25519.key";
      };
      alerts = {
        dedup_seconds = cfg.alerts.dedupSeconds;
        matrix = {
          enabled = cfg.alerts.matrix.enable;
          homeserver = "http://127.0.0.1:8008";
          room_id = cfg.alerts.matrix.roomId;
          access_token_file = "${credentialsDir}/matrix-token";
        };
        discord = {
          enabled = cfg.alerts.discord.enable;
          webhook_file = "${credentialsDir}/discord-webhook";
        };
      };
      containment = {
        min_tier = cfg.containment.minTier;
        devices = cfg.devices;
        github = {
          enabled = cfg.containment.github.enable;
          token_file = "${credentialsDir}/github-dispatch-token";
          repository = cfg.containment.github.repository;
          event_type = cfg.containment.github.eventType;
        };
      };
    };

    # Always emitted (inert when the relay is disabled): gating the entry with
    # mkIf inside .text leaves environment.etc defined without a source.
    environment.etc."aegis/relay.json".text = builtins.toJSON {
      node_id = cfg.relay.nodeId;
      key_file = "${cfg.watcherStateDir}/relay-x25519.key";
      routes = cfg.relay.routes;
      bind = { host = cfg.relay.bindHost; port = cfg.relay.bindPort; };
    };

    # ----------------------------------------------------------------------
    # Kernel audit: the sensor's richest process/exec source.
    # ----------------------------------------------------------------------
    security.auditd.enable = lib.mkIf cfg.audit.enable true;
    security.audit.rules = lib.mkIf cfg.audit.enable [
      "-D"
      # Backlog limit: auditctl's -b. (`--backlog_limit` is a kernel boot
      # parameter, not an auditctl option — auditctl 4.x rejects it with
      # "Option --backlog_limit is invalid", which failed the whole switch.)
      "-b 8192"
      "-f 1"
      # Identity and account changes.
      "-w /etc/passwd -p wa -k aegis-identity"
      "-w /etc/shadow -p wa -k aegis-identity"
      "-w /etc/group -p wa -k aegis-identity"
      "-w /etc/sudoers -p wa -k aegis-priv"
      "-w /etc/sudoers.d -p wa -k aegis-priv"
      # Persistence surfaces.
      "-w /etc/systemd/system -p wa -k aegis-systemd"
      "-w /etc/cron.d -p wa -k aegis-cron"
      "-w /var/spool/cron -p wa -k aegis-cron"
      "-w /etc/ld.so.preload -p wa -k aegis-preload"
      "-w /root/.ssh -p wa -k aegis-ssh"
      # Processor and service execution.
      "-a always,exit -F arch=b64 -S execve -k aegis-exec"
      "-a always,exit -F arch=b64 -S connect -k aegis-net"
      "-a always,exit -F arch=b64 -S ptrace -k aegis-ptrace"
      "-a always,exit -F arch=b64 -S bpf -k aegis-bpf"
      "-a always,exit -F arch=b64 -S init_module -S finit_module -k aegis-module"
      # Aegis's own surface, so tampering is provable.
      "-w /etc/aegis -p wa -k aegis-config"
    ];

    # ----------------------------------------------------------------------
    # Services.
    # ----------------------------------------------------------------------
    # The platform owns security_audit; the sensor reads it through a role
    # that can do nothing else. The role and grant are applied here rather
    # than in the migration because CREATE ROLE needs the postgres superuser,
    # while migrations run as the least-privilege platform role.
    systemd.services.aegis-db-init = lib.mkIf cfg.postgres.enable {
      description = "Create the read-only Aegis audit role";
      wantedBy = [ "multi-user.target" ];
      after = [ "postgresql.service" "platform.service" ];
      wants = [ "platform.service" ];
      serviceConfig = {
        Type = "oneshot";
        RemainAfterExit = true;
        User = "postgres";
        ExecStart = pkgs.writeShellScript "aegis-db-init" ''
          set -eu
          PSQL="${pkgs.postgresql_17}/bin/psql"
          # platform applies its migrations during startup; wait for the
          # table instead of racing it.
          i=0
          while [ "$i" -lt 60 ]; do
            if $PSQL -d platform -tAc \
              "SELECT to_regclass('public.security_audit') IS NOT NULL" | grep -q t; then
              break
            fi
            i=$((i + 1))
            sleep 2
          done
          $PSQL -d platform -v ON_ERROR_STOP=1 <<'SQL'
          DO $$
          BEGIN
            IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'aegis_reader') THEN
              CREATE ROLE aegis_reader LOGIN;
            END IF;
          END
          $$;
          GRANT USAGE ON SCHEMA public TO aegis_reader;
          GRANT SELECT ON security_audit TO aegis_reader;
          SQL
        '';
      };
    };

    # Publish the sensor's public key so a watcher on the same host can accept
    # it without an operator copying base64 between config files.
    systemd.services.aegis-sensor-key = lib.mkIf cfg.sensor.enable {
      description = "Publish the Aegis sensor public key";
      wantedBy = [ "multi-user.target" ];
      after = [ "aegis-db-init.service" ];
      before = [ "aegis-sensor.service" "aegis-watcher.service" ];
      serviceConfig = {
        Type = "oneshot";
        RemainAfterExit = true;
        User = "aegis";
        Group = "aegis";
        StateDirectory = "aegis";
        ExecStart = pkgs.writeShellScript "aegis-sensor-key" ''
          set -eu
          umask 022
          ${cfg.package}/bin/aegis-sensor /etc/aegis/sensor.json --print-pubkey \
            > ${cfg.stateDir}/sensor-ed25519.pub.tmp
          mv ${cfg.stateDir}/sensor-ed25519.pub.tmp ${cfg.stateDir}/sensor-ed25519.pub
        '';
      };
    };

    systemd.services.aegis-relay-key = lib.mkIf cfg.relay.enable {
      description = "Publish the Aegis relay public key";
      wantedBy = [ "multi-user.target" ];
      before = [ "aegis-relay.service" ];
      serviceConfig = {
        Type = "oneshot";
        RemainAfterExit = true;
        User = "aegis";
        Group = "aegis";
        StateDirectory = "aegis-watcher";
        ExecStart = pkgs.writeShellScript "aegis-relay-key" ''
          set -eu
          umask 022
          ${cfg.package}/bin/aegis-relay /etc/aegis/relay.json --print-pubkey \
            > ${cfg.watcherStateDir}/relay-x25519.pub.tmp
          mv ${cfg.watcherStateDir}/relay-x25519.pub.tmp ${cfg.watcherStateDir}/relay-x25519.pub
        '';
      };
    };

    systemd.services.aegis-sensor = lib.mkIf cfg.sensor.enable {
      description = "Aegis security sensor";
      wantedBy = [ "multi-user.target" ];
      after = [ "tailscaled.service" "postgresql.service" "platform.service" "aegis-db-init.service" "aegis-sensor-key.service" ];
      wants = [ "aegis-sensor-key.service" ];
      serviceConfig = {
        Type = "simple";
        ExecStart = "${cfg.package}/bin/aegis-sensor /etc/aegis/sensor.json";
        User = "aegis";
        Group = "aegis";
        Restart = "always";
        RestartSec = 5;
        StateDirectory = "aegis";
        # Read-only system, with the state and audit surfaces carved out.
        NoNewPrivileges = true;
        ProtectSystem = "strict";
        ProtectHome = true;
        PrivateTmp = true;
        PrivateDevices = true;
        ProtectControlGroups = true;
        RestrictAddressFamilies = [ "AF_UNIX" "AF_INET" "AF_INET6" ];
        RestrictNamespaces = true;
        LockPersonality = true;
        SystemCallFilter = [ "@system-service" ];
        ReadWritePaths = [ cfg.stateDir ];
        ReadOnlyPaths = [ "/var/log/audit" ]
        ++ lib.optional cfg.sensor.tetragon.enable cfg.sensor.tetragon.path
        ++ lib.optional cfg.postgres.enable "/run/postgresql";
        SupplementaryGroups = [ "systemd-journal" ];
      };
    };

    systemd.services.aegis-watcher = lib.mkIf cfg.watcher.enable {
      description = "Aegis security watcher";
      wantedBy = [ "multi-user.target" ];
      after = [ "aegis-matrix.service" "aegis-sensor-key.service" ];
      wants = lib.optionals cfg.alerts.matrix.enable [ "aegis-matrix.service" ]
      ++ lib.optional cfg.sensor.enable "aegis-sensor-key.service";
      serviceConfig = {
        Type = "simple";
        ExecStart = "${cfg.package}/bin/aegis-watcher /etc/aegis/watcher.json";
        User = "aegis";
        Group = "aegis";
        Restart = "always";
        RestartSec = 5;
        StateDirectory = "aegis-watcher";
        NoNewPrivileges = true;
        ProtectSystem = "strict";
        ProtectHome = true;
        PrivateTmp = true;
        ProtectControlGroups = true;
        RestrictAddressFamilies = [ "AF_UNIX" "AF_INET" "AF_INET6" ];
        RestrictNamespaces = true;
        LockPersonality = true;
        SystemCallFilter = [ "@system-service" "@network-io" ];
        ReadWritePaths = [ cfg.watcherStateDir ];
        # Only the tokens the watcher genuinely needs are handed over, and only
        # while the unit is running.
        LoadCredential = lib.optionals cfg.alerts.matrix.enable [
          "matrix-token:${cfg.secretsDir}/matrix-token"
        ] ++ lib.optionals cfg.alerts.discord.enable [
          "discord-webhook:${cfg.secretsDir}/discord-webhook"
        ] ++ lib.optionals cfg.containment.github.enable [
          "github-dispatch-token:${cfg.secretsDir}/github-dispatch-token"
        ];
      };
    };

    systemd.services.aegis-relay = lib.mkIf cfg.relay.enable {
      description = "Aegis relay node";
      wantedBy = [ "multi-user.target" ];
      after = [ "aegis-relay-key.service" ];
      wants = [ "aegis-relay-key.service" ];
      serviceConfig = {
        Type = "simple";
        ExecStart = "${cfg.package}/bin/aegis-relay /etc/aegis/relay.json";
        User = "aegis";
        Group = "aegis";
        Restart = "always";
        StateDirectory = "aegis-watcher";
        NoNewPrivileges = true;
        ProtectSystem = "strict";
        ProtectHome = true;
        PrivateTmp = true;
        RestrictNamespaces = true;
        SystemCallFilter = [ "@system-service" "@network-io" ];
        ReadWritePaths = [ cfg.watcherStateDir ];
      };
    };
  };
}

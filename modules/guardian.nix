# guardian — owner-side control plane for child accounts.
#
# One feature toggle (my.features.guardian) turns the whole thing on:
#   * per-child accounts with their own home (home/<child>.nix), their own
#     nix profile, their own keyring/dbus/flatpak — no access to the
#     owner's home (0700), no sudo, no polkit admin, no wheel
#   * a root-owned daemon (pkgs/guardian) that accounts screen time and
#     app usage, enforces daily limits, curfews and per-app budgets
#   * a seamless switch: `guardian switch <user>` moves the seat to the
#     other user's live session with no password (logind's chvt action is
#     allow_active=yes) — no greeter, so no Wayland DRM-master race
#   * an owner dashboard (loopback web + CLI) and a child-visible
#     `guardian budget` so limits are never a surprise
#
# Policy is declared here (declarative, root-owned) and enforced by
# root-owned units. Nothing in the enforcement path lives in a child's
# own user manager: a child can edit ~/.config/systemd/user, so limits
# enforced through user-manager drop-ins would be defeatable.
{
  config,
  lib,
  pkgs,
  ...
}:

let
  cfg = config.my.guardian;
  owner = config.ryoku.host.username;
in
{
  options.my.guardian = {
    enable = lib.mkEnableOption "the guardian: child accounts, limits, usage accounting and the owner dashboard";

    children = lib.mkOption {
      type = lib.types.attrsOf (lib.types.submodule ({ name, ... }: {
        options = {
          enable = lib.mkOption {
            type = lib.types.bool;
            default = true;
            description = "Master switch for this child account.";
          };

          uid = lib.mkOption {
            type = lib.types.ints.unsigned;
            default = 1500;
            description = "Pinned uid — never let a rebuild reshuffle it.";
          };

          home = lib.mkOption {
            type = lib.types.str;
            default = "/home/${name}";
            description = "Home directory (0700, created by NixOS).";
          };

          homeModule = lib.mkOption {
            type = lib.types.path;
            default = ../home + "/${name}.nix";
            defaultText = lib.literalExpression "../home/<child>.nix";
            description = "Home Manager module for this account (its apps, config, budget helper).";
          };

          initialHashedPassword = lib.mkOption {
            type = lib.types.str;
            default = "!";
            description = ''
              Hashed password (mkpasswd output). "!" = locked account —
              the child cannot log in until you set one. Generate with
              scripts/guardian-setup.sh.
            '';
          };

          groups = lib.mkOption {
            type = lib.types.listOf lib.types.str;
            default = [ "networkmanager" ];
            description = "Extra groups. Deliberately excludes wheel/kvm/input/video — no admin, no GPU/game access.";
          };

          dailyLimit = lib.mkOption {
            type = lib.types.str;
            default = "3h";
            example = "2h";
            description = "Daily active screen-time budget (e.g. 90m, 3h). Enforced by the root daemon; the session ends with a notice and a grace period.";
          };

          curfew = lib.mkOption {
            type = lib.types.nullOr (lib.types.submodule {
              options = {
                from = lib.mkOption { type = lib.types.str; example = "21:30"; };
                to = lib.mkOption { type = lib.types.str; example = "07:00"; };
              };
            });
            default = null;
            description = "Time window outside which the child's sessions are ended. Overnight windows (from > to) are supported.";
          };

          appBudgets = lib.mkOption {
            type = lib.types.attrsOf lib.types.str;
            default = { };
            example = { steam = "1h"; firefox = "3h"; };
            description = "Per-application daily budgets (process comm name). When a budget is spent the app is closed (SIGTERM), not the whole session.";
          };

          blockedDomains = lib.mkOption {
            type = lib.types.listOf lib.types.str;
            default = [ ];
            example = [ "example.com" ];
            description = ''
              Domains blocked for this account: enforced in the browser
              policies (root-owned) and, best effort, by an nftables set
              the daemon refreshes. Not a guarantee against DoH/VPN —
              it is a speed bump, deliberately.
            '';
          };

          allowedDomains = lib.mkOption {
            type = lib.types.listOf lib.types.str;
            default = [ ];
            example = [ "wikipedia.org" ];
            description = "Domains explicitly allowed (browser policy exceptions).";
          };
        };
      }));
      default = { };
      description = "Child accounts, keyed by user name.";
    };

    dashboard = {
      enable = lib.mkOption {
        type = lib.types.bool;
        default = true;
        description = "Serve the loopback dashboard (127.0.0.1 only).";
      };

      port = lib.mkOption {
        type = lib.types.port;
        default = 8787;
        description = "Loopback port for the dashboard.";
      };
    };
  };

  config = lib.mkIf cfg.enable {
    assertions = [
      {
        assertion = config.home-manager.users != { };
        message = "guardian: home-manager must be imported (parts/hosts.nix does that) before child accounts can be declared.";
      }
      {
        assertion = builtins.all (name: builtins.pathExists (config.my.guardian.children.${name}.homeModule))
          (builtins.attrNames config.my.guardian.children);
        message = "guardian: each child needs a home module (home/<child>.nix). Copy home/child.nix to start.";
      }
    ];

    # --- the guardian group: who may read usage data and switch sessions ---
    users.groups.guardian = {
      members = [ owner ];
    };
    users.users = lib.mkMerge [
      {
        guardian = {
          isSystemUser = true;
          group = "guardian";
          description = "Guardian dashboard and usage data reader";
        };
      }
      # mkMerge: the owner account is defined by modules/host-identity.nix
      # — both must merge rather than clash.
      (lib.mapAttrs
        (name: child: {
          isNormalUser = true;
          uid = child.uid;
          group = "users";
          home = child.home;
          description = "Guardian child account";
          extraGroups = child.groups;
          initialHashedPassword = child.initialHashedPassword;
          createHome = true;
        })
        (lib.filterAttrs (_: c: c.enable) cfg.children))
    ];

    home-manager.users = lib.mkMerge [
      (lib.mapAttrs
        (_: child: import child.homeModule)
        (lib.filterAttrs (_: c: c.enable) cfg.children))
    ];

    # --- policy: root-owned, readable by the guardian group only ---
    environment.etc."guardian/policy.json" = {
      mode = "0440";
      uid = 0;
      group = "guardian";
      source = pkgs.writeText "guardian-policy.json" (builtins.toJSON {
        children = lib.mapAttrs (_: c: {
          inherit (c) enable dailyLimit curfew appBudgets blockedDomains allowedDomains;
        }) (lib.filterAttrs (_: c: c.enable) cfg.children);
      });
    };

    # --- browser policies: the primary web filter, root-owned ---
    environment.etc."firefox/policies/policies.json" = lib.mkIf (cfg.children != { }) {
      mode = "0444";
      source = pkgs.writeText "firefox-policies.json" (builtins.toJSON {
        Policies = {
          WebsiteFilter = {
            Block = lib.concatLists (lib.map (c: c.blockedDomains) (lib.attrValues cfg.children));
            Exceptions = lib.concatLists (lib.map (c: c.allowedDomains) (lib.attrValues cfg.children));
          };
          DNSOverHTTPS = { Enabled = false; };
        };
      });
    };

    environment.etc."chromium/policies/managed/guardian.json" = lib.mkIf (cfg.children != { }) {
      mode = "0444";
      source = pkgs.writeText "chromium-guardian.json" (builtins.toJSON {
        URLBlocklist = lib.concatLists (lib.map (c: c.blockedDomains) (lib.attrValues cfg.children));
        DnsOverHttpsMode = "off";
        SafeBrowsingProtection = true;
      });
    };

    # --- the daemon ---
    systemd.services.guardian = {
      description = "Guardian: child account limits, curfew and screen-time accounting";
      wantedBy = [ "multi-user.target" ];
      after = [ "systemd-logind.service" ];
      wants = [ "systemd-logind.service" ];
      serviceConfig = {
        ExecStart = "${pkgs.guardian}/bin/guardian daemon";
        Type = "simple";
        Restart = "on-failure";
        RestartSec = 5;
        # Root is required to end another user's session and to maintain
        # the nftables blocklist; everything else is locked down.
        User = "root";
        NoNewPrivileges = true;
        ProtectSystem = "strict";
        ProtectHome = true;
        PrivateTmp = true;
        PrivateDevices = false; # nft/notify need sockets
        StateDirectory = "guardian";
        StateDirectoryMode = "0750";
        ReadWritePaths = [ "/var/lib/guardian" ];
        # loginctl + nft need these to talk to the system manager and netfilter.
        RestrictAddressFamilies = [ "AF_UNIX" "AF_INET" "AF_INET6" "AF_NETLINK" ];
      };
    };

    # --- the owner dashboard ---
    systemd.services.guardian-dashboard = lib.mkIf cfg.dashboard.enable {
      description = "Guardian dashboard (loopback only)";
      wantedBy = [ "multi-user.target" ];
      serviceConfig = {
        ExecStart = "${pkgs.guardian}/bin/guardian serve --port ${toString cfg.dashboard.port}";
        Type = "simple";
        User = "guardian";
        Group = "guardian";
        Restart = "on-failure";
        RestartSec = 5;
        NoNewPrivileges = true;
        ProtectSystem = "strict";
        ProtectHome = true;
        PrivateTmp = true;
        ReadOnlyPaths = [ "/var/lib/guardian" "/etc/guardian" ];
        RestrictAddressFamilies = [ "AF_UNIX" "AF_INET" "AF_INET6" ];
      };
    };

    # The owner (and only the owner) gets the CLI.
    environment.systemPackages = [ pkgs.guardian ];
  };
}

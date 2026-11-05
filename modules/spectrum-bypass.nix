# spectrum-bypass — survive gateway-side "pause schedules" (e.g. Spectrum
# Advanced WiFi per-MAC device pauses) on the Wi-Fi interface.
#
# Pieces:
#   * prepare (oneshot at boot): every Wi-Fi connection profile gets
#     802-11-wireless.cloned-mac-address = "random" (or pinnedMac), so each
#     association presents a fresh station MAC — a MAC the gateway has never
#     seen is not on any pause list.
#   * watchdog (timer): probes external connectivity; if dead (or Wi-Fi
#     down), cycles reconnect attempts, regenerating the MAC per attempt,
#     falling back to the pinned/spoofed MAC once random attempts are used
#     up. Also nudges warp-cli to reconnect when warp-svc is running.
#   * discover (CLI): prints live LAN neighbour MACs as pinnedMac candidates.
#
# Scripts live in files/ and take their options via env so they can be
# exercised outside NixOS (SB_MOCK=1 + fake command dir, logged to $SB_LOG).
{
  config,
  lib,
  pkgs,
  ...
}: let
  cfg = config.my.spectrumBypass;

  watchdog = pkgs.writeShellScriptBin "spectrum-bypass-watchdog"
    (builtins.readFile ../files/spectrum-bypass-watchdog.sh);
  prepare = pkgs.writeShellScriptBin "spectrum-bypass-prepare"
    (builtins.readFile ../files/spectrum-bypass-prepare.sh);
  discover = pkgs.writeShellScriptBin "spectrum-bypass-discover"
    (builtins.readFile ../files/spectrum-bypass-discover.sh);

  commonEnv = [
    "SB_IWD_MAINCONF=${cfg.iwdMainConf}"
    "SB_IWD_PROFILEDIR=${cfg.iwdProfileDir}"
  ] ++ lib.optionals (cfg.pinnedMac != null) [ "SB_PINNED=${cfg.pinnedMac}" ];
in {
  options.my.spectrumBypass = {
    enable = lib.mkEnableOption "the pause-schedule evader: Wi-Fi MAC rotation with an external-connectivity watchdog, optional pinned/spoofed MAC fallback and Cloudflare WARP keep-alive";
    interface = lib.mkOption {
      type = lib.types.str;
      default = "wlan0";
      description = "Wi-Fi interface the watchdog babysits.";
    };
    rotateMac = lib.mkOption {
      type = lib.types.bool;
      default = true;
      description = "Set random cloned MACs on every Wi-Fi connection profile at boot (new identity per connect).";
    };
    pinnedMac = lib.mkOption {
      type = with lib.types; nullOr (strMatching "([0-9a-fA-F]{2}:){5}[0-9a-fA-F]{2}");
      default = null;
      description = "Fallback MAC to clone once random rotations are exhausted (find candidates with spectrum-bypass-discover). null = keep randomizing.";
    };
    retries = lib.mkOption {
      type = lib.types.ints.positive;
      default = 6;
      description = "Rotation attempts per watchdog pass (first half random, second half pinned).";
    };
    intervalSec = lib.mkOption {
      type = lib.types.ints.positive;
      default = 60;
      description = "Watchdog probe interval (seconds).";
    };
    iwdMainConf = lib.mkOption {
      type = lib.types.str;
      default = "/etc/iwd/main.conf";
      description = "Location of the iwd main.conf the prepare script may rewrite (AddressRandomization=network).";
    };
    iwdProfileDir = lib.mkOption {
      type = lib.types.str;
      default = "/var/lib/iwd";
      description = "iwd per-network profile directory the prepare script may rewrite (AddressOverride/AlwaysRandomizeAddress).";
    };
    warpKeepAlive = lib.mkOption {
      type = lib.types.bool;
      default = true;
      description = "Nudge warp-cli into connecting whenever warp-svc is up and the tunnel is down.";
    };
  };

  config = lib.mkIf cfg.enable {
    environment.systemPackages = [
      discover
    ] ++ lib.optional cfg.rotateMac prepare;

    systemd.services.spectrum-bypass = {
      description = "Pause-schedule evader watchdog (MAC rotation + WARP keep-alive)";
      wants = [ "NetworkManager.service" ];
      after = [ "NetworkManager.service" ];
      # NOTE: unit-level option, not inside serviceConfig — a nested `path`
      # is silently dropped and the script then loses awk/nmcli/ping.
      path = with pkgs; [
        coreutils          # date, sleep
        gawk
        gnugrep
        iputils            # ping
        networkmanager     # nmcli
        cloudflare-warp    # warp-cli
        systemd
        util-linuxMinimal  # flock (pass serialization)
      ];
      serviceConfig = {
        Type = "oneshot";
        Environment = [
          "SB_IFACE=${cfg.interface}"
          "SB_RETRIES=${toString cfg.retries}"
          "SB_WARP=${lib.boolToString cfg.warpKeepAlive}"
          "SB_PREP=${prepare}/bin/spectrum-bypass-prepare"
        ] ++ commonEnv;
        # Failure = "still blocked this pass"; the timer re-fires.
        ExecStart = "${watchdog}/bin/spectrum-bypass-watchdog";
      };
    };

    systemd.timers.spectrum-bypass = {
      wantedBy = [ "timers.target" ];
      after = [ "NetworkManager.service" ];
      timerConfig = {
        OnBootSec = "90s";
        OnUnitActiveSec = "${toString cfg.intervalSec}s";
        AccuracySec = "10s";
        Unit = "spectrum-bypass.service";
      };
    };

    systemd.services.spectrum-bypass-prepare = lib.mkIf cfg.rotateMac {
      description = "Set random cloned MACs on every Wi-Fi connection profile";
      wantedBy = [ "multi-user.target" ];
      after = [ "NetworkManager.service" ];
      path = with pkgs; [ coreutils networkmanager gnused ];
      serviceConfig = {
        Type = "oneshot";
        Environment = commonEnv;
        ExecStart = "${prepare}/bin/spectrum-bypass-prepare";
        RemainAfterExit = true;
      };
    };

    # React to carrier loss (~3s) instead of waiting for the next timer
    # tick: NM fires `down` when a pause deauths us, and the dispatcher
    # queues an immediate watchdog pass. Colliding passes are serialized by
    # the in-script flock and skipped. (Careful: calling the watchdog while
    # THE WATCHDOG is rotating would fight itself — hence flock, not a loop.)
    networking.networkmanager.dispatcherScripts = [
      {
        type = "basic";
        source = pkgs.writeShellScript "spectrum-bypass-react" ''
          case "$2" in
            down) ;;
            *) exit 0 ;;
          esac
          # Only react for the watched interface.
          [ "$1" = "${cfg.interface}" ] || exit 0
          set -- \
            --setenv=SB_IFACE=${cfg.interface} \
            --setenv=SB_RETRIES=${toString cfg.retries} \
            --setenv=SB_WARP=${lib.boolToString cfg.warpKeepAlive} \
            --setenv=SB_PREP=${prepare}/bin/spectrum-bypass-prepare \
            --setenv=SB_IWD_MAINCONF=${cfg.iwdMainConf} \
            --setenv=SB_IWD_PROFILEDIR=${cfg.iwdProfileDir}
          ${lib.optionalString (cfg.pinnedMac != null)
            ''set -- "$@" "--setenv=SB_PINNED=${cfg.pinnedMac}"''
          }
          ${pkgs.systemd}/bin/systemd-run --collect --on-active=3s \
            --unit=spectrum-bypass-reaction "$@" \
            ${watchdog}/bin/spectrum-bypass-watchdog
        '';
      }
    ];

    # Keep WARP around: this mirrors modules/cloudflare-warp.nix, and stays a
    # mkDefault so enabling warp elsewhere still wins.
    services.cloudflare-warp.enable = lib.mkDefault cfg.warpKeepAlive;
  };
}

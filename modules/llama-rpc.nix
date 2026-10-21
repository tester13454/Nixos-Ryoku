# modules/llama-rpc.nix — distributed llama.cpp inference: llama-server as an
# RPC *client* against a remote ggml-rpc-server.
#
# WHAT THIS IS FOR
# The operator's workstation has one GPU (AMD Radeon RX 9060 XT, 16GB). A
# second machine on the LAN has another (Intel Arc B-series). Pooling them
# lets a model larger than one card hold run at all. This is *layer* split
# only -- llama.cpp's RPC backend offloads whole layers to the remote device
# and keeps the rest local. There is no tensor parallelism, and over wifi
# the throughput is lower than a single GPU would give. The point is capacity,
# not speed.
#
# WHY A WRAPPER SCRIPT EXISTS (the bug this is built around)
# `llama-server --rpc HOST:PORT` does not degrade gracefully when the remote
# is unreachable. ggml/src/ggml-rpc/ggml-rpc.cpp calls GGML_ABORT("Failed to
# connect to %s") inside rpc_dispatcher::start(), which is reached eagerly
# from ggml_backend_rpc_add_server() while the backend registry is being
# built -- before the model is loaded. GGML_ABORT is a hard abort: the process
# dies, it does not fall back to CPU. So a llama-server started with --rpc
# against a machine that is off simply crash-loops.
#
# Layer placement is also decided once, at model load. Switching to or from
# the remote device therefore requires a *restart*, not a live re-placement.
#
# So the launcher decides the mode once, at startup, and the watcher keeps
# that decision in sync with reality:
#
#   * launcher  probes WIN_IP:47613 and execs llama-server either with
#               --rpc or without it, and records the mode it chose.
#   * watcher   probes the same endpoint on a timer, debounces the result,
#               and restarts llama-server when the debounced truth and the
#               running mode disagree.
#
# The two are reconciled through two files in the state directory:
#   mode         written by the launcher: the mode the running server uses.
#   watch-state  written by the watcher: reachability, debounce streak, and
#                whether the RPC peer has been judged unusable.
#
# DEBOUNCE
# A wifi blip must not cause a restart loop. The watcher requires
# `watchDebounce` consecutive agreeing probes before it believes a state
# change, and it refuses to stack a second restart on top of one it has
# already requested until the server has reached the requested mode (or the
# grace period expires).
#
# GRACEFUL DEGRADATION
# A TCP port that is open does not prove the RPC handshake will succeed: the
# two ends speak RPC protocol 7.0.0, and a version mismatch aborts the
# client ("RPC handshake failed for %s"). If the peer is reachable but
# unusable, the launcher would crash-loop forever. The watcher counts
# consecutive RPC failures in the journal, marks the peer unusable, and the
# launcher then stays local-only instead of looping. The count resets when
# the peer goes away and comes back, so a fixed peer gets a fresh chance.
#
# SECURITY
# ggml-rpc-server has no authentication at all -- upstream says so in
# tools/rpc/README.md ("Never run the RPC server on an open network"). On
# the Nix side nothing inbound is needed for RPC: this machine is the client
# and connects out. The only inbound port opened here is the llama-server
# API/UI port, and only on the LAN interface. The rpc-server's own port is
# firewalled on the *Windows* machine (Plan B), not here.
#
# The launcher runs as the dedicated `llama-rpc` system user. The watcher
# runs as root, because it has to restart a unit; it is a oneshot driven by a
# timer and it holds no credentials. Neither runs as the operator account.

{ config, lib, pkgs, ... }:

let
  cfg = config.myLlamaRpc;

  # Absolute paths in the state directory. StateDirectoryMode is 0775 and the
  # directory is group-owned by `llama-rpc`, so the launcher (running as the
  # llama-rpc user) can write `mode` while the watcher (root) can write
  # `watch-state`. Both files are written to a temporary name and renamed,
  # so a reader never sees a half-written file.
  stateDir = cfg.stateDir;
  modeFile = "${stateDir}/mode";
  watchStateFile = "${stateDir}/watch-state";

  # --- the launcher --------------------------------------------------------
  #
  # Probe -> decide -> exec. `exec` matters: the launcher *is* the service
  # process, so systemd's SIGTERM goes straight to llama-server and the unit
  # state reflects llama-server, not a shell wrapper.
  launcher = pkgs.writeShellScript "llama-rpc-launch" ''
    set -uo pipefail
    export PATH=${lib.makeBinPath [ pkgs.coreutils pkgs.bash ]}:$PATH

    LLAMA_SERVER="${cfg.package}/bin/llama-server"
    MODEL="${cfg.model}"
    HOST="${cfg.host}"
    PORT="${toString cfg.port}"
    RPC_HOST="${cfg.rpcHost}"
    RPC_PORT="${toString cfg.rpcPort}"
    NGL="${cfg.gpuLayers}"
    CTX="${toString cfg.contextSize}"
    VERBOSITY="${toString cfg.verbosity}"
    TENSOR_SPLIT="${if cfg.tensorSplit == null then "" else cfg.tensorSplit}"
    PROBE_TIMEOUT="${toString cfg.probeTimeoutSeconds}"
    MODE_FILE="${modeFile}"
    WATCH_STATE="${watchStateFile}"
    EXTRA_FLAGS=( ${lib.concatMapStringsSep " " (f: lib.escapeShellArg f) cfg.extraFlags} )

    # `blocked` is the watcher's verdict that the peer is reachable but
    # unusable (a protocol/version mismatch, most likely). Absent or
    # unreadable state means "not blocked" -- the launcher then trusts its
    # own probe, which is the behaviour that has to work on a cold boot.
    blocked=0
    if [ -r "$WATCH_STATE" ]; then
      while IFS='=' read -r key value; do
        case "$key" in
          blocked) blocked="$value" ;;
        esac
      done < "$WATCH_STATE"
    fi

    mode=local
    probe_ok=0
    if [ "$blocked" != "1" ]; then
      # bash's /dev/tcp needs no netcat. `timeout` bounds the case where the
      # peer is filtered rather than closed: a refused connection returns
      # immediately, a blackholed one hangs until the timeout.
      #
      # This probe runs while the previous llama-server instance has already
      # been stopped (systemd stops before it starts), so the peer is not
      # busy serving anyone and its accept queue is empty -- the one
      # situation in which a bare TCP connect is a reliable test. See the
      # note on the watcher below for why that distinction matters.
      if timeout "$PROBE_TIMEOUT" bash -c "exec 3<>/dev/tcp/$RPC_HOST/$RPC_PORT" 2>/dev/null; then
        probe_ok=1
      fi
    fi
    if [ "$probe_ok" = "1" ]; then
      mode=rpc
    fi

    # Record the mode BEFORE exec: the watcher compares this against its own
    # debounced observation, and llama-server takes a long time to load a
    # model. Writing it first means the record exists even if llama-server
    # then aborts.
    if printf '%s\n' "$mode" > "$MODE_FILE.tmp" 2>/dev/null; then
      mv -f "$MODE_FILE.tmp" "$MODE_FILE" 2>/dev/null || true
    fi

    args=( -m "$MODEL" -ngl "$NGL" -c "$CTX" -lv "$VERBOSITY" --host "$HOST" --port "$PORT" )
    if [ -n "$TENSOR_SPLIT" ]; then
      args+=( --tensor-split "$TENSOR_SPLIT" )
    fi
    if [ "$mode" = "rpc" ]; then
      args+=( --rpc "$RPC_HOST:$RPC_PORT" )
    fi
    if [ ''${#EXTRA_FLAGS[@]} -gt 0 ]; then
      args+=( ''${EXTRA_FLAGS[@]+"''${EXTRA_FLAGS[@]}"} )
    fi

    echo "llama-rpc: mode=$mode (peer $RPC_HOST:$RPC_PORT blocked=$blocked) model=$MODEL"
    echo "llama-rpc: llama-server ''${args[*]}"

    exec "$LLAMA_SERVER" ''${args[@]+"''${args[@]}"}
  '';

  # --- the watcher ---------------------------------------------------------
  #
  # One-shot, driven by a timer. Each run:
  #   1. takes a raw liveness reading of the peer
  #   2. debounces it (N consecutive agreeing readings)
  #   3. counts RPC failures in the journal and may mark the peer unusable
  #   4. compares the desired mode with the mode the server is running in and
  #      restarts llama-server if they disagree
  #
  # THE RAW READING DEPENDS ON WHICH MODE THE SERVER IS IN. This is not a
  # detail, it is the whole design.
  #
  # ggml-rpc-server listens with a backlog of ONE (transport.cpp:
  # `listen(sockfd, 1)`) and serves exactly one client at a time: its loop
  # is accept() -> serve_client() -> accept(). While llama-server is
  # connected, the peer is inside serve_client() and does NOT accept
  # anything else.
  #
  # So a bare TCP probe of the peer while llama-server holds the connection
  # is not a liveness test, it is a queue-occupancy test. The first probe
  # completes the handshake in the kernel and succeeds; the connection sits
  # in the accept queue; the peer never accepts it, so the queue stays full
  # and every LATER probe has its SYN dropped and times out. A watcher that
  # probes every 15 seconds therefore sees "reachable" once and "gone" for
  # ever after -- and concludes the peer died while it is serving happily.
  # That produces exactly the failure this module was written to avoid: a
  # restart loop, because each restart makes the launcher probe again, find
  # the peer momentarily free, and go back to rpc mode.
  #
  # Hence:
  #   * In LOCAL mode nothing is connected to the peer, its accept queue is
  #     empty, and every probe is accepted and closed cleanly. A TCP connect
  #     IS a reliable reachability test there, and that is how the peer
  #     coming back is detected.
  #   * In RPC mode the peer is busy serving llama-server, so the watcher
  #     does not probe it at all. It reads the client's health instead: if
  #     the peer had died, llama.cpp would have aborted the server
  #     ("Remote RPC server crashed" is a GGML_ABORT, which no C++ catch
  #     can intercept), systemd would have restarted the unit, and the
  #     launcher would have re-probed and recorded local mode. The watcher's
  #     job in that state is only to notice that the server is not coming
  #     back up and force a local-mode start.
  watcher = pkgs.writeShellScript "llama-rpc-watch" ''
    set -uo pipefail
    export PATH=${lib.makeBinPath [ pkgs.coreutils pkgs.bash pkgs.systemd ]}:$PATH

    RPC_HOST="${cfg.rpcHost}"
    RPC_PORT="${toString cfg.rpcPort}"
    PROBE_TIMEOUT="${toString cfg.probeTimeoutSeconds}"
    DEBOUNCE="${toString cfg.watchDebounce}"
    GRACE="${toString cfg.watchRestartGraceSeconds}"
    FAIL_THRESHOLD="${toString cfg.rpcFailureThreshold}"
    UNIT="llama-server.service"

    MODE_FILE="${modeFile}"
    WATCH_STATE="${watchStateFile}"

    observed=unknown
    candidate=unknown
    streak=0
    blocked=0
    rpcfail=0
    pending=
    pending_until=0

    if [ -r "$WATCH_STATE" ]; then
      while IFS='=' read -r key value; do
        case "$key" in
          observed) observed="$value" ;;
          candidate) candidate="$value" ;;
          streak) streak="$value" ;;
          blocked) blocked="$value" ;;
          rpcfail) rpcfail="$value" ;;
          pending) pending="$value" ;;
          pending_until) pending_until="$value" ;;
        esac
      done < "$WATCH_STATE"
    fi

    save_state() {
      {
        printf 'observed=%s\n' "$observed"
        printf 'candidate=%s\n' "$candidate"
        printf 'streak=%s\n' "$streak"
        printf 'blocked=%s\n' "$blocked"
        printf 'rpcfail=%s\n' "$rpcfail"
        printf 'pending=%s\n' "$pending"
        printf 'pending_until=%s\n' "$pending_until"
      } > "$WATCH_STATE.tmp" 2>/dev/null \
        && mv -f "$WATCH_STATE.tmp" "$WATCH_STATE" 2>/dev/null || true
    }

    # What is the server doing right now? This decides how the peer is
    # probed, so it is read before anything else.
    applied=unknown
    if [ -r "$MODE_FILE" ]; then
      read -r applied < "$MODE_FILE" || applied=unknown
    fi

    # 1. raw reading
    raw=local
    if [ "$applied" = "rpc" ]; then
      # The peer is busy serving llama-server: probing it would report a
      # healthy peer as gone (see the note above). Read the client's health
      # instead.
      active_state="$(systemctl show -p ActiveState --value "$UNIT" 2>/dev/null || echo unknown)"
      if [ "$active_state" = "active" ]; then
        raw=rpc
      else
        raw=local
      fi
    else
      # Nothing is connected to the peer: its accept queue is empty and a
      # TCP connect is a reliable reachability test.
      if timeout "$PROBE_TIMEOUT" bash -c "exec 3<>/dev/tcp/$RPC_HOST/$RPC_PORT" 2>/dev/null; then
        raw=rpc
      fi
    fi

    # 2. debounce
    if [ "$raw" = "$candidate" ]; then
      streak=$((streak + 1))
    else
      candidate="$raw"
      streak=1
    fi

    if [ "$streak" -ge "$DEBOUNCE" ]; then
      if [ "$observed" != "$candidate" ]; then
        echo "llama-rpc-watch: peer state changed: $observed -> $candidate"
        observed="$candidate"
        # A peer that just appeared gets a fresh handshake attempt: the
        # previous verdict was about whoever was there before.
        if [ "$candidate" = "rpc" ] && [ "$blocked" = "1" ]; then
          echo "llama-rpc-watch: peer came back; clearing the unusable verdict"
          blocked=0
          rpcfail=0
        fi
      fi
    elif [ "$observed" = "unknown" ]; then
      # First ever run: there is nothing to be consistent with, so take the
      # first reading at face value rather than waiting for the debounce.
      observed="$candidate"
    fi

    # 3. is the peer reachable but unusable?
    #
    # This is the handshake-mismatch case: the port is open, but the two
    # ends speak different RPC protocol versions and the client aborts on
    # every start. Only count a failure while the server is NOT healthy,
    # otherwise a stale error in the journal would be re-counted forever.
    if [ "$observed" = "rpc" ] && [ "$blocked" = "0" ]; then
      active_state="$(systemctl show -p ActiveState --value "$UNIT" 2>/dev/null || echo unknown)"
      if [ "$active_state" = "active" ]; then
        rpcfail=0
      else
        recent="$(journalctl -u "$UNIT" -n 40 --no-pager -o cat 2>/dev/null || true)"
        # A here-string, not a pipe: `grep -q` exits on the first match and
        # would SIGPIPE the writer, turning a real match into a false
        # negative under `set -o pipefail`.
        if grep -qE "RPC handshake failed|RPC server version mismatch|Failed to connect to $RPC_HOST:$RPC_PORT" <<< "$recent"; then
          rpcfail=$((rpcfail + 1))
          echo "llama-rpc-watch: RPC failure $rpcfail/$FAIL_THRESHOLD against $RPC_HOST:$RPC_PORT"
          if [ "$rpcfail" -ge "$FAIL_THRESHOLD" ]; then
            blocked=1
            echo "llama-rpc-watch: peer marked unusable; falling back to local-only"
          fi
        else
          rpcfail=0
        fi
      fi
    fi

    # 4. reconcile with the running server
    desired=local
    if [ "$observed" = "rpc" ] && [ "$blocked" = "0" ]; then
      desired=rpc
    fi

    if [ "$applied" = "unknown" ]; then
      # The launcher has not written a mode yet (the server has not started).
      # Nothing to reconcile against.
      save_state
      exit 0
    fi

    now=$(date +%s)

    if [ "$pending" != "" ]; then
      if [ "$applied" = "$pending" ]; then
        echo "llama-rpc-watch: server reached the requested mode ($pending)"
        pending=
        pending_until=0
      elif [ "$now" -lt "$pending_until" ]; then
        # A restart was requested and the server has not reached the target
        # mode yet (it may still be loading the model). Do not stack another
        # restart on top of it.
        echo "llama-rpc-watch: waiting for mode $pending (server still in $applied)"
        save_state
        exit 0
      else
        echo "llama-rpc-watch: restart did not take effect (wanted $pending, got $applied)"
        pending=
        pending_until=0
      fi
    fi

    if [ "$desired" != "$applied" ]; then
      echo "llama-rpc-watch: mode mismatch: running=$applied desired=$desired; restarting $UNIT"
      pending="$desired"
      pending_until=$((now + GRACE))
      save_state
      systemctl restart "$UNIT" || echo "llama-rpc-watch: restart failed"
      exit 0
    fi

    save_state
  '';

  # --- the model download --------------------------------------------------
  #
  # A oneshot that is skipped when the file is already there. curl -C - makes
  # it resumable, which matters: this is a multi-gigabyte file and a dropped
  # wifi link must not restart the download from zero.
  fetchScript = pkgs.writeShellScript "llama-rpc-fetch" ''
    set -uo pipefail
    export PATH=${lib.makeBinPath [ pkgs.coreutils pkgs.curl ]}:$PATH

    URL="${cfg.modelUrl}"
    DEST="${cfg.model}"
    mkdir -p "$(dirname "$DEST")"
    if [ -s "$DEST" ]; then
      echo "llama-rpc: $DEST already present"
      exit 0
    fi
    echo "llama-rpc: downloading $URL"
    curl -fL --retry 5 --retry-delay 5 -C - -o "$DEST.part" "$URL" || {
      echo "llama-rpc: download failed" >&2
      exit 1
    }
    mv "$DEST.part" "$DEST"
    chmod 0644 "$DEST"
  '';
in
{
  options.myLlamaRpc = {
    enable = lib.mkEnableOption ''
      Distributed llama.cpp: llama-server on this machine, offloading layers to a
      remote ggml-rpc-server when that machine is reachable.
    '';

    package = lib.mkOption {
      type = lib.types.package;
      default = pkgs.llama-cpp-rpc;
      defaultText = lib.literalExpression "pkgs.llama-cpp-rpc (llama.cpp v0.6.0, Vulkan + RPC)";
      description = ''
        llama.cpp build. Must have both the Vulkan backend and the RPC backend
        compiled in: the local GPU is used for the layers kept local, and the
        remote device for the rest.
      '';
    };

    model = lib.mkOption {
      type = lib.types.str;
      default = "${cfg.stateDir}/Qwen3-30B-A3B-Instruct-2507-Q4_K_M.gguf";
      defaultText = lib.literalExpression ''"${cfg.stateDir}/Qwen3-30B-A3B-Instruct-2507-Q4_K_M.gguf"'';
      description = ''
        Path to the GGUF to serve.

        The default is a 30B MoE with 3B active parameters, Q4_K_M (~18.6GB).
        That size is the point: it does not fit in the local card's 16GB on
        its own, so it needs both machines -- while staying fast, because only
        the active experts are computed.
      '';
    };

    modelUrl = lib.mkOption {
      type = lib.types.str;
      default = "https://huggingface.co/unsloth/Qwen3-30B-A3B-Instruct-2507-GGUF/resolve/main/Qwen3-30B-A3B-Instruct-2507-Q4_K_M.gguf";
      description = ''
        Where the GGUF is fetched from. A plain https URL with no query
        string; it is fetched with curl by the llama-rpc-fetch unit, not by
        the Nix builder, so the file is not in the store.
      '';
    };

    host = lib.mkOption {
      type = lib.types.str;
      default = "0.0.0.0";
      description = ''
        Address llama-server binds to. 0.0.0.0 serves the LAN; use the LAN
        address of this machine to bind to it exclusively, or 127.0.0.1 to
        keep the API private.
      '';
    };

    port = lib.mkOption {
      type = lib.types.port;
      default = 38417;
      description = "Port for the llama-server API and web UI.";
    };

    rpcHost = lib.mkOption {
      type = lib.types.str;
      default = "192.168.1.108";
      description = ''
        Address of the machine running ggml-rpc-server. Reachable or not, the
        launcher decides at startup which mode to use.
      '';
    };

    rpcPort = lib.mkOption {
      type = lib.types.port;
      default = 47613;
      description = "Port the remote ggml-rpc-server listens on.";
    };

    contextSize = lib.mkOption {
      type = lib.types.int;
      default = 32768;
      description = "Context size (-c).";
    };

    verbosity = lib.mkOption {
      type = lib.types.int;
      default = 5;
      description = ''
        llama-server log verbosity (-lv).

        5 (DEBUG) is deliberate, not cosmetic. llama.cpp routes the
        model-loading messages through ggml's logger, and common.cpp sets
        that logger's level to GGML_LOG_LEVEL_ERROR unless the verbosity
        reaches LOG_LEVEL_DEBUG (5). At the default verbosity of 3 the
        lines "offloading N repeating layers to GPU" and the per-device
        "model buffer size" report are suppressed entirely -- and those are
        exactly the lines that say which device each layer went to. Since
        confirming from the log that the *remote* GPU is carrying part of
        the model is the whole point of this setup, the service runs at
        level 5 and the split is visible.
      '';
    };

    gpuLayers = lib.mkOption {
      type = lib.types.str;
      default = "99";
      description = ''
        Layers to offload (-ngl). 99 means "all of them, wherever they fit".
        llama.cpp splits layers between the local and remote devices
        automatically.
      '';
    };

    tensorSplit = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      description = ''
        Value for --tensor-split, e.g. "1,1" to weight the two devices
        equally. Null leaves the default (llama.cpp splits by free memory).
      '';
    };

    extraFlags = lib.mkOption {
      type = lib.types.listOf lib.types.str;
      default = [ ];
      description = ''
        Extra flags appended to the llama-server command line. Useful for
        --jinja, --api-key, --parallel and friends.
      '';
    };

    probeTimeoutSeconds = lib.mkOption {
      type = lib.types.int;
      default = 2;
      description = ''
        How long to wait for the peer to answer a TCP connect. A closed port
        is refused immediately; a filtered one is blackholed until this
        expires, so keep it short.
      '';
    };

    watchIntervalSeconds = lib.mkOption {
      type = lib.types.int;
      default = 15;
      description = "How often the watcher probes the peer.";
    };

    watchDebounce = lib.mkOption {
      type = lib.types.int;
      default = 2;
      description = ''
        Consecutive agreeing probes required before a state change is
        believed. Two at the default interval means a change is acted on
        after ~30 seconds, and a single dropped probe is ignored.
      '';
    };

    watchRestartGraceSeconds = lib.mkOption {
      type = lib.types.int;
      default = 180;
      description = ''
        How long after requesting a restart the watcher waits before it
        considers the restart failed and tries again. Has to cover the time
        llama-server needs to load the model.
      '';
    };

    rpcFailureThreshold = lib.mkOption {
      type = lib.types.int;
      default = 3;
      description = ''
        Consecutive RPC failures against the peer before it is marked unusable
        and the server falls back to local-only. This is the escape hatch for
        a reachable peer running an incompatible llama.cpp version: the
        handshake fails, the client aborts, and without this the unit would
        crash-loop forever.
      '';
    };

    openFirewall = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = ''
        Open the llama-server port in the firewall. Off by default: opening a
        port is a per-host decision, and this module is shared by every host
        in the flake.
      '';
    };

    firewallInterface = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      description = ''
        Network interface the llama-server port is opened on. Null opens it on
        every interface, which is not what anyone wants; name the interface
        that faces the LAN. This machine is on wifi, so that is the wireless
        interface.
      '';
    };

    stateDir = lib.mkOption {
      type = lib.types.path;
      default = "/var/lib/llama-rpc";
      defaultText = lib.literalExpression "\"/var/lib/llama-rpc\"";
      description = "Runtime state: the recorded mode, the watcher's state, and the model.";
    };
  };

  config = lib.mkIf cfg.enable {
    # --- the dedicated user ------------------------------------------------
    #
    # A system user, in the video and render groups so it can open
    # /dev/dri/renderD128, and in its own group so it can write the state
    # directory (which is group-owned by that group, mode 0775).
    users.groups.llama-rpc = { };
    users.users.llama-rpc = {
      isSystemUser = true;
      group = "llama-rpc";
      description = "llama.cpp llama-server (distributed inference)";
    };

    # --- the firewall ------------------------------------------------------
    #
    # Only the API/UI port is opened, and only on the LAN interface. Nothing
    # inbound is needed for the RPC channel: this machine connects out to the
    # peer's rpc-server.
    networking.firewall.allowedTCPPorts = lib.mkIf
      (cfg.openFirewall && cfg.firewallInterface == null) [ cfg.port ];

    networking.firewall.interfaces = lib.mkIf
      (cfg.openFirewall && cfg.firewallInterface != null) {
        ${cfg.firewallInterface}.allowedTCPPorts = [ cfg.port ];
      };

    # --- model download ----------------------------------------------------
    systemd.services.llama-rpc-fetch = {
      description = "Fetch the GGUF for the distributed llama-server";
      wantedBy = [ "multi-user.target" ];
      after = [ "network-online.target" ];
      wants = [ "network-online.target" ];
      serviceConfig = {
        Type = "oneshot";
        RemainAfterExit = true;
        ExecStart = fetchScript;
        StateDirectory = "llama-rpc";
        # 0775, group-owned by llama-rpc: the launcher (running as the
        # llama-rpc user) has to write the mode file into this directory.
        StateDirectoryMode = "0775";
        User = "root";
        Group = "llama-rpc";
        NoNewPrivileges = true;
        PrivateTmp = true;
        ProtectSystem = "strict";
        ProtectHome = true;
      };
    };

    # --- the server --------------------------------------------------------
    systemd.services.llama-server = {
      description = "llama.cpp llama-server (local + remote RPC offload)";
      wantedBy = [ "multi-user.target" ];
      after = [ "llama-rpc-fetch.service" ];
      wants = [ "llama-rpc-fetch.service" ];
      # A crash loop must not trip systemd's start-rate limiter before the
      # watcher has had time to notice and fall back to local-only.
      startLimitIntervalSec = 60;
      startLimitBurst = 20;
      serviceConfig = {
        Type = "simple";
        ExecStart = launcher;
        Restart = "always";
        RestartSec = 5;
        User = "llama-rpc";
        Group = "llama-rpc";
        SupplementaryGroups = [ "video" "render" ];
        # The system user has no home directory of its own; give it the state
        # directory so anything that wants a cache path finds a writable one
        # instead of failing.
        Environment = "HOME=${cfg.stateDir}";
        # Vulkan needs the render node.
        DeviceAllow = "/dev/dri/renderD128 rw";
        ReadWritePaths = [ cfg.stateDir ];
        NoNewPrivileges = true;
        PrivateTmp = true;
        ProtectSystem = "strict";
        ProtectHome = true;
      };
    };

    # --- the watcher -------------------------------------------------------
    systemd.services.llama-rpc-watch = {
      description = "Watch the RPC peer and restart llama-server when its mode must change";
      wantedBy = [ "multi-user.target" ];
      # After the server, so the state directory and the mode file exist by
      # the time the first probe runs.
      after = [ "llama-server.service" "llama-rpc-fetch.service" ];
      wants = [ "llama-server.service" ];
      serviceConfig = {
        Type = "oneshot";
        ExecStart = watcher;
        ReadWritePaths = [ cfg.stateDir ];
        NoNewPrivileges = true;
        PrivateTmp = true;
        ProtectSystem = "strict";
        ProtectHome = true;
        # The probe needs INET; the journal and systemctl need the local
        # socket.
        RestrictAddressFamilies = [ "AF_INET" "AF_INET6" "AF_UNIX" ];
      };
    };

    systemd.timers.llama-rpc-watch = {
      description = "Poll the RPC peer every ${toString cfg.watchIntervalSeconds}s";
      wantedBy = [ "timers.target" ];
      timerConfig = {
        OnBootSec = "30s";
        OnUnitActiveSec = "${toString cfg.watchIntervalSeconds}s";
        AccuracySec = "2s";
        # Spread the runs out a little so they do not all land on the same
        # second as every other timer on the machine.
        RandomizedDelaySec = "3s";
      };
    };

    # Put llama-server and ggml-rpc-server on PATH: the units reference the
    # store paths directly, but an operator comparing behaviour by hand
    # wants the same binaries.
    environment.systemPackages = [ cfg.package ];
  };
}

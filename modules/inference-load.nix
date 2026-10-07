# Package inference — load detection.
#
# Three signals, because each one alone is misleading:
#
#   * Ollama /api/ps  -- what is actually resident. Authoritative for "is a
#     model loaded", useless for "is it busy".
#   * GPU busy percent -- how hard the device is working right now. A single
#     sample is noisy; a decode loop and an idle-but-loaded model look alike
#     over one frame.
#   * loadavg          -- runnable/uninterruptible tasks. This is CPU pressure,
#     and it is the signal that actually predicts "the next request will feel
#     slow", because the failure mode here is CPU offload, not VRAM.
#
# Why not Laya: the original plan used the decision model as a load signal. That
# was wrong twice over. It adds a model call to a hot path to learn something
# three free counters already know, and a busy classifier looks exactly like a
# busy classifier whether or not the machine is loaded.
#
# On hysteresis: the naive version of this flips state on a single sample, and
# then flaps. At the boundary the platform would advertise "busy" and "idle" on
# alternate requests, which is worse than either answer being consistently
# wrong. So entering the busy state needs a higher bar and more evidence than
# leaving it, and both need consecutive agreeing samples.

{ config, lib, pkgs, ... }:

let
  cfg = config.myInference.loadDetect;

  script = pkgs.writeShellScript "inference-load" ''
    set -uo pipefail
    export PATH=${lib.makeBinPath [ pkgs.coreutils pkgs.gnugrep ]}:$PATH

    OLLAMA_URL="${toString cfg.ollamaUrl}"
    verdict_file="${toString cfg.verdictFile}"

    # --- signals ---------------------------------------------------------
    ollama_busy_models() {
      # /api/ps lists loaded models and, on 0.34, their processor split. A model
      # split across CPU and GPU means Ollama ran out of VRAM, which is the
      # state we most want to warn about.
      curl -sf -m 2 "''${OLLAMA_URL}/api/ps" 2>/dev/null
    }
    resident_count() {
      ollama_busy_models | grep -c '"name"' || true
    }
    cpu_offloaded() {
      ollama_busy_models | grep -qiE '"(size_vram)"[[:space:]]*:[[:space:]]*0' && echo 1 || echo 0
    }
    gpu_busy() {
      local d
      for d in /sys/class/drm/card*/device; do
        [ -r "$d/gpu_busy_percent" ] && { cat "$d/gpu_busy_percent"; return; }
      done
      echo -1
    }
    load1() { cut -d' ' -f1 /proc/loadavg; }

    # --- hysteresis ------------------------------------------------------
    # Declaring busy takes ''${enterSamples} consecutive readings at or above the
    # high mark; clearing it takes ''${clearSamples} at or below the low mark. The
    # gap between the two thresholds is the whole point: a value in between is
    # not evidence of anything either way.
    enter_samples="${toString cfg.enterSamples}"
    clear_samples="${toString cfg.clearSamples}"
    gpu_high="${toString cfg.gpuBusyHigh}"
    gpu_low="${toString cfg.gpuBusyLow}"
    load_high="${toString cfg.loadHigh}"
    load_low="${toString cfg.loadLow}"
    state_file="${cfg.stateFile}"

    # BOTH the verdict and the streak must survive between invocations.
    # Persisting only the verdict looks like it works -- detection is correct and
    # the numbers are right -- but with samples(1) < enter_samples(3) the streak
    # can never reach its threshold inside a single run, so "busy" is
    # unreachable forever. That is exactly the bug this shape avoids.
    busy=0
    streak=0
    if [ -r "$state_file" ]; then
      read -r busy < "$state_file" || busy=0
      streak="$(sed -n 2p "$state_file")"
      case "$streak" in *[!0-9]*|"") streak=0 ;; esac
    fi

    emit() {
      local line
      line=$(printf '{"busy":%s,"models_resident":%s,"gpu_busy":%s,"load1":%s,"cpu_offloaded":%s}' \
        "$busy" "$1" "$2" "$3" "$4")
      printf '%s\n' "$line"
      # Also publish the verdict to a file. The JSON on stdout is useful to a
      # human running this by hand, but nothing reads stdout from a systemd
      # oneshot -- the gate needs a durable handle it can stat for staleness.
      printf '%s\n' "$line" > "''${verdict_file}.tmp" 2>/dev/null \
        && mv -f "''${verdict_file}.tmp" "''$verdict_file" 2>/dev/null \
        || echo "inference-load: cannot publish ''$verdict_file" >&2
    }

    for _ in $(seq 1 "${toString cfg.samples}"); do
      read -r models gpu load off < <(
        printf '%s %s %s %s\n' "$(resident_count)" "$(gpu_busy)" "$(load1)" "$(cpu_offloaded)"
      )
      [ -z "$gpu" ] && gpu=-1
      [ -z "$load" ] && load=0

      # "Hot" means any one of: device busy, CPU oversubscribed, or a model
      # spilling to CPU. OR rather than AND, because each alone is sufficient to
      # make the next request slow.
      hot=0
      if [ "$gpu" -ge 0 ] && [ "$gpu" -ge "$gpu_high" ]; then hot=1; fi
      if awk -v l="$load" -v h="$load_high" 'BEGIN{exit !(l>=h)}'; then hot=1; fi
      if [ "$off" = "1" ]; then hot=1; fi

      if [ "$hot" = "1" ]; then
        if [ "$busy" = "1" ]; then streak=0; else streak=$((streak+1)); fi
        if [ "$streak" -ge "$enter_samples" ]; then busy=1; fi
      else
        # Clearing requires the *low* mark, not merely the absence of the high
        # one, so a machine oscillating around the threshold does not flap.
        cool=0
        if [ "$gpu" -ge 0 ] && [ "$gpu" -le "$gpu_low" ]; then cool=1; fi
        if awk -v l="$load" -v h="$load_low" 'BEGIN{exit !(l<=h)}'; then cool=1; fi
        if [ "$busy" = "1" ]; then
          if [ "$cool" = "1" ]; then streak=$((streak+1)); else streak=0; fi
          if [ "$streak" -ge "$clear_samples" ]; then busy=0; streak=0; fi
        else
          streak=0
        fi
      fi
    done

    # Fail loudly if the state cannot be persisted. Without this check the
    # script reports a plausible verdict forever while the streak resets on
    # every run, so "busy" is unreachable and nothing looks broken -- which is
    # exactly what happens when it is invoked by hand as a non-root user.
    mkdir -p "$(dirname "$state_file")"
    if ! printf '%s\n%s\n' "$busy" "$streak" > "$state_file" 2>/dev/null; then
      echo "inference-load: cannot write $state_file; the hysteresis state would" >&2
      echo "  be lost between runs and 'busy' could never latch." >&2
      exit 1
    fi
    emit "$(resident_count)" "$(gpu_busy)" "$(load1)" "$(cpu_offloaded)"
  '';
in
{
  options.myInference.loadDetect = {
    enable = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = "Publish an inference load verdict with hysteresis.";
    };

    samples = lib.mkOption {
      type = lib.types.int;
      default = 1;
      description = "Readings taken per invocation. More smooths, at the cost of latency.";
    };

    enterSamples = lib.mkOption {
      type = lib.types.int;
      default = 3;
      description = "Consecutive hot readings required to declare busy.";
    };

    clearSamples = lib.mkOption {
      type = lib.types.int;
      default = 5;
      description = ''
        Consecutive cool readings required to declare idle. Higher than
        enterSamples on purpose: it is worse to keep telling a user the machine
        is busy when it has settled than to briefly say "idle" while it is not.
      '';
    };

    gpuBusyHigh = lib.mkOption {
      type = lib.types.int;
      default = 60;
      description = "gpu_busy_percent at or above which the device counts as hot.";
    };

    gpuBusyLow = lib.mkOption {
      type = lib.types.int;
      default = 25;
      description = "gpu_busy_percent at or below which the device counts as cool.";
    };

    loadHigh = lib.mkOption {
      type = lib.types.float;
      default = 1.5;
      description = "1-minute loadavg at or above which the CPU counts as hot.";
    };

    loadLow = lib.mkOption {
      type = lib.types.float;
      default = 0.7;
      description = "1-minute loadavg at or below which the CPU counts as cool.";
    };

    ollamaUrl = lib.mkOption {
      type = lib.types.str;
      default = "http://127.0.0.1:11434";
      defaultText = lib.literalExpression ''"http://127.0.0.1:11434"'';
      description = ''
        Ollama API base URL, queried for /api/ps. Deliberately its own option
        rather than read from the environment: builtins.getEnv is evaluated when
        the system is *built*, so it would capture whatever the build
        environment happened to hold and silently ignore the running config.
        Keep it in step with PLATFORM_MODEL_URL.
      '';
    };

    stateFile = lib.mkOption {
      type = lib.types.path;
      default = "/var/lib/inference-load/state";
      defaultText = lib.literalExpression "\"/var/lib/inference-load/state\"";
      description = "Carries the busy verdict between invocations, which is where the hysteresis lives.";
    };

    verdictFile = lib.mkOption {
      type = lib.types.path;
      default = "/var/lib/inference-load/verdict.json";
      defaultText = lib.literalExpression "\"/var/lib/inference-load/verdict.json\"";
      description = ''
        Published verdict the quiet-hours gate reads. The gate also stats this
        file, so a detector that stops running ages out and the window closes
        rather than latching open forever.
      '';
    };

    intervalSeconds = lib.mkOption {
      type = lib.types.int;
      default = 60;
      description = "How often to re-measure. Also bounds how long a stale verdict can go unnoticed.";
    };
  };

  config = lib.mkIf (cfg.enable && config.myInference.enable) {
    systemd.services.inference-load-detect = {
      description = "Report inference load (hysteresis across invocations)";
      wantedBy = [ "multi-user.target" ];
      after = [ "ollama.service" ];
      serviceConfig = {
        Type = "oneshot";
        ExecStart = script;
        StateDirectory = "inference-load";
        # The directory, not the file: ReadWritePaths is resolved while the mount
        # namespace is being set up, and at that point the state file does not
        # exist yet, so whitelisting the file fails with 226/NAMESPACE. The
        # directory is created by StateDirectory first.
        ReadWritePaths = [ "/var/lib/inference-load" ];
      };
    };

    # A oneshot with RemainAfterExit measured the load exactly once at boot and
    # then never again, which is not a load signal. It has to re-read on a timer
    # for the hysteresis to track anything; the gate reads the published verdict.
    systemd.timers.inference-load-detect = {
      description = "Re-measure inference load for the quiet-hours gate";
      wantedBy = [ "timers.target" ];
      timerConfig = {
        OnBootSec = "2min";
        OnUnitActiveSec = lib.mkDefault "${toString cfg.intervalSeconds}s";
        AccuracySec = "10s";
      };
    };
  };
}

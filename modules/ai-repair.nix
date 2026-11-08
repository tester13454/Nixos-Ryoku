# ai-repair — the AI-assisted update repair stack.
#
# When `nixified update` or `nixified switch` fails, the failure log is
# captured to ~/.local/state/nixified/failed-updates/ and the user is
# offered an AI repair agent. The agent (default: omp running local
# Saluki via Ollama; opencode fallback) works on a SHADOW COPY (a git
# worktree), is sandboxed by a strict permission profile — headless + yolo
# with hard denies on sudo/activation/push and on eval/computer/browser —
# and is judged by an orchestrator-verified harness (build toplevel, pin
# checks, diff guards) before anything is merged. Read-only subagents
# (needle-scout: deterministic CLI router; gemma-scout: local
# gemma4:e2b) and web search are available and encouraged. The only root
# step is the final human-approved switch. See docs/REPAIR.md,
# agent/AGENTS.md and agent/subagents.md.
#
# OmniRoute (optional provider layer): a self-hostable AI gateway sitting
# on loopback, giving the repair agent multi-provider routing, free-model
# pooling, and failover. Its UPSTREAM provider keys live in
# /etc/secrets/omniroute.env (root-only — provisioned like every secret,
# see secrets/omniroute.env.example). Without it, the repair agent uses
# the local Ollama model directly.
{
  config,
  lib,
  pkgs,
  ...
}:
{
  config = lib.mkIf config.my.features.aiRepair {
    # The orchestrator + its env wiring. opencode is the fallback agent
    # harness; omp (oh-my-pi) is the default headless runner — installed
    # here so the repair flow never depends on a home-level install.
    environment.systemPackages = [ pkgs.nix-repair pkgs.omp ];
    environment.variables = {
      # Failure capture + repair offer are on for this host.
      NIXIFIED_REPAIR = lib.mkDefault "1";
      # The repair agent's model: flash-class (fast, cheap) but a proven
      # agentic coder on this repository. Override per host or at runtime.
      # Local Saluki (ConwayResearch/Underdog-Saluki-27B-1.0) via Ollama:
      # strong tool-calling in ~8 GB, runs fully offline. Pulled by the
      # preflight.salukiModel unit; subagents: needle (deterministic CLI
      # router) and gemma4:e2b for trivial summarisation.
      NIXIFIED_REPAIR_MODEL = lib.mkDefault "ollama/saluki";
    } // lib.optionalAttrs config.my.features.aiRepairOmniroute {
      # Provider layer: point the repair agent at the local gateway.
      OMNIROUTE_URL = lib.mkDefault "http://127.0.0.1:20128/v1";
    };

    # The gateway itself: loopback-only podman container (same pattern as
    # the cobalt module), version-pinned — a mutable :latest would make
    # repairs non-reproducible. Upstream keys via the root-only env file.
    # Until that file is provisioned, the container is SKIPPED (clean
    # condition, not a failed unit — the repair agent falls back to
    # opencode's own auth meanwhile).
    virtualisation.oci-containers = lib.mkIf config.my.features.aiRepairOmniroute {
      backend = "podman";
      containers.omniroute = {
        # Docker Hub is the canonical, current channel (GHCR stalled at 3.8.33);
        # pinned, not :latest, so repairs stay reproducible. Fully-qualified —
        # podman on NixOS has no unqualified-search registry configured.
        image = "docker.io/diegosouzapw/omniroute:3.8.52";
        ports = [
          "127.0.0.1:20128:20128" # dashboard + /v1 proxy (unified entry)
          "127.0.0.1:20129:20129" # API port (server-to-server)
          "127.0.0.1:20132:20132" # Live WebSocket — realtime dashboard "sync"
        ];
        # Named volume: dashboard-configured providers, keys added via the GUI,
        # quota state and analytics survive container recreation.
        volumes = [ "omniroute-data:/app/data" ];
        environment = {
          # Above the image's 1024 default so the repair agent's /v1/responses
          # bodies don't abort the V8 heap; modest enough for a 15 GiB host.
          OMNIROUTE_MEMORY_MB = "4096";
          # The realtime dashboard WebSocket (LiveWS) binds 127.0.0.1 by
          # default, which is unreachable via a published container port —
          # the dashboard then shows "sync off". Bind all interfaces INSIDE
          # the container; the host publish below stays loopback-only.
          LIVE_WS_HOST = "0.0.0.0";
          # Browser origins allowed to open the live WS (loopback dashboard).
          LIVE_WS_ALLOWED_ORIGINS = "http://127.0.0.1:20128,http://localhost:20128";
        };
        environmentFiles = [
          "/etc/secrets/omniroute.env"
        ];
        extraOptions = [
          "--pull=missing"
        ];
      };
    };
    systemd.services.podman-omniroute = lib.mkIf config.my.features.aiRepairOmniroute {
      unitConfig.ConditionPathExists = "/etc/secrets/omniroute.env";
    };
  };
}

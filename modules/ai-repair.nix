# ai-repair — the AI-assisted update repair stack.
#
# When `nixified update` or `nixified switch` fails, the failure log is
# captured to ~/.local/state/nixified/failed-updates/ and the user is
# offered an AI repair agent. The agent (opencode) works on a SHADOW COPY
# (a git worktree), is sandboxed by a strict permission profile (sudo and
# every activation command denied — deny rules hold under --auto), and is
# judged by an orchestrator-verified harness (build toplevel, pin checks,
# diff guards) before anything is merged. The only root step is the final
# human-approved switch. See docs/REPAIR.md and agent/AGENTS.md.
#
# OmniRoute (optional provider layer): a self-hostable AI gateway sitting
# on loopback, giving the repair agent multi-provider routing, free-model
# pooling, and failover. Its UPSTREAM provider keys live in
# /etc/secrets/omniroute.env (root-only — provisioned like every secret,
# see secrets/omniroute.env.example). Without it, the repair agent uses
# opencode's own auth.
{
  config,
  lib,
  pkgs,
  ...
}:
{
  config = lib.mkIf config.my.features.aiRepair {
    # The orchestrator + its env wiring. opencode comes from home.packages.
    environment.systemPackages = [ pkgs.nix-repair ];
    environment.variables = {
      # Failure capture + repair offer are on for this host.
      NIXIFIED_REPAIR = lib.mkDefault "1";
      # The repair agent's model: flash-class (fast, cheap) but a proven
      # agentic coder on this repository. Override per host or at runtime.
      NIXIFIED_REPAIR_MODEL = lib.mkDefault "opencode/glm-5.3-flash-free";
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
        image = "ghcr.io/diegosouzapw/omniroute:3.8.33";
        ports = [ "127.0.0.1:20128:20128" ];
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

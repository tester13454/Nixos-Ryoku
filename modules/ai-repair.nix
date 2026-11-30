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
# Models: the agent talks to a local Ollama daemon (saluki by default);
# opencode's own auth is the fallback harness. No gateway in between.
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
    };
  };
}

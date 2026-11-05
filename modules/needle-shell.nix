# modules/needle-shell.nix — needle_shell: offline natural-language -> CLI.
#
# A lightweight, deterministic NL -> real-CLI layer (locate, search, view,
# listdir, sysops, print, vram, content Q&A). Replaces the heavier
# opencode-based agentic repair agent for day-to-day shell tasks: no LLM,
# no network, no API key. The safety/revert/snapshot machinery from the
# original needle_shell is retained for config changes.
#
# TOGGLE
#   my.features.needleShell = true in hosts/<name>.nix.
{
  config,
  lib,
  pkgs,
  ...
}:
{
  options.my.needleShell = {
    enable = lib.mkEnableOption "needle_shell: offline natural-language to CLI command layer";
  };

  config = lib.mkIf (config.my.features.needleShell or false) {
    environment.systemPackages = [ pkgs.needle-shell ];
  };
}

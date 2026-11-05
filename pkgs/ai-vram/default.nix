# ai-vram — VRAM / resident-model management CLI for the local inference stack.
#
# Subcommands:
#   ai-vram status              VRAM used/total/free (MiB) + resident models
#   ai-vram list                resident models on the local backend
#   ai-vram unload <model>...  unload specific resident model(s)
#   ai-vram clear               unload every resident model (manual VRAM release)
#   ai-vram evict [--if-full N] evict the oldest non-used resident model;
#                              --if-full N only evicts while free VRAM < N MiB
#
# The automatic half lives in modules/ai-vram.nix: a timer-driven guard runs
# `ai-vram evict --if-full <minFreeMiB>` so that when the card fills up the
# oldest non-used model is kicked out before a new load lands.
{
  lib,
  pkgs,
  writeShellApplication,
  python3,
  ollama ? pkgs.ollama,
}:

writeShellApplication {
  name = "ai-vram";

  runtimeInputs = [
    python3
    ollama
  ];

  text = ''
    exec ${python3}/bin/python3 ${./ai_vram.py} "$@"
  '';

  meta = with lib; {
    description = "VRAM and resident-model management for the local AI inference stack";
    license = licenses.mit;
    platforms = platforms.linux;
    maintainers = [ ];
    mainProgram = "ai-vram";
  };
}

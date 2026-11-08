# modules/ai-vram.nix — VRAM-aware model management for the local inference stack.
#
# WHY THIS EXISTS
# The inference stack already had two unload paths: Ollama's keep_alive-driven
# residency and the llama-rpc idle timer. Neither was proactive about the
# failure mode that matters: the card fills up, the next load lands on top of
# it, and Ollama silently degrades to CPU offload (or the llama-server load
# fails outright). The operator asked for the missing middle layer: when VRAM is
# full, kick the oldest non-used model out before the new load lands.
#
# WHAT THIS DOES
#   * installs the `ai-vram` CLI (pkgs/ai-vram) for manual VRAM management:
#     status / list / unload / clear / evict
#   * when `my.aiVram.autoEvict` is on, runs a timer-driven guard that calls
#     `ai-vram evict --if-full <minFreeMiB>` — i.e. "evict the oldest non-used
#     resident model whenever free VRAM drops below the configured floor".
#     In guard mode evict also cascades to the big VRAM holders (the
#     llama-rpc model server, then breeze-tts) while the floor is unmet, so
#     the single shared GPU always keeps compositor headroom: when the card
#     runs full, amdgpu logs "Not enough memory for command submission", the
#     GL context resets, and Hyprland aborts the session (2026-11-04 crash
#     loop). Both services are request-activated, so the next request
#     simply reloads them.
#
# TOGGLE
#   my.features.aiVram = true in hosts/<name>.nix — the module (CLI + guard).
#   my.aiVram.autoEvict = false to keep eviction manual-only (the CLI still
#   works; the guard simply stops running).

{
  config,
  lib,
  pkgs,
  ...
}:

let
  cfg = config.my.aiVram;
in
{
  options.my.aiVram = {
    enable = lib.mkEnableOption "VRAM-aware model management: ai-vram CLI plus automatic LRU eviction when the card is full";

    autoEvict = lib.mkOption {
      type = lib.types.bool;
      default = true;
      description = "Run the timer-driven VRAM guard that evicts the oldest resident model when free VRAM is low.";
    };

    minFreeMiB = lib.mkOption {
      type = lib.types.int;
      # 4 GiB on the 16 GiB shared card: enough headroom for the compositor and
      # ordinary apps to allocate between guard runs (the guard checks every
      # minute) without amdgpu hitting "Not enough memory for command
      # submission" and resetting the GL context under Hyprland.
      default = 4096;
      description = "Free VRAM (MiB) that must remain before a new model load is left alone. Below this the guard evicts the oldest non-used resident model, then stops the llama-rpc server / breeze-tts while the floor is still unmet.";
    };
  };

  config = lib.mkIf cfg.enable {
    environment.systemPackages = [ pkgs.ai-vram ];

    systemd.services.ai-vram-evict = lib.mkIf cfg.autoEvict {
      description = "Evict the oldest resident model when free VRAM is low";
      serviceConfig = {
        Type = "oneshot";
        ExecStart = "${pkgs.ai-vram}/bin/ai-vram evict --if-full ${toString cfg.minFreeMiB}";
        NoNewPrivileges = true;
        PrivateTmp = true;
        ProtectSystem = "strict";
        ProtectHome = true;
        RestrictAddressFamilies = [ "AF_INET" "AF_INET6" "AF_UNIX" ];
      };
    };

    systemd.timers.ai-vram-evict = lib.mkIf cfg.autoEvict {
      description = "Check VRAM headroom and evict the oldest resident model when full";
      wantedBy = [ "timers.target" ];
      timerConfig = {
        OnBootSec = "2min";
        OnUnitActiveSec = "1min";
        AccuracySec = "30s";
      };
    };
  };
}

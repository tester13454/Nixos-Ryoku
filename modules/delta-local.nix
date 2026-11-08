# delta-local — the local, truth-first browser study assistant.
#
# WHAT THIS IS
#   The extension itself lives in its own checkout (the source of truth) and
#   is vendored into pkgs/delta-local/extension/ by pkgs/delta-local/sync.sh.
#   This module owns the options, the assertions and the brain configuration;
#   home.nix installs the package + the unpacked extension.
#
# THE BRAIN
#   The extension never asks the model for the correct answer. The model may
#   only label complexity, write a realistic WRONG answer for a planned miss,
#   and teach through the Learn button. Default endpoint is the local
#   OmniRoute gateway (http://127.0.0.1:20128/v1) with the gemma4 family:
#   gemma4:e2b for the tiny classifier, gemma4:e4b for the reasoner.
#
# THE SOLVER (v0.5)
#   DeltaMath withholds the correct answer until a problem instance is
#   finished. The solver is a loopback-only SymPy service (run as a systemd
#   user service) that computes the answer with exact math — no model, no
#   network — and a trust flywheel compares each computed answer against the
#   platform's own released answer when the instance finishes; a skill that
#   disagrees twice is banned from tier-2 display. The embedded exact-rational
#   fallback keeps plain arithmetic working even with the service off.
#
# TOGGLE
#   my.features.deltaLocal = true in hosts/<name>.nix — the extension.
#   my.features.deltaLocalSolver = true — the loopback solver service.
{ config, lib, pkgs, ... }:

let
  cfg = config.my.deltaLocal;

  # the solver package with the bundled brain baked in (env on the wrapper)
  solverPackage =
    if cfg.solver.brain.enable then
      cfg.solver.package.overrideAttrs (_: {
        brainModel = cfg.solver.brain.model;
        brainName = cfg.solver.brain.name;
        brainPort = cfg.solver.brain.port;
        brainCtx = cfg.solver.brain.ctxSize;
        brainThreads = cfg.solver.brain.threads;
        brainGpuLayers = cfg.solver.brain.gpuLayers;
        brainTools = if cfg.solver.brain.tools then "1" else "0";
        llamaServer = "${cfg.solver.brain.llamaCpp}/bin/llama-server";
      })
    else
      cfg.solver.package;
in
{
  options.my.deltaLocal = {
    enable = lib.mkEnableOption "the delta-local browser extension (local truth-first study assistant)";

    brain = {
      provider = lib.mkOption {
        type = lib.types.enum [ "omni" "ollama" "custom" ];
        default = "ollama";
        description = "Which local model endpoint the extension talks to. omni = the OmniRoute gateway, ollama = a local Ollama daemon, custom = anything OpenAI-compatible.";
      };

      baseUrl = lib.mkOption {
        type = lib.types.str;
        default = "http://127.0.0.1:11434/v1";
        description = "OpenAI-compatible base URL of the local model endpoint.";
      };

      reasonerModel = lib.mkOption {
        type = lib.types.str;
        default = "gemma4:e4b";
        description = "Model used for the wrong-answer and Learn roles.";
      };

      classifierModel = lib.mkOption {
        type = lib.types.str;
        default = "gemma4:e2b";
        description = "Small model used only to label complexity.";
      };
    };

    solver = {
      enable = lib.mkEnableOption "the delta-local solver: a loopback-only SymPy user service that computes exact answers (no model) for problems the platform has not released yet";

      port = lib.mkOption {
        type = lib.types.port;
        default = 20130;
        description = "Loopback port the solver service listens on (127.0.0.1 only).";
      };

      package = lib.mkOption {
        type = lib.types.package;
        default = pkgs.delta-local-solver;
        defaultText = lib.literalExpression "pkgs.delta-local-solver";
        description = "The solver server package (python + sympy; the script is vendored beside the extension).";
      };

      # v0.7.9: the BUNDLED brain — inference inside the solver itself, so the
      # extension's model tier does not depend on the separate inference stack
      # (no ollama service). The solver spawns llama-server with this GGUF and
      # answers /proxy/ollama* itself; the model can call the exact engine
      # back through the math_solve tool.
      brain = {
        enable = lib.mkEnableOption "bundle the model into the solver (llama.cpp child on a loopback port) instead of using another inference service";

        model = lib.mkOption {
          type = lib.types.str;
          default = "";
          example = "/home/mst/AI/models/saluki/Underdog-Saluki-27B-1.0-IQ2-mix.gguf";
          description = "Path to the GGUF model file the solver loads (read-only; the service may read $HOME).";
        };

        name = lib.mkOption {
          type = lib.types.str;
          default = "";
          description = "Model name reported by the brain API (default: the GGUF basename).";
        };

        port = lib.mkOption {
          type = lib.types.port;
          default = 20131;
          description = "Loopback port the bundled llama-server child listens on.";
        };

        ctxSize = lib.mkOption {
          type = lib.types.ints.positive;
          default = 8192;
          description = "Context size (tokens) for the bundled model.";
        };

        threads = lib.mkOption {
          type = lib.types.ints.unsigned;
          default = 0;
          description = "CPU threads for the bundled model (0 = auto).";
        };

        gpuLayers = lib.mkOption {
          type = lib.types.ints.unsigned;
          default = 999;
          description = "Layers offloaded to the GPU (Vulkan/ROCm build); 0 forces CPU.";
        };

        tools = lib.mkOption {
          type = lib.types.bool;
          default = true;
          description = "Advertise the math_solve tool (the solver's own exact SymPy engine) to the bundled model, and execute its tool calls.";
        };

        llamaCpp = lib.mkOption {
          type = lib.types.package;
          default = pkgs.llama-cpp-vulkan;
          defaultText = lib.literalExpression "pkgs.llama-cpp-vulkan";
          description = "The llama.cpp package providing llama-server for the bundled brain.";
        };
      };
    };

    package = lib.mkOption {
      type = lib.types.package;
      default = pkgs.delta-local.overrideAttrs (_: {
        brainDefaults = builtins.toJSON {
          provider = cfg.brain.provider;
          baseUrl = cfg.brain.baseUrl;
          reasonerModel = cfg.brain.reasonerModel;
          classifierModel = cfg.brain.classifierModel;
          # bumped whenever the packaged defaults change — a profile that
          # never customized its brain adopts the new ones (v0.7.7)
          defaultsVersion = 2;
        };
        brainBaseUrl = cfg.brain.baseUrl;
        solverDefaults = builtins.toJSON {
          enabled = cfg.solver.enable;
          baseUrl = "http://127.0.0.1:${toString cfg.solver.port}";
        };
        solverPort = cfg.solver.port;
      });
      defaultText = lib.literalExpression "pkgs.delta-local with the configured brain + solver defaults baked in";
      description = "The packaged extension; the brain and solver defaults below are baked into the bundle.";
    };
  };

  config = lib.mkIf cfg.enable {
    assertions = [
      {
        assertion = cfg.brain.provider != "omni" || config.my.features.aiRepairOmniroute;
        message = "my.deltaLocal.brain.provider = \"omni\" needs the OmniRoute gateway: set my.features.aiRepairOmniroute = true, or point my.deltaLocal.brain at another local endpoint.";
      }
      {
        assertion = cfg.solver.port != 20128 && cfg.solver.port != 20129;
        message = "my.deltaLocal.solver.port collides with the OmniRoute gateway (20128/20129) — pick another loopback port.";
      }
      {
        assertion = !cfg.solver.brain.enable || cfg.solver.brain.model != "";
        message = "my.deltaLocal.solver.brain.enable = true needs brain.model (a GGUF path).";
      }
      {
        assertion = !cfg.solver.brain.enable
          || (cfg.solver.brain.port != cfg.solver.port
            && cfg.solver.brain.port != 20128 && cfg.solver.brain.port != 20129
            && cfg.solver.brain.port != 11434);
        message = "my.deltaLocal.solver.brain.port collides with the solver / OmniRoute / ollama ports — pick another loopback port.";
      }
    ];

    # the solver service: loopback SymPy, one user (the one running the
    # browser), no network beyond 127.0.0.1, no privileges
    systemd.user.services.delta-local-solver = lib.mkIf cfg.solver.enable {
      description = "delta-local solver — loopback SymPy engine (exact answers, no model)"
        + lib.optionalString cfg.solver.brain.enable " + bundled brain (llama.cpp)";
      # no PartOf on purpose: a switch that bounces graphical-session.target
      # would stop the solver (PartOf) without ever restarting it (wantedBy
      # only fires when the target starts). The solver needs nothing but
      # loopback, so it simply survives session restarts.
      after = [ "graphical-session.target" ];
      wantedBy = [ "graphical-session.target" ];
      serviceConfig = {
        Type = "simple";
        ExecStart = "${solverPackage}/bin/delta-local-solver --port ${toString cfg.solver.port}";
        Restart = "on-failure";
        RestartSec = 3;
        # hardening: it only ever needs loopback + its own store paths
        # (ProtectHome=read-only still lets it READ the GGUF under $HOME)
        NoNewPrivileges = true;
        PrivateTmp = true;
        ProtectSystem = "strict";
        ProtectHome = "read-only";
      };
    };
  };
}

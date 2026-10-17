# age-serve: shadow-mode laya-age inference (loopback :8095).
#
# A Python service loading the fine-tuned age checkpoint (safetensors,
# NOT a GGUF -- decision heads have no GGUF conversion) and answering
# /predict calls. The Go profiler writes verdicts to age_shadow_verdicts;
# nothing here can enforce anything. The service is deliberately NOT on
# any chat-critical path: a dead shadow classifier degrades to
# classifier_unavailable, never to failed turns.
#
# The model directory lives outside the store (under the primary user's
# home, via ryoku.host.homeDirectory), because a 2GB checkpoint does not
# belong in /nix/store. The unit pins code (serve_age.py into a wrapped
# venv) and pins laya==0.4.2 at runtime.
{
  config,
  lib,
  pkgs,
  ...
}: let
  cfg = config.myPlatform.ageServe;

  # The training venv (under $HOME/.layatrain) holds the pinned stack:
  # torch+rocm10.1.0 (gfx1200 wheel), transformers>=5, laya==0.4.2.
  # It is a plain venv, not a nix python env, because the ROCm torch
  # wheel bundles its own SDK. The unit execs its python directly and
  # adds the gcc runtime to the loader path (NixOS: no libstdc++).
  #
  # Private checkout only: this references the proprietary serve_age.py.
  privateScript = pkgs.writeShellScript "age-serve" ''
    export LD_LIBRARY_PATH="${pkgs.gcc.cc.lib}/lib''${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"
    export AGE_CKPT="${cfg.checkpoint}"
    export AGE_HOST="127.0.0.1"
    export AGE_PORT="${toString cfg.port}"
    exec "${cfg.venvPython}" ${../scripts/age/serve_age.py}
  '';

  sidecarPkg =
    if cfg.scriptPackage != null then cfg.scriptPackage
    else if config.myPlatform.usePrivateSource then privateScript
    else null;
in {
  options.myPlatform.ageServe = {
    enable = lib.mkOption {
      type = lib.types.bool;
      default = true;
      description = ''
        Run the shadow-mode age classifier service. Log-only: verdicts
        land in age_shadow_verdicts for the label pipeline; no route
        consults them. Disabled leaves the profiler's heuristic-only path.
      '';
    };

    scriptPackage = lib.mkOption {
      type = lib.types.nullOr lib.types.package;
      default = null;
      description = ''
        Explicit age-serve runtime. Required when usePrivateSource is
        disabled because the sidecar implementation is proprietary.
      '';
    };

    checkpoint = lib.mkOption {
      type = lib.types.str;
      default = "${config.ryoku.host.homeDirectory}/.layatrain/laya-age-v10/laya-age";
      description = ''
        Fine-tuned checkpoint directory (safetensors + tokenizer, the
        layout laya.load reads). Outside the store by design.
      '';
    };

    venvPython = lib.mkOption {
      type = lib.types.str;
      default = "${config.ryoku.host.homeDirectory}/.layatrain/bin/python";
      description = ''
        Python interpreter of the training venv (pinned ROCm torch stack).
        Outside the store by design.
      '';
    };

    port = lib.mkOption {
      type = lib.types.port;
      default = 8095;
      description = "Loopback port for the shadow classifier.";
    };
  };

  config = lib.mkIf (config.myPlatform.enable && cfg.enable) {
    assertions = [
      {
        assertion = sidecarPkg != null;
        message = "myPlatform.ageServe is proprietary: enable myPlatform.usePrivateSource on a private checkout or set myPlatform.ageServe.scriptPackage to a private sidecar release.";
      }
    ];
    systemd.services.age-serve = {
      description = "Shadow-mode laya-age classifier (loopback, log-only)";
      wantedBy = ["multi-user.target"];
      after = ["network.target"];
      serviceConfig = {
        ExecStart = "${sidecarPkg}";
        Restart = "on-failure";
        RestartSec = 10;
        # Loopback-only; hardening mirrors the sidecar units.
        NoNewPrivileges = true;
        PrivateTmp = true;
        ProtectSystem = "strict";
        ProtectHome = "read-only";
        ReadWritePaths = [];
      };
      # Not wanted by platform.service: the profiler degrades to
      # classifier_unavailable on its own, so this unit failing must
      # never take the backend down.
    };
  };
}

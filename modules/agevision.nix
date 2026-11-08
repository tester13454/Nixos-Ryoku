# agevision: age-assurance sidecar for express minor appeals (loopback :8096).
#
# A Python service running YuNet detection + MiniFASNet anti-spoof +
# FaceAge ClientScan age estimation (DINOv3 + CORAL, ONNX, face-only;
# MAE 3.555 overall / 2.845 on ages 13-17), answering /verify calls
# from the platform's minor express-appeal flow. Same shape as
# modules/age-serve.nix: models live outside the store
# (under the primary user's home, via ryoku.host.homeDirectory — the
# FaceAge ONNX is gated on Hugging Face and
# is downloaded separately after accepting its conditions), the unit
# pins code (serve_agevision.py) and the venv python, and adds the gcc
# + zlib runtime to the loader path (NixOS ships no libstdc++/libz for
# pip-installed torch/numpy extensions).
#
# Privacy posture: the sidecar keeps nothing. Frames arrive in the
# request body, verdicts leave in the response, no disk writes, no
# logs of images. The 24h retention rule is satisfied trivially —
# there is nothing to retain.
{
  config,
  lib,
  pkgs,
  ...
}: let
  cfg = config.myPlatform.ageVision;

  # Private checkout only: this references the proprietary
  # serve_agevision.py.
  privateScript = pkgs.writeShellScript "agevision-serve" ''
    export LD_LIBRARY_PATH="${pkgs.gcc.cc.lib}/lib:${lib.getLib pkgs.zlib}/lib''${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"
    export AGEVISION_MODELS="${cfg.models}"
    export AGEVISION_HOST="127.0.0.1"
    export AGEVISION_PORT="${toString cfg.port}"
    exec "${cfg.venvPython}" ${../scripts/agevision/serve_agevision.py}
  '';

  sidecarPkg =
    if cfg.scriptPackage != null then cfg.scriptPackage
    else if config.myPlatform.usePrivateSource then privateScript
    else null;
in {
  options.myPlatform.ageVision = {
    enable = lib.mkOption {
      type = lib.types.bool;
      default = true;
      description = ''
        Run the age-assurance sidecar for express minor appeals.
        Loopback-only; the platform degrades to human-lane routing
        when it is unreachable, so this unit failing must never take
        the backend down.
      '';
    };

    scriptPackage = lib.mkOption {
      type = lib.types.nullOr lib.types.package;
      default = null;
      description = ''
        Explicit agevision runtime. Required when usePrivateSource is
        disabled because the sidecar implementation is proprietary.
      '';
    };

    models = lib.mkOption {
      type = lib.types.str;
      default = "${config.ryoku.host.homeDirectory}/.agevision/models";
      description = ''
        Model directory (MiVOLO checkpoint, YuNet + MiniFASNet ONNX).
        Outside the store by design.
      '';
    };

    venvPython = lib.mkOption {
      type = lib.types.str;
      default = "${config.ryoku.host.homeDirectory}/.agevision/venv/bin/python";
      description = ''
        Python interpreter of the sidecar venv (pinned torch/ONNX stack).
        Outside the store by design.
      '';
    };

    port = lib.mkOption {
      type = lib.types.port;
      default = 8096;
      description = "Loopback port for the age-assurance sidecar.";
    };
  };

  config = lib.mkIf (config.myPlatform.enable && cfg.enable) {
    assertions = [
      {
        assertion = sidecarPkg != null;
        message = "myPlatform.ageVision is proprietary: enable myPlatform.usePrivateSource on a private checkout or set myPlatform.ageVision.scriptPackage to a private sidecar release.";
      }
    ];
    systemd.services.agevision = {
      description = "Age-assurance sidecar for express minor appeals (loopback)";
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
      # Not wanted by platform.service: the minor express flow falls
      # back to the human lane when the sidecar is down, so this unit
      # failing must never take the backend down.
    };
  };
}

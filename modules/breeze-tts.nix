# ~/nixos/modules/breeze-tts.nix — the Breeze TTS 2 text-to-speech service.
#
# WHAT THIS IS
#   Breeze TTS 2 (BreezeBlue/Breeze-TTS-2 on Hugging Face) is the operator's
#   open-weight text-to-speech model: voice design / voice clone / voice
#   direction, bilingual en+zh, streaming TTS, inline vocal events.
#
#   The inference code and its Python deps (torch ROCm, transformers,
#   gradio, …) live in the operator checkout, not the Nix store — the ROCm
#   torch stack is not expressible here. This module owns the declarative
#   half: the options and the systemd unit that runs the official runtime
#   against the preflight-provisioned checkpoint.
#
# TOGGLE
#   my.features.breezeTts = true in hosts/<name>.nix — the optional feature
#   flag. The checkpoint itself comes from my.preflight.breezeTtsModels
#   (modules/preflight.nix), which only runs when that feature is on.

{ config, lib, pkgs, ... }:

let
  cfg = config.my.breezeTts;
  host = config.ryoku.host;
  # the operator checkout: the runtime code and its pip venv live there
  appDir = "${host.homeDirectory}/breeze_tts_workspace/breeze-tts";
  venvPython = "${appDir}/venv/bin/python";
in
{
  options.my.breezeTts = {
    enable = lib.mkEnableOption "the Breeze TTS 2 text-to-speech server (voice design / voice clone / voice direction) backed by the preflight-provisioned Breeze-TTS-2 checkpoint";

    port = lib.mkOption {
      type = lib.types.port;
      default = 7860;
      description = "Loopback port for the Breeze TTS Gradio server.";
    };

    bindHost = lib.mkOption {
      type = lib.types.str;
      default = "127.0.0.1";
      description = "Interface the Breeze TTS Gradio server binds to.";
    };

    weightsDir = lib.mkOption {
      type = lib.types.str;
      default = "/var/lib/breeze-tts";
      defaultText = lib.literalExpression "/var/lib/breeze-tts";
      description = "Checkpoint directory the runtime loads (HF Breeze-TTS-2 repo root: config.json, shards, tokenizer, audio_tokenizer). Populated by the preflight unit.";
    };
  };

  config = lib.mkIf cfg.enable {
    systemd.services.breeze-tts = {
      description = "Breeze TTS 2 — open-weight text-to-speech (BreezeBlue)";
      wantedBy = [ "multi-user.target" ];
      after = [ "network-online.target" "preflight-breeze-tts.service" ];
      wants = [ "network-online.target" "preflight-breeze-tts.service" ];
      # the pip venv is not a Nix build: its wheels carry no RPATH, so the
      # runtime libs they need (libstdc++, libzstd, zlib, libsndfile) have to
      # be on the library path, and sox has to be on PATH (librosa/audiotools
      # shell out to it). This mirrors the operator's own nix-shell.
      path = [
        pkgs.python312
        pkgs.sox
        pkgs.coreutils
      ];
      # serviceConfig keys are emitted as raw systemd directives, and
      # "LD_LIBRARY_PATH=..." is not one — systemd ignores it, so the wheels
      # fail to find libstdc++. These must go through the `environment`
      # option, which renders them as Environment= assignments.
      environment = {
        HOME = host.homeDirectory;
        LD_LIBRARY_PATH = lib.makeLibraryPath [
          pkgs.stdenv.cc.cc.lib
          pkgs.zstd
          pkgs.zlib
          pkgs.libsndfile
        ];
      };
      serviceConfig = {
        User = host.username;
        WorkingDirectory = host.homeDirectory;
        StateDirectory = "breeze-tts";
        ExecStart = lib.escapeShellArgs [
          venvPython
          "${appDir}/app.py"
          cfg.weightsDir
          "--host"
          cfg.bindHost
          "--port"
          (toString cfg.port)
        ];
        # an unprovisioned runtime must not take the system switch down with
        # it: a missing checkpoint or a venv whose interpreter was garbage
        # collected skips the unit instead of failing it (same pattern as the
        # OmniRoute unit and the secret-gated units).
        ConditionPathExists = [
          "${cfg.weightsDir}/config.json"
          venvPython
        ];
        Restart = "on-failure";
        RestartSec = 5;
        NoNewPrivileges = true;
        PrivateTmp = true;
        ProtectSystem = "strict";
        ReadWritePaths = [ cfg.weightsDir ];
        # Any DeviceAllow= entry implies DevicePolicy=closed, so the device
        # list is an allow-list: ROCm needs the KFD compute node (/dev/kfd)
        # as well as the render node, or torch.cuda.is_available() is false
        # and the runtime silently falls back to CPU.
        DeviceAllow = [
          "/dev/kfd rw"
          "/dev/dri/renderD128 rw"
        ];
        SupplementaryGroups = [ "video" "render" ];
      };
    };
  };
}

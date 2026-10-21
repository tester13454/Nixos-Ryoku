# lexicon — the local-first grammar and AI writing assistant.
#
# A Tauri app (GTK3 + webkit2gtk-4.1) whose Python sidecar does the
# actual work: it drives a LanguageTool HTTP v2 server for the
# deterministic grammar/spelling pass, and an LLM for rewrites, tone
# shifts and summaries. The browser extension (Chrome/Firefox, shipped in
# the same upstream release) talks to the same loopback API, so text typed
# in the browser gets checked too.
#
# How it is wired here:
#   * LanguageTool: the sidecar is pointed at OUR server on :8081 — the
#     same engine the VS Code and Obsidian clients use, with the same
#     n-gram data (modules/languagetool.nix + the ngram preflight). No
#     cloud, no second Java process.
#   * LLM: a local Ollama serving a gemma4 alias provisioned by the unit
#     below (Lexicon's Ollama backend speaks the native /api/tags +
#     /api/generate API).
#   * The sidecar's own settings live in
#     ~/.local/share/Lexicon/models/ai_prefs.json (written here); the
#     runtime env in ~/.config/lexicon/env (the wrapper's defaults apply
#     when it is absent).
#
# The sidecar listens on 127.0.0.1:18000 (8000 is the dev server).
{
  config,
  lib,
  pkgs,
  ...
}:

let
  cfg = config.my.spellChecker;
  llmModel = cfg.llmModel;

  # The alias Lexicon talks to. Deliberately its own model: a small
  # instruction-tuned gemma4 with writing-friendly sampling, NOT the
  # platform's flat 0.1/extraction memextract alias.
  modelfile = pkgs.writeText "lexicon-Modelfile" ''
    FROM ${cfg.llmModelTag}
    PARAMETER temperature 0.7
    PARAMETER num_ctx 8192
    SYSTEM """You are a careful writing assistant. Rewrite only what was asked. Do not explain. Do not think aloud."""
  '';

  llmSetup = pkgs.writeShellScript "lexicon-llm-setup" ''
    set -euo pipefail
    ollama="${config.myInference.package}/bin/ollama"
    grep="${pkgs.gnugrep}/bin/grep"
    export OLLAMA_HOST="127.0.0.1:${toString config.myInference.ollamaPort}"
    # The Ollama CLI panics without HOME, and a system unit has none.
    export HOME=/var/lib/ollama
    export OLLAMA_MODELS=/var/lib/ollama/models
    if "$ollama" list 2>/dev/null | "$grep" -qE "^${llmModel}(:latest)?[[:space:]]"; then
      echo "alias ${llmModel} already present"
      exit 0
    fi
    echo "pulling ${cfg.llmModelTag} (one-time, ~6.6 GB)"
    "$ollama" pull "${cfg.llmModelTag}"
    "$ollama" create "${llmModel}" -f ${modelfile}
    echo "alias ${llmModel} created"
  '';
in
{
  options.my.spellChecker = {
    lexicon = lib.mkOption {
      type = lib.types.bool;
      default = true;
      description = "Install the Lexicon desktop assistant (browser extension assets are pointed at).";
    };

    llm = lib.mkOption {
      type = lib.types.enum [ "ollama" "bundled" "lmstudio" ];
      default = "ollama";
      description = ''
        Which LLM backend Lexicon uses. "ollama" = the local Ollama with
        the gemma4 alias below; "bundled" = Lexicon's own downloaded
        Qwen3.5 model; "lmstudio" = any OpenAI-compatible endpoint.
      '';
    };

    llmModel = lib.mkOption {
      type = lib.types.str;
      default = "lexicon";
      description = "Ollama tag the spell assistant uses (the alias this module provisions).";
    };

    llmModelTag = lib.mkOption {
      type = lib.types.str;
      default = "gemma4:e4b";
      description = "Ollama registry tag the alias is built from.";
    };

    autostart = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = "Start Lexicon at login (the browser extension needs the local API running).";
    };

    languageToolUrl = lib.mkOption {
      type = lib.types.str;
      default = "http://127.0.0.1:8081";
      description = "LanguageTool HTTP v2 server Lexicon checks against (Lexicon appends /v2/check).";
    };

    ollamaUrl = lib.mkOption {
      type = lib.types.str;
      default = "http://127.0.0.1:${toString config.myInference.ollamaPort}";
      description = "Ollama server the LLM backend talks to.";
    };
  };

  config = lib.mkIf (config.my.features.spellChecker && cfg.lexicon) {
    # The LLM: a local Ollama serving ONE gemma4 alias, without pulling
    # the platform's inference fleet (which is several GB of roleplay
    # models and a 13B GGUF).
    myInference.ollama.enable = true;

    systemd.services.lexicon-llm = {
      description = "Provision the gemma4 alias the Lexicon spell assistant uses";
      wantedBy = [ "multi-user.target" ];
      after = [ "ollama.service" "network-online.target" ];
      wants = [ "network-online.target" ];
      serviceConfig = {
        Type = "oneshot";
        RemainAfterExit = true;
        ExecStart = "${llmSetup}";
        # The Ollama CLI needs a HOME and the model dir, and a unit's PATH
        # is minimal: give it what the daemon itself gets.
        Environment = [
          "HOME=/var/lib/ollama"
          "OLLAMA_MODELS=/var/lib/ollama/models"
        ];
        # The pull is several GB: do not let it block the boot.
        TimeoutStartSec = "2h";
      };
    };
  };
}

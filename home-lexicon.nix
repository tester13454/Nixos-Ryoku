# home-lexicon.nix — the Lexicon desktop assistant on the user's side.
#
# Lexicon is the local-first grammar and AI writing assistant (upstream:
# https://github.com/AashishH15/Lexicon, site: lexicon-writer.pages.dev).
# The Tauri app's Python sidecar does the work: a LanguageTool HTTP v2
# pass for the deterministic grammar/spelling findings, plus an LLM for
# rewrites, tone shifts and summaries. The browser extension (Chrome and
# Firefox builds ship in the same upstream release) drives the same
# loopback API, so text typed in the browser is checked too.
#
# The system side (modules/lexicon.nix) owns the Ollama daemon and the
# gemma4 alias; this file owns what the user sees: the launcher, the
# app's own preferences, and (optionally) autostart.
{ config, lib, pkgs, osConfig, ... }:

let
  cfg = osConfig.my.spellChecker;
  enabled = osConfig.my.features.spellChecker && cfg.lexicon;
  wrapper = pkgs.lexicon.passthru.wrapper;
in
{
  imports = [ ];

  # The app. Its wrapper carries the runtime configuration: the
  # LanguageTool server, the Ollama server and the LLM backend.
  home.packages = lib.mkIf enabled [ wrapper ];

  # Lexicon's own preferences (read by the sidecar at startup). The
  # backend must match what the system provisions, or the assistant
  # silently runs on its bundled model instead of the local one.
  home.file.".local/share/Lexicon/models/ai_prefs.json".text =
    lib.mkIf enabled (builtins.toJSON {
      backend = cfg.llm;
      model_key = "2b";
      ollama_model = if cfg.llm == "ollama" then cfg.llmModel else "";
      lmstudio_model = "";
      lmstudio_url = "";
      lmstudio_api_key = "";
      device = "gpu";
      limit_vram_offload = true;
      proofreading_language = "en-US";
    });

  # Runtime overrides (KEY=VALUE), read by the wrapper. Kept in the
  # home directory so the values survive a package rebuild.
  home.file.".config/lexicon/env".text = lib.mkIf enabled ''
    LANGUAGETOOL_SERVER=${cfg.languageToolUrl}
    OLLAMA_SERVER=${cfg.ollamaUrl}
    LEXICON_INFERENCE=${cfg.llm}
  '';

  # Launcher. The upstream .desktop runs the bare binary, which would
  # start the app without the environment — the wrapper is what points
  # it at our LanguageTool and Ollama.
  home.file.".local/share/applications/lexicon.desktop".text = lib.mkIf enabled ''
    [Desktop Entry]
    Categories=Utility;TextEditor;
    Comment=Local-first grammar and AI writing assistant
    Exec=${wrapper}
    StartupWMClass=lexicon
    Icon=${pkgs.lexicon}/share/icons/hicolor/1024x1024/apps/lexicon.png
    Name=Lexicon
    Terminal=false
    Type=Application
  '';

  # The browser extension ships in the upstream release; point the user
  # at it (Chrome: load unpacked; Firefox: unsigned XPI, allow
  # temporarily). It talks to the app's local API on 127.0.0.1:18000.
  home.file.".local/share/lexicon/extension/README.md".text = lib.mkIf enabled ''
    # Lexicon browser extension

    The extension is part of the upstream release
    (https://github.com/AashishH15/Lexicon/releases — assets
    lexicon-chrome-0.1.0.zip and lexicon-firefox-0.1.0.xpi).

      Chrome:  chrome://extensions -> Developer mode -> Load unpacked
      Firefox: about:debugging -> This Firefox -> Load Temporary Add-on
                (the XPI is unsigned: allow temporarily)

    It talks to the desktop app's local API on http://127.0.0.1:18000 —
    the app must be running.
  '';

  # The extension is useless without the app running, so login start is
  # the useful default for anyone who installs it.
  systemd.user.services.lexicon = lib.mkIf (enabled && cfg.autostart) {
    description = "Lexicon — local grammar and AI writing assistant";
    wantedBy = [ "default.target" ];
    serviceConfig = {
      ExecStart = "${wrapper}";
      Restart = "on-failure";
      RestartSec = 5;
    };
  };
}

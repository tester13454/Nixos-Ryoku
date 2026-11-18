# ai-overlay — a liquid-glass AI meeting/interview overlay for NixOS.
#
# Three surfaces, one session model:
#   * panel   — session column (participants) + glass card (insight/transcript)
#   * pill    — session controls; collapses to a status chip when hidden
#   * gallery — the design sheet, drawn by the real renderer
#
# Architecture
#   * Electron 43 (Chromium 150) renders the UI: the liquid-glass look needs
#     CSS backdrop-filter, which no native toolkit gives us.
#   * The renderer bundles the exact same pure modules (app/lib/*.js) that the
#     unit tests exercise, so UI and tests cannot drift apart.
#   * Speech runs in a Node sidecar (app/engine/worker.js):
#       - Voz  — on-device transcription, a timestamp on every word
#       - Who  — on-device speaker diarization, per-speaker turns
#     The sidecar is a separate process so native addons never have to match
#     Electron's ABI, and a model crash cannot take the overlay down.
#   * A faster-whisper worker (app/stt/stt_worker.py) is kept as the offline
#     fallback when the Voz/Who models cannot be loaded.
#   * Screen capture shells out to grim/slurp (Wayland-native, no portal dance).
#   * LLM access is BYOK: Gemini when GEMINI_API_KEY is set, otherwise the
#     local Ollama daemon. No telemetry, no accounts, no server.
#
# The derivation runs the full test suite (node:test + pytest) in checkPhase,
# so `nix build` is the proof that the app works.
{
  lib,
  stdenv,
  stdenvNoCC,
  buildNpmPackage,
  makeWrapper,
  writeShellApplication,
  makeDesktopItem,
  esbuild,
  nodejs,
  python3,
  electron,
  grim,
  slurp,
  pipewire,
  pulseaudio,
  curl,
  coreutils,
  tesseract,
}:

let
  version = "0.3.5";
  appDir = ./app;
  # The whole package (app + tests) is the source of truth.
  packageSrc = ./.;

  # libstdc++ is needed by the onnxruntime and koffi native addons.
  libstdcpp = lib.getLib stdenv.cc.cc;
  engineLibPath = lib.makeLibraryPath [ curl libstdcpp ];

  # ------------------------------------------------------------------
  # engine sidecar: Voz + Who, installed as a private npm package
  # ------------------------------------------------------------------
  engineDeps = buildNpmPackage {
    pname = "ai-overlay-engine";
    inherit version;
    src = ./app/engine;
    # Computed with: nix run nixpkgs#prefetch-npm-deps -- package-lock.json
    npmDepsHash = "sha256-9mSfXvi1Z6yUDrNrnmlGS3h757QY9eMS1VlGJyIkuF4=";
    # Both native addons ship their Linux binaries inside the npm tarball, so
    # no install script needs the network. Keep the sandbox closed.
    npmRebuildFlags = [ "--ignore-scripts" ];
    dontNpmBuild = true;
    dontNpmPrune = true;
    dontStrip = true;
  };

  engine = writeShellApplication {
    name = "ai-overlay-engine";
    runtimeInputs = [ nodejs coreutils ];
    text = ''
      export LD_LIBRARY_PATH="${engineLibPath}''${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"
      exec ${nodejs}/bin/node "${engineDeps}/lib/node_modules/ai-overlay-engine/worker.js" "$@"
    '';
  };

  # ------------------------------------------------------------------
  # faster-whisper fallback (offline, no diarization)
  # ------------------------------------------------------------------
  pythonEnv = python3.withPackages (ps: with ps; [
    faster-whisper
    pytest
  ]);

  sttSource = stdenvNoCC.mkDerivation {
    pname = "ai-overlay-stt-source";
    inherit version;
    src = ./app/stt;
    dontBuild = true;
    installPhase = ''
      runHook preInstall
      mkdir -p $out/libexec
      cp stt_worker.py $out/libexec/
      chmod +x $out/libexec/stt_worker.py
      runHook postInstall
    '';
  };

  sttWorker = writeShellApplication {
    name = "ai-overlay-stt";
    runtimeInputs = [ pythonEnv pipewire pulseaudio coreutils ];
    text = ''
      exec "${pythonEnv}/bin/python" "${sttSource}/libexec/stt_worker.py" "$@"
    '';
  };

  # `ai-overlay-cmd` writes a command into the runtime dir the app watches.
  # Hyprland binds call this because Electron's globalShortcut does not work
  # on Wayland.
  cmdCli = writeShellApplication {
    name = "ai-overlay-cmd";
    runtimeInputs = [ python3 ];
    text = ''
      set -euo pipefail
      runtime_dir="''${XDG_RUNTIME_DIR:-/tmp}"
      target="$runtime_dir/ai-overlay/command"
      mkdir -p "$(dirname "$target")"
      payload=$(python3 -c '
import json, sys
cmd = sys.argv[1]
extra = {}
if len(sys.argv) > 2:
    arg = sys.argv[2]
    if arg.startswith("{"):
        try: extra = json.loads(arg)
        except Exception: extra = {}
    else:
        extra = {"text": arg}
print(json.dumps({"cmd": cmd, **extra}))
' "$@")
      printf '%s\n' "$payload" > "$target"
    '';
  };

  desktop = makeDesktopItem {
    name = "ai-overlay";
    desktopName = "AI Overlay";
    genericName = "AI Meeting Copilot";
    comment = "Liquid-glass AI meeting/interview overlay";
    exec = "ai-overlay";
    terminal = false;
    type = "Application";
    categories = [ "Utility" "Development" ];
    startupWMClass = "ai-overlay";
  };

  desktopFile = desktop + "/share/applications/ai-overlay.desktop";
in
stdenvNoCC.mkDerivation {
  pname = "ai-overlay";
  inherit version;

  nativeBuildInputs = [
    esbuild
    nodejs
    python3
    makeWrapper
  ];

  # The test suite lives next to the app, so the whole package is the source.
  src = packageSrc;

  doCheck = true;

  checkPhase = ''
    runHook preCheck

    echo "== node unit tests =="
    ${nodejs}/bin/node --test test/node/*.test.js

    echo "== python unit tests =="
    ${pythonEnv}/bin/python -m pytest -q test/python

    runHook postCheck
  '';

  installPhase = ''
    runHook preInstall

    mkdir -p $out/lib/ai-overlay $out/bin $out/share/applications

    cp -r app/* $out/lib/ai-overlay/
    cp -r mcp $out/lib/ai-overlay/
    rm -rf $out/lib/ai-overlay/stt $out/lib/ai-overlay/engine
    chmod -R u+w $out

    # The renderer bundle is produced at build time by esbuild.
    esbuild app/renderer/entry.js \
      --bundle \
      --platform=browser \
      --format=iife \
      --target=chrome120 \
      --outfile=$out/lib/ai-overlay/renderer/bundle.js \
      --log-level=warning

    makeWrapper ${electron}/bin/electron $out/bin/ai-overlay \
      --add-flags "--no-sandbox $out/lib/ai-overlay" \
      --prefix PATH : ${lib.makeBinPath [ grim slurp pipewire pulseaudio coreutils tesseract ]} \
      --set AI_OVERLAY_ENGINE_BIN ${engine}/bin/ai-overlay-engine \
      --set AI_OVERLAY_STT_BIN ${sttWorker}/bin/ai-overlay-stt \
      --set AI_OVERLAY_PYTHON ${pythonEnv}/bin/python \
      --set-default ELECTRON_DISABLE_SECURITY_WARNINGS 1 \
      --unset ELECTRON_RUN_AS_NODE

    install -Dm644 ${desktopFile} $out/share/applications/ai-overlay.desktop

    ln -s ${cmdCli}/bin/ai-overlay-cmd $out/bin/ai-overlay-cmd

    runHook postInstall
  '';

  passthru = {
    engine = engineDeps;
    tests = {
      node = stdenvNoCC.mkDerivation {
        pname = "ai-overlay-node-tests";
        src = packageSrc;
        inherit version;
        nativeBuildInputs = [ nodejs ];
        doCheck = true;
        checkPhase = ''
          runHook preCheck
          ${nodejs}/bin/node --test test/node/*.test.js
          runHook postCheck
        '';
        installPhase = ''
          runHook preInstall
          mkdir -p $out
          touch $out/.tested
          runHook postInstall
        '';
      };
      python = stdenvNoCC.mkDerivation {
        pname = "ai-overlay-python-tests";
        src = packageSrc;
        inherit version;
        nativeBuildInputs = [ pythonEnv ];
        doCheck = true;
        checkPhase = ''
          runHook preCheck
          ${pythonEnv}/bin/python -m pytest -q test/python
          runHook postCheck
        '';
        installPhase = ''
          runHook preInstall
          mkdir -p $out
          touch $out/.tested
          runHook postInstall
        '';
      };
    };
  };

  meta = {
    description = "Liquid-glass AI meeting/interview overlay for NixOS/Hyprland";
    longDescription = ''
      ai-overlay is a transparent, always-on-top desktop overlay that
      transcribes the call with speaker labels (Voz + Who, on device),
      surfaces live insights, answers questions with a BYOK LLM (Gemini or
      local Ollama), and stays invisible to screen sharing on Hyprland via the
      noscreenshare window rule.
    '';
    license = lib.licenses.mit;
    platforms = lib.platforms.linux;
    mainProgram = "ai-overlay";
  };
}

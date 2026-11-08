# lexicon — the local-first grammar and AI writing assistant.
#
# Upstream ships a .deb for Linux only (no AppImage, no nix expression),
# so this package unpacks the .deb payload into the store and wraps the
# Tauri binary against nixpkgs' webkit2gtk-4_1 (the app is GTK3 +
# webkit2gtk-4.1) and the frozen Python sidecar.
#
# Layout of the .deb payload (Tauri resolves its resource dir as
# ../lib/<name> relative to the executable — this package keeps that
# layout exactly):
#   usr/bin/lexicon                                       Tauri binary
#   usr/lib/Lexicon/lexicon-backend/lexicon-backend       frozen Python sidecar
#   usr/lib/Lexicon/lexicon-backend/lt/LanguageTool-6.8/   bundled LT engine
#   usr/share/applications/lexicon.desktop
#   usr/share/icons/hicolor/1024x1024/apps/lexicon.png
#
# The sidecar is what talks to LanguageTool and to the LLM. Both are
# configured through environment variables; the wrapper sources
# ~/.config/lexicon/env when it exists, so they can be changed without
# rebuilding:
#   LANGUAGETOOL_SERVER  base URL of a LanguageTool HTTP v2 server
#                        (Lexicon appends /v2/check itself)
#   OLLAMA_SERVER        base URL of an Ollama server (native /api/tags,
#                        /api/generate)
#   LM_STUDIO_SERVER     base URL of an OpenAI-compatible server
#   LEXICON_INFERENCE    force a backend: ollama | lmstudio | bundled
#   LEXICON_JAVA_HOME    JRE used for the bundled LanguageTool engine
#   LEXICON_HOST/PORT    where the sidecar listens (default 127.0.0.1:8000)
#
# The bundled LanguageTool engine stays in the package, so Lexicon can
# still run its own server when LANGUAGETOOL_SERVER is unset.
{
  lib,
  stdenv,
  fetchurl,
  autoPatchelfHook,
  patchelf,
  binutils,
  gnutar,
  gzip,
  zlib,
  webkitgtk_4_1,
  gtk3,
  glib,
  cairo,
  dbus,
  jre,
  alsa-lib,
  libXtst,
  libayatana-appindicator,
  writeScriptBin,
}:

stdenv.mkDerivation (finalAttrs: {
  pname = "lexicon";
  version = "0.11.0-beta.7";

  src = fetchurl {
    url = "https://github.com/AashishH15/Lexicon/releases/download/v${finalAttrs.version}/Lexicon_${finalAttrs.version}_amd64.deb";
    hash = "sha256-TGwTSRDfDGiZL/iyKhOBrKB3JJNCmk2uA3kjaL0QUvk=";
  };

  nativeBuildInputs = [ autoPatchelfHook patchelf binutils gnutar gzip ];

  # The Tauri binary is a GTK3 + webkit2gtk-4.1 app; the sidecar is a
  # PyInstaller bundle that only wants libz.
  buildInputs = [ webkitgtk_4_1 gtk3 glib cairo dbus zlib jre alsa-lib libXtst libayatana-appindicator ];

  dontConfigure = true;
  dontBuild = true;

  # .deb = ar archive with data.tar.gz inside.
  unpackPhase = ''
    runHook preUnpack
    ar x $src
    tar xf data.tar.gz
    rm -f data.tar.gz control.tar.gz debian-binary
    sourceRoot=usr
    runHook postUnpack
  '';

  installPhase = ''
    runHook preInstall

    mkdir -p $out/lib $out/bin $out/share/applications $out/share/icons/hicolor/1024x1024/apps

    cp -r lib/Lexicon $out/lib/
    cp -r bin/lexicon $out/bin/
    cp -r share/applications/. $out/share/applications/
    cp -r share/icons/. $out/share/icons/

    chmod +x $out/bin/lexicon $out/lib/Lexicon/lexicon-backend/lexicon-backend

    runHook postInstall
  '';

  # The PyInstaller sidecar lives outside $out/bin, so autoPatchelf may
  # not touch it: point it at its own bundled libs and zlib.
  postFixup = ''
    patchelf --set-rpath "$out/lib/Lexicon/lexicon-backend/_internal:${placeholder "out"}/lib" \
      $out/lib/Lexicon/lexicon-backend/lexicon-backend 2>/dev/null || true
  '';

  # Wrapper: defaults for the two integration points, then whatever the
  # user put in ~/.config/lexicon/env (KEY=VALUE lines).
  passthru = {
    wrapper = writeScriptBin "lexicon-wrapper" ''
      #!/usr/bin/env bash
      set -euo pipefail
      export LANGUAGETOOL_SERVER="''${LANGUAGETOOL_SERVER:-http://127.0.0.1:8081}"
      export OLLAMA_SERVER="''${OLLAMA_SERVER:-http://127.0.0.1:11434}"
      export LM_STUDIO_SERVER="''${LM_STUDIO_SERVER:-http://127.0.0.1:1234}"
      export LEXICON_INFERENCE="''${LEXICON_INFERENCE:-ollama}"
      export LEXICON_HOST="''${LEXICON_HOST:-127.0.0.1}"
      # The app's sidecar listens on 18000; the raw sidecar's own default
      # (used when running it outside the app) is 8000.
      export LEXICON_PORT="''${LEXICON_PORT:-18000}"
      export LEXICON_JAVA_HOME="''${LEXICON_JAVA_HOME:-${jre}}"
      # The tray-icon library is dlopen()ed at runtime (not a DT_NEEDED
      # entry), so no RPATH entry would be kept for it.
      export LD_LIBRARY_PATH="''${LD_LIBRARY_PATH:+:''${LD_LIBRARY_PATH}:}${libayatana-appindicator}/lib"
      env_file="''${XDG_CONFIG_HOME:-$HOME/.config}/lexicon/env"
      if [ -r "$env_file" ]; then
        set -a
        # shellcheck disable=SC1090
        . "$env_file"
        set +a
      fi
      exec ${finalAttrs.finalPackage}/bin/lexicon "$@"
    '';
  };

  meta = with lib; {
    description = "Local-first grammar and AI writing assistant (LanguageTool + local LLM)";
    homepage = "https://github.com/AashishH15/Lexicon";
    license = licenses.mit;
    platforms = [ "x86_64-linux" ];
    mainProgram = "lexicon";
  };
})

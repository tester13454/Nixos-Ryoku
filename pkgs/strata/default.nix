# pkgs/strata/default.nix — Strata (https://github.com/Niko1221/Strata).
#
# Two released artifacts, one package:
#
#   * the desktop app — Strata-<v>-linux-x86_64.AppImage, wrapped with
#     appimageTools so it runs under NixOS's FHS/bubblewrap environment
#     (its inner binaries are dynamically linked against
#     /lib64/ld-linux-x86-64.so.2, which does not exist on NixOS). Exposed
#     as `strata-app` plus a .desktop entry; the app downloads the engine
#     package matching the local GPU on first start.
#
#   * the Terminal — strata-control-<c>-linux-x86_64.tar.gz, which carries
#     bin/strata (the `strata launch` CLI) and a bundled relocatable CPython
#     3.12. Exposed as `strata` (the name the docs use). The bundled python
#     is patchelf'd to the Nix loader so it runs on NixOS.
#
# The engine itself is NOT shipped here: per docs/INSTALL.md and
# docs/AMD_HIP.md the app/Terminal download the engine package whose GPU
# code matches the card (on this host's RX 9060 XT, gfx1200, that is the
# `rx9070` HIP package, gfx1200+gfx1201) into ~/.local/share/strata at first
# start. Only the kernel amdgpu driver is needed host-side, which
# modules/strata.nix enables.
#
# Version pins follow the v0.2.10 release; hashes are the flat sha256 from
# the release's SHA256SUMS.txt, converted to SRI.
{
  lib,
  pkgs,
  fetchurl,
  appimageTools,
  stdenv,
  autoPatchelfHook,
}:

let
  appVersion = "0.2.10";
  controlVersion = "0.1.56";
  release = "https://github.com/Niko1221/Strata/releases/download/v${appVersion}";

  appimage = fetchurl {
    url = "${release}/Strata-${appVersion}-linux-x86_64.AppImage";
    hash = "sha256-4KX4QCFIp8BbXqwsIft8fMP7bWOVOAhOX3moMhd76JU=";
  };

  control = fetchurl {
    url = "${release}/strata-control-${controlVersion}-linux-x86_64.tar.gz";
    hash = "sha256-n94sadhQmyKYSoQCUFy0kwD3DfgvTWAzq3PjJZLnmeU=";
  };

  # The desktop app, unpacked and run inside the FHS wrapper. wrapAppImage
  # installs the runnable as $out/bin/strata-app.
  app = appimageTools.wrapAppImage {
    pname = "strata-app";
    version = appVersion;
    src = appimage;
    extraInstallCommands = ''
      mkdir -p "$out/share/applications"
      cat > "$out/share/applications/strata.desktop" <<EOF
      [Desktop Entry]
      Type=Application
      Name=Strata
      GenericName=Local LLM chat
      Comment=Chat with local models on your GPU (Strata)
      Exec=$out/bin/strata-app
      Icon=strata
      Terminal=false
      Categories=Utility;Office;
      StartupWMClass=strata
      EOF

      # Icons from the extracted AppImage root.
      mkdir -p "$out/share/icons/hicolor/256x256/apps"
      if [ -f "$srcDir/.DirIcon" ]; then
        cp "$srcDir/.DirIcon" "$out/share/icons/hicolor/256x256/apps/strata.png"
      elif [ -f "$srcDir/strata.png" ]; then
        cp "$srcDir/strata.png" "$out/share/icons/hicolor/256x256/apps/strata.png"
      fi
    '';
  };

  # The Terminal CLI (strata launch ...) with its bundled python patched to
  # the Nix dynamic loader.
  terminal = stdenv.mkDerivation {
    pname = "strata-terminal";
    version = controlVersion;
    src = control;
    sourceRoot = ".";
    nativeBuildInputs = [ autoPatchelfHook ];
    autoPatchelfIgnoreMissingDeps = true;
    dontConfigure = true;
    dontBuild = true;
    installPhase = ''
      runHook preInstall
      mkdir -p "$out"
      cp -r . "$out/"
      runHook postInstall
    '';
    meta.mainProgram = "strata";
  };
in
pkgs.symlinkJoin {
  name = "strata-${appVersion}";
  # app provides bin/strata-app (+ desktop/icons), terminal provides bin/strata.
  paths = [ app terminal ];
  meta = {
    description = "Strata: local LLM inference desktop app + Terminal (AMD HIP / NVIDIA CUDA / Metal)";
    homepage = "https://github.com/Niko1221/Strata";
    license = lib.licenses.mit;
    platforms = [ "x86_64-linux" ];
  };
}

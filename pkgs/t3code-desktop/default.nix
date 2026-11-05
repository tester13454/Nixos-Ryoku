# pkgs/t3code-desktop — the T3 Code desktop app (v0.1.2): the Electron
# control surface for coding agents.
#
# Packaged from upstream's PREBUILT AppImage release asset
# (T3-Code-<version>-x86_64.AppImage) — no source build. appimageTools
# extracts it and runs it without FUSE; the upstream hicolor icon is
# installed next to the desktop entry so the Hyprland launcher shows it.
{
  lib,
  stdenvNoCC,
  fetchurl,
  appimageTools,
  copyDesktopItems,
  makeDesktopItem,
  wrapGAppsHook3,
}:

stdenvNoCC.mkDerivation rec {
  pname = "t3code-desktop";
  version = "0.1.2";

  src = fetchurl {
    url = "https://github.com/pingdotgg/t3code/releases/download/v${version}/T3-Code-${version}-x86_64.AppImage";
    hash = "sha256-zwHi0Wfv+dAcTBAE0xssDaniUizJQmLkFkTRyxXf21w=";
  };

  dontUnpack = true;

  nativeBuildInputs = [
    copyDesktopItems
    wrapGAppsHook3
  ];

  desktopItems = [
    (makeDesktopItem {
      name = "t3code-desktop";
      desktopName = "T3 Code";
      genericName = "AI Coding Agent";
      comment = "Desktop control surface for coding agents";
      exec = "t3code-desktop";
      icon = "t3code-desktop";
      terminal = false;
      type = "Application";
      categories = [ "Development" "IDE" ];
    })
  ];

  appimageContents = appimageTools.extract { inherit pname version src; };

  wrapped = appimageTools.wrapType2 {
    inherit src version;
    pname = "t3code-desktop";
    extraPkgs = _: [ ];
  };

  installPhase = ''
    runHook preInstall
    mkdir -p $out/bin
    ln -s ${wrapped}/bin/t3code-desktop $out/bin/t3code-desktop
    mkdir -p $out/share/icons/hicolor/512x512/apps
    icon=$(ls ${appimageContents}/usr/share/icons/hicolor/*/apps/*.png 2>/dev/null | sort | tail -1)
    if [ -n "$icon" ]; then
      install -Dm644 "$icon" $out/share/icons/hicolor/512x512/apps/t3code-desktop.png
    fi
    runHook postInstall
  '';

  meta = with lib; {
    description = "T3 Code desktop app — control surface for coding agents";
    homepage = "https://t3.codes";
    license = licenses.mit;
    platforms = [ "x86_64-linux" ];
    mainProgram = "t3code-desktop";
  };
}

# The new Epic Games Launcher (EGLv2) — Epic's first-party native Linux
# client, released in Preview on 2026-10-14 and the delivery vehicle for
# "Fortnite on Linux" once Easy Anti-Cheat Linux v2 lands.
#
# There is no nixpkgs package for it (only `heroic`, the third-party client,
# and `legendary-gl` exist). Epic ships a native Linux build as an AppImage
# and a .deb; we package the **AppImage**.
#
# WHY THE APPIMAGE AND NOT THE .deb
# ---------------------------------
# The .deb is the tidier artifact (it is a plain Tauri/WebKit2GTK app that
# links against system libraries, so nixpkgs' own webkitgtk_4_1 could be used
# instead of a bundled copy). It was the first implementation here, and it
# *runs* — the app starts, the web process spawns, the React frontend
# completes its startup and the launcher reports "paint_observed=true" — but
# on this machine (Wayland/Hyprland, AMDGPU) it never presents anything:
# the window stays an empty gray/black surface. The AppImage, run inside a
# FHS environment, renders the UI correctly. Since Epic's launcher is in
# Preview and ships new builds several times a week, "works" beats
# "tidier", so the AppImage is what we ship.
#
# The AppImage is a self-contained bundle (its own GTK 3, WebKit2GTK and
# ICU) and its inner binaries are dynamically linked against
# /lib64/ld-linux-x86-64.so.2 — which on NixOS is the "this is not a Nix
# binary" stub. `appimageTools` solves exactly that: it extracts the
# AppImage and runs it inside a bubblewrap/FHS environment that provides a
# working loader and a coherent set of X11/GL libraries.
#
# AUTO-UPDATE: the URL below is version-agnostic — Epic's CDN 303-redirects
# it to the newest published build, and the redirect's Location header names
# that build's version, so a HEAD request is enough to detect a new release
# (no download). `check-updates` (the registry entry with the `redirect`
# probe type in pkgs/check-updates) uses exactly that, which means
# `nixified update` bumps `version` and `hash` below automatically and then
# builds the package to verify. `passthru.updateScript` is the standalone
# equivalent. The only manual case is a hash mismatch at build time, which
# carries the new hash in its error message.
{
  lib,
  fetchurl,
  appimageTools,
  runCommand,
  symlinkJoin,
  writeShellApplication,
  nix,
  curl,
  gnused,
  coreutils,
  gnugrep,
  jq,
}:

let
  # The stable, version-agnostic download endpoint. Epic 303-redirects it to
  # the current build's CDN path; no query string is used so the URL stays
  # stable across releases.
  url = "https://launcher-public-service-prod06.ol.epicgames.com/launcher/api/installer/download/EpicGamesLauncher-x86_64.AppImage";

  # Flat sha256 of the AppImage the CDN redirect currently serves.
  hash = "sha256-pATU4C4vlc0TAqN6/KrhtpB6lvFX0ljQgIYxfVJTorg=";

  # The version Epic is publishing (parsed from the redirect's Location
  # header by check-updates; the +g suffix is Epic's git hash). Cosmetic —
  # it only names the derivation — but kept in sync so the update check can
  # compare it against upstream.
  pname = "epic-games-launcher";
  version = "0.120.0+gc4bf6af";

  src = fetchurl {
    inherit url hash;
  };

  # The AppImage unpacked: its root holds AppRun, the bundled libraries and
  # the icons (epic-games-launcher.png is 256x256, EpicGamesLauncher.png is
  # 32x32).
  extracted = appimageTools.extract {
    inherit pname version src;
  };

  # The FHS environment: the AppImage's AppRun, run under bubblewrap with a
  # working loader and a coherent set of X11/GL libraries.
  #
  # libgpg-error is not on appimageTools' default include list, but the
  # AppImage bundles libgcrypt.so.20 (pulled in by its bundled libsecret) and
  # that library hard-requires libgpg-error.so.0. On any distro that ships
  # gpg-error in /usr/lib this resolves from the host; on NixOS nothing
  # provides it, so the launcher dies at startup with
  #   error while loading shared libraries: libgpg-error.so.0
  # Adding it here fixes the loader lookup for every future AppImage build,
  # not just the current one.
  fhsEnv = appimageTools.wrapAppImage {
    inherit pname version;
    contents = extracted;
    extraPkgs = pkgs: [ pkgs.libgpg-error ];
  };

  # The upstream .desktop file (Exec=EpicGamesLauncher %u) is not usable
  # as-is — the binary lives behind the FHS wrapper — so write our own.
  desktop = runCommand "${pname}-desktop" { } ''
    mkdir -p "$out/share/applications"
    cat > "$out/share/applications/epic-games-launcher.desktop" <<EOF
    [Desktop Entry]
    Type=Application
    Name=Epic Games Launcher
    GenericName=Epic Games Store
    Comment=Epic Games Store launcher
    Exec=${fhsEnv}/bin/epic-games-launcher %u
    Icon=EpicGamesLauncher
    Terminal=false
    Categories=Game;
    StartupWMClass=EpicGamesLauncher
    MimeType=x-scheme-handler/com.epicgames.launcher;
    EOF
  '';

  icons = runCommand "${pname}-icons" { } ''
    mkdir -p "$out/share/icons/hicolor/256x256/apps"
    cp ${extracted}/epic-games-launcher.png \
      "$out/share/icons/hicolor/256x256/apps/EpicGamesLauncher.png"
  '';

  # The version Epic is currently publishing, read from the redirect's
  # Location header (.../Builds/EGLv2/<version>/Linux/...). The URL is
  # encoded; %2B is the "+" of the git-hash suffix.
  redirectVersion = ''
    loc="$(curl -sI --max-time 20 "${url}" | tr -d '\r' \
      | grep -im1 '^location:' \
      | sed -e 's/^[Ll]ocation:[[:space:]]*//' -e 's/%2B/+/g')"
    printf '%s' "$loc" | grep -oE 'Builds/[^/]+/[^/]+/' | cut -d/ -f3
  '';
in
symlinkJoin {
  name = "${pname}-${version}";

  paths = [
    fhsEnv
    desktop
    icons
  ];

  # Standalone self-editing updater — the same flow check-updates runs in
  # `nixified update`: HEAD the download URL for the current version, and if
  # it differs from `version` below, prefetch the new AppImage's hash and
  # rewrite both lines in this file.
  passthru.updateScript = writeShellApplication {
    name = "update-epic-games-launcher";
    runtimeInputs = [
      nix
      curl
      coreutils
      gnugrep
      gnused
      jq
    ];
    text = ''
      dir="''${NIXIFIED_DIR:-$HOME/nixos}"
      file="$dir/pkgs/epic-games-launcher/default.nix"
      if [ ! -f "$file" ]; then
        echo "update-epic-games-launcher: $file not found (set NIXIFIED_DIR to the flake checkout)" >&2
        exit 2
      fi

      new="$(${redirectVersion})"
      if [ -z "$new" ]; then
        echo "update-epic-games-launcher: could not parse the version from the CDN redirect" >&2
        exit 1
      fi

      cur="$(grep -m1 -oE 'version = "[^"]+"' "$file" | cut -d'"' -f2)"
      if [ "$new" = "$cur" ]; then
        echo "epic-games-launcher: up to date ($cur)"
        exit 0
      fi

      hash="$(nix store prefetch-file --json --hash-type sha256 \
        --name EpicGamesLauncher-x86_64.AppImage "${url}" | jq -r .hash)"
      sed -i \
        -e "s|version = \"$cur\";|version = \"$new\";|" \
        -e "s|hash = \"sha256-[A-Za-z0-9+/=]*\";|hash = \"$hash\";|" \
        "$file"
      echo "epic-games-launcher: bumped $cur -> $new (hash $hash)"
      echo "verify with: nix build \"\$NIXIFIED_DIR\"#nixosConfigurations.nixos.pkgs.epic-games-launcher"
    '';
  };

  meta = {
    description = "Epic Games Store launcher (native Linux Preview build)";
    homepage = "https://launcher.epicgames.com/";
    license = lib.licenses.unfree;
    unfree = true;
    platforms = lib.platforms.linux;
    mainProgram = "epic-games-launcher";
  };
}

# The new Epic Games Launcher (EGLv2) — Epic's first-party native Linux
# client, released in Preview on 2026-10-14 and the delivery vehicle for
# "Fortnite on Linux" once Easy Anti-Cheat Linux v2 lands.
#
# Epic ships a native Linux build as an AppImage and a .deb; we package the
# **AppImage**. nixpkgs now carries an `epic-games-launcher` too, but it
# packages the .deb — the same artifact that renders a blank window here —
# so this vendored package stays the source of truth. It tracks the CDN by
# itself: `check-updates` (redirect probe) bumps version+hash, and
# programs.epic-games-launcher.autoUpdate installs that on a daily timer.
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
  vulkan-loader,
  gamescope,
  libxkbcommon,
}:

let
  # The stable, version-agnostic download endpoint. Epic 303-redirects it to
  # the current build's CDN path; no query string is used so the URL stays
  # stable across releases.
  url = "https://launcher-public-service-prod06.ol.epicgames.com/launcher/api/installer/download/EpicGamesLauncher-x86_64.AppImage";

  # Flat sha256 of the AppImage the CDN redirect currently serves.
  hash = "sha256-GNbM//lMC7ZaT5/EJAAeZCNjii0IC41T+TkiknMdBYo=";

  # The version Epic is publishing (parsed from the redirect's Location
  # header by check-updates; the +g suffix is Epic's git hash). Cosmetic —
  # it only names the derivation — but kept in sync so the update check can
  # compare it against upstream.
  pname = "epic-games-launcher";
  version = "0.129.0+gd00e274";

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
  #
  # gnutls and freetype are for Proton. Epic's launcher spawns GE-Proton
  # *inside* this FHS sandbox, and Wine dlopens its TLS backend
  # (libgnutls.so.30) and font engine (libfreetype.so.6) at runtime. Neither
  # is bundled in GE-Proton, and a library missing from this sandbox is
  # missing for Wine too: without libgnutls the EAC bootstrapper dies with
  # "SSL connect error (35)" / "Could not reach the Easy Anti-Cheat CDN" and
  # FortniteLauncher's Go TLS reports "certificate signed by unknown
  # authority", so the game exits 202 before its window opens.
  #
  # vulkan-loader is for the launcher's own Proton bootstrap. GE-Proton 11.x
  # rewrote `proton` and now does `CDLL('libvulkan.so.1')` from utilities.py
  # on every start, to probe the GPU before Wine runs. On NixOS nothing
  # provides libvulkan.so.1 in the default loader path, so inside this sandbox
  # the bootstrap dies before Wine with
  #   OSError: libvulkan.so.1: cannot open shared object file
  # and the launcher reports the game as exiting with code 1 after ~5 s
  # (no bootstrapper log, no game window). The launcher downloads new Proton
  # builds on its own, so this has to be provided here rather than by pinning
  # an older runtime.
  fhsEnv = appimageTools.wrapAppImage {
    inherit pname version;
    contents = extracted;
    extraPkgs = pkgs: [
      pkgs.libgpg-error
      pkgs.gnutls
      pkgs.freetype
      pkgs.vulkan-loader
    ];
  };

  # GE-Proton 11.x's `proton` script does `CDLL('libvulkan.so.1')` from
  # utilities.py on every start to probe the GPU before Wine runs. That code
  # path uses the *host* python (the script's shebang is `#!/usr/bin/env
  # python3`, and this sandbox ships no python3), whose ld.so.cache does not
  # include the FHS environment's targetPkgs — so despite vulkan-loader above,
  # the bootstrap still died with
  #   OSError: libvulkan.so.1: cannot open shared object file
  # and the launcher reported the game as exiting 1 after ~5 s, with no
  # bootstrapper log and no window. Putting the loader on LD_LIBRARY_PATH for
  # the launcher fixes it for the bootstrap and for every child it spawns
  # (Proton and Wine inherit it), and is harmless for the launcher itself.
  launcher = writeShellApplication {
    name = "epic-games-launcher";
    runtimeInputs = [ coreutils ];
    text = ''
      export LD_LIBRARY_PATH=${vulkan-loader}/lib''${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}
      export LD_PRELOAD=${xkbPreload}
      exec ${fhsEnv}/bin/epic-games-launcher "$@"
    '';
  };

  # ---------------------------------------------------------------------
  # Fortnite at 720p, upscaled to 1080p.
  #
  # Lossless Scaling itself cannot do this on Linux. Its scaler (LS1/FSR/NIS)
  # is a D3D11 application that captures another window through DXGI or WGC
  # and composites over it; Wine has no such capture path, so LS.exe does not
  # run under Proton at all. lsfg-vk, the Linux port of Lossless Scaling, is
  # frame generation only — it inserts frames into a swapchain and never
  # changes the output resolution.
  #
  # The Linux equivalent of "render 1280x720, present 1920x1080" is
  # gamescope's FSR filter: the child gets a 1280x720 screen and gamescope
  # upscales the composited result into a 1920x1080 fullscreen window. The
  # launcher has to be the wrapped process because it spawns Proton itself;
  # the game cannot be wrapped on its own.
  #
  # The consequence is that the whole session runs on a 720p desktop (the
  # launcher UI included), while the game renders a true, unscaled 1280x720
  # frame with its HUD laid out for 720p — which is what the previous
  # in-game 3D-resolution trick got wrong.
  launcher720p = writeShellApplication {
    name = "epic-games-launcher-720p";
    runtimeInputs = [ coreutils ];
    text = ''
      export LD_LIBRARY_PATH=${vulkan-loader}/lib''${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}
      export LD_PRELOAD=${xkbPreload}
      # Deliberately NOT /run/wrappers/bin/gamescope (programs.gamescope's
      # setcap wrapper). A binary with file capabilities execs in AT_SECURE
      # mode, and Fortnite's Proton bootstrapper then dies ~5 s in with exit
      # code 1 before the EAC bootstrapper writes anything: the launcher logs
      # Launch.SessionEnded exit_code_hex=0x00000001 and FortniteLauncher.log
      # never gets a new line. The plain binary only loses gamescope's
      # realtime-scheduling hint ("No CAP_SYS_NICE, falling back to
      # regular-priority compute and threads"), which measured 117 FPS in the
      # lobby, so it is worth far more than the capability.
      gs=${gamescope}/bin/gamescope
      # WAYLAND_DISPLAY is deliberately kept for gamescope itself (it is a
      # Wayland client of the host compositor) and stripped only for the
      # launcher: with it still set, GTK opens the launcher on the host and
      # its window would sit outside gamescope, where nothing upscales it.
      exec "$gs" \
        -w 1280 -h 720 -W 1920 -H 1080 \
        -f -F fsr --adaptive-sync \
        -- ${coreutils}/bin/env -u WAYLAND_DISPLAY GDK_BACKEND=x11 \
             ${fhsEnv}/bin/epic-games-launcher "$@"
    '';
  };

  # One-click entry: launch Fortnite straight into the 720p->1080p session.
  # The deep link must name the full app id; a bare `id=fn` fails with
  # DeepLink.AppNameUnresolved. The URI lives here rather than in the
  # .desktop Exec line so no '%' escapes are needed there.
  fortnite720p = writeShellApplication {
    name = "fortnite-720p";
    runtimeInputs = [ coreutils ];
    text = ''
      exec ${launcher720p}/bin/epic-games-launcher-720p \
        'com.epicgames.launcher://apps/fn%3A4fe75bbc5a674f4f9b356b5c90567da5%3AFortnite?action=launch&silent=true'
    '';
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
    Exec=${launcher}/bin/epic-games-launcher %u
    Icon=EpicGamesLauncher
    Terminal=false
    Categories=Game;
    StartupWMClass=EpicGamesLauncher
    MimeType=x-scheme-handler/com.epicgames.launcher;
    EOF

    cat > "$out/share/applications/fortnite-720p.desktop" <<EOF
    [Desktop Entry]
    Type=Application
    Name=Fortnite (720p upscaled to 1080p)
    GenericName=Fortnite
    Comment=Fortnite rendered at 1280x720, upscaled to 1920x1080 by gamescope FSR
    Exec=${fortnite720p}/bin/fortnite-720p
    Icon=EpicGamesLauncher
    Terminal=false
    Categories=Game;
    StartupWMClass=gamescope
    EOF
  '';

  icons = runCommand "${pname}-icons" { } ''
    mkdir -p "$out/share/icons/hicolor/256x256/apps"
    cp ${extracted}/epic-games-launcher.png \
      "$out/share/icons/hicolor/256x256/apps/EpicGamesLauncher.png"
  '';

  # ---------------------------------------------------------------------
  # Controllers (or rather: why none reach the game without this).
  #
  # GE-Proton ships libxkbcommon 1.9.2 in files/lib/x86_64-linux-gnu and puts
  # that directory first on LD_LIBRARY_PATH. The launcher runs GE-Proton
  # directly, outside the Steam Linux Runtime container, and the NixOS host's
  # SDL3 (pulled in through /etc/ld.so.cache) is built against libxkbcommon
  # >= 1.10: it needs the symbol version V_1.10.0. The bundled 1.9.2 does not
  # provide it, SDL3 fails to load, the winebus SDL thread dies and *every*
  # evdev device is dropped — so Fortnite sees no controller at all, while the
  # kernel, SDL and evtest see it perfectly. This is GE-Proton issue #1080,
  # reported for exactly this setup (Fortnite launched by the Epic Games
  # Launcher for Linux).
  #
  # Preloading the host libxkbcommon wins over Proton's LD_LIBRARY_PATH entry,
  # and the sandbox binds /nix, so the path is reachable inside bwrap. It is
  # inherited by the launcher's Proton child, which is where SDL3 loads.
  xkbPreload = "\${LD_PRELOAD:+$LD_PRELOAD:}${libxkbcommon}/lib/libxkbcommon.so.0";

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
    launcher
    fortnite720p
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

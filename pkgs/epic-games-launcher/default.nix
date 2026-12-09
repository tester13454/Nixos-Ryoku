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
  libxkbcommon,
}:

let
  # The stable, version-agnostic download endpoint. Epic 303-redirects it to
  # the current build's CDN path; no query string is used so the URL stays
  # stable across releases.
  url = "https://launcher-public-service-prod06.ol.epicgames.com/launcher/api/installer/download/EpicGamesLauncher-x86_64.AppImage";

  # Flat sha256 of the AppImage the CDN redirect currently serves.
  hash = "sha256-otpwwaCJb3ShFzD2RjMVX2TATZDNzs7aLz9y3Ls5ddE=";

  # The version Epic is publishing (parsed from the redirect's Location
  # header by check-updates; the +g suffix is Epic's git hash). Cosmetic —
  # it only names the derivation — but kept in sync so the update check can
  # compare it against upstream.
  pname = "epic-games-launcher";
  version = "0.132.0+g6db2b82";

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
      # Also clear the stale bundled copies, so a launcher that was already
      # running before this wrapper existed still gets a working SDL3.
      ${protonLibFix}/bin/epic-proton-libxkbcommon-fix || true
      exec ${fhsEnv}/bin/epic-games-launcher "$@"
    '';
  };

  # ---------------------------------------------------------------------
  # Controllers, part two: GE-Proton's bundled libxkbcommon, disabled on disk.
  #
  # SDL3 from the Nix store (sdl3-3.4.12) requires libxkbcommon symbol version
  # V_1.10.0. GE-Proton 11-14 ships libxkbcommon 1.9.2 (max symbol V_1.9.0)
  # and puts that directory first on LD_LIBRARY_PATH, so loading SDL3 dies
  # with
  #   version `V_1.10.0' not found (required by .../libSDL3.so.0)
  # The winebus SDL thread then exits and every evdev device is dropped before
  # Fortnite sees it, while the kernel and evtest list the pad perfectly.
  # This is GE-Proton issue #1080, filed for exactly this setup (Fortnite,
  # Epic Games Launcher for Linux).
  #
  # Two independent defences, because the launcher is long-lived: an Epic
  # launcher started before this wrapper existed exports no LD_PRELOAD to the
  # Proton it spawns later, and one started from a stale desktop entry does
  # neither. So besides preloading the host libxkbcommon below, the stale
  # copies are renamed out of the way every time the wrapper starts. Only the
  # 64-bit copy is touched — 32-bit Wine processes keep theirs, since NixOS
  # has no 32-bit libxkbcommon on the loader path.
  protonLibFix = writeShellApplication {
    name = "epic-proton-libxkbcommon-fix";
    runtimeInputs = [ coreutils ];
    text = ''
      root="''${1:-''${XDG_DATA_HOME:-$HOME/.local/share}/com.epicgames.eglv2/compat/runtime}"
      [ -d "$root" ] || exit 0
      for libdir in "$root"/*/files/lib/x86_64-linux-gnu; do
        [ -d "$libdir" ] || continue
        for real in "$libdir"/libxkbcommon.so.0.*; do
          [ -f "$real" ] || continue
          case "$real" in *.disabled-by-nixos) continue ;; esac
          # libxkbcommon.so.0.9.2 is libxkbcommon 1.9.2: keep 0.10.0 (1.10.0)
          # or newer, disable anything older.
          ver="''${real##*/libxkbcommon.so.}"
          if [ "$(printf '%s\n%s\n' "$ver" 0.10.0 | sort -V | head -n1)" = 0.10.0 ]; then
            continue
          fi
          mv -f "$real" "$real.disabled-by-nixos"
          if [ -L "$libdir/libxkbcommon.so.0" ]; then
            mv -f "$libdir/libxkbcommon.so.0" "$libdir/libxkbcommon.so.0.disabled-by-nixos"
          fi
          echo "epic-games-launcher: disabled stale $real (SDL3 needs libxkbcommon >= 1.10)"
        done
      done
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

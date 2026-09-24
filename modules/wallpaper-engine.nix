# ~/nixos/modules/wallpaper-engine.nix — Wallpaper Engine scenes on Hyprland.
# Imported from configuration.nix. After rebuild:
#   we-list                  # list scenes (id, type, title)
#   we-sync-tiles            # refresh quickshell WE- tiles (also runs on picker open)
#   we-on <id> [--monitor NAME|--all]     # play scene (native ryogami provider)
#   we-off                   # restore previous still
#   we-patch-scenes [id...]  # manual fallback: extract+repair scenes to cache
#
# Design (native provider): ryogami itself drives Engine scenes via
# daemon/engine.go (patched in through pkgs/ryogami-we). we-on/we-off are
# thin wrappers over `ryogami wallpaper set`; per-output backend processes,
# transitions, matugen follow, login restore, and crash respawn all live in
# the daemon. Scene self-healing (padding/comma/projection) is baked into the
# provider; we-patch-scenes remains a manual fallback using the same rules.
#
# Picker integration (hand-maintained live files, NOT declarative per owner):
#   ~/Pictures/Wallpapers/WE-<id>-<slug>.gif -> library preview (symlink)
#   tiles are scanned by the Quickshell tanzaku/carousel/hearthstone pickers;
#   the small applySelected routing patch (WE-* -> we-on) lives in
#   ~/.config/quickshell with backups + mirrors in ./files/. Super+W opens the
#   unified picker via `qs -c shell ipc call qsbar picker wallpaper`
#   (picker fn patched into VariantRoot.qml); Super+Alt+W keeps
#   `ryogami wallpaper ui` as fallback (see ~/.config/hypr/user.lua and
#   rebinds.lua). The wall-ui browser lists scenes natively from the catalog.
{ config, lib, pkgs, inputs, ... }:

let
  cfg = config.programs.wallpaper-engine;

  ryokPkgs = inputs.ryoku.packages.${pkgs.stdenv.hostPlatform.system};
  ryogamiWe = pkgs.callPackage ../pkgs/ryogami-we {
    ryokuSrc = inputs.ryoku;
    upstreamRyogami = ryokPkgs.ryoku-ryogami;
    livewall = ryokPkgs.ryoku-livewall;
    waifu2x = ryokPkgs.ryoku-waifu2x;
  };

  we-patch-scenes = pkgs.writers.writePython3Bin "we-patch-scenes"
    { libraries = [ ]; }
    (builtins.readFile ./../files/we-patch-scenes.py);

  # we-sync-tiles: regenerate the quickshell WE- tiles from the scene library.
  # New scenes appear automatically: runs on every picker open (we-pick) and
  # listing (we-list). Symlink targets resolve $HOME at runtime — nothing is
  # hardcoded; pass WE_DIR or WE_PICS to override locations.
  we-sync-tiles = pkgs.writeShellScriptBin "we-sync-tiles" ''
    set -euo pipefail
    lib="''${WE_DIR:-$HOME/Wallpaper-Engine}"
    pics="''${WE_PICS:-$HOME/Pictures/Wallpapers}"
    [ -d "$lib" ] || exit 0
    mkdir -p "$pics"
    # Drop tiles whose scene is gone.
    for link in "$pics"/WE-*; do
      [ -L "$link" ] || continue
      base=$(basename "$link")
      wid=$(printf '%s' "$base" | sed -E 's/^WE-([0-9]+).*/\1/')
      case "$wid" in ""|*[!0-9]*) continue ;; esac
      [ -d "$lib/$wid" ] || rm -f "$link"
    done
    # (Re)link every scene dir with a preview.
    for d in "$lib"/*/; do
      [ -d "$d" ] || continue
      id=$(basename "$d")
      case "$id" in ""|*[!0-9]*) continue ;; esac
      [ -f "$d/scene.pkg" ] || continue
      title=$(${pkgs.python3}/bin/python3 -c "import json; print(json.load(open('$d/project.json')).get('title',id))" 2>/dev/null || echo "$id")
      slug=$(printf '%s' "$title" | tr '[:upper:]' '[:lower:]' | sed -E 's/[^a-z0-9]+/-/g; s/^-//; s/-$//' | cut -c1-40)
      [ -n "$slug" ] || slug="$id"
      for ext in gif jpg; do
        if [ -f "$d/preview.$ext" ]; then
          ln -sfn "$d/preview.$ext" "$pics/WE-$id-$slug.$ext"
          break
        fi
      done
    done
    rm -f "$HOME/.cache/quickshell-scan-wallpaper"
  '';

  we-list = pkgs.writeShellScriptBin "we-list" ''
    we-sync-tiles >/dev/null 2>&1 || true
    dir="''${WE_DIR:-$HOME/Wallpaper-Engine}"
    pdir="$HOME/.cache/wallpaper-engine-patched"
    for d in "$dir"/*/; do
      [ -d "$d" ] || continue
      id=$(basename "$d")
      [ "$id" = "assets" ] && continue
      title=$(${pkgs.python3}/bin/python3 -c "import json; print(json.load(open('$d/project.json')).get('title','?'))" 2>/dev/null || echo "?")
      if [ -f "$d/scene.pkg" ]; then
        if [ -f "$pdir/$id/scene.json" ]; then t="scene+patched"; else t="scene"; fi
      elif [ -f "$d/index.html" ]; then t="web(unsupported)";
      else t="unknown"; fi
      printf '%s\t%s\t%s\n' "$id" "$t" "$title"
    done
  '';

  # we-on: thin native wrapper (daemon owns backend/transitions/matugen).
  we-on = pkgs.writeShellScriptBin "we-on" ''
    set -euo pipefail
    dir="''${WE_DIR:-$HOME/Wallpaper-Engine}"
    statedir="$HOME/.cache/wallpaper-engine"
    mkdir -p "$statedir"
    monitor=""
    id=""
    while [ "$#" -gt 0 ]; do
      case "$1" in
        --monitor) monitor="$2"; shift 2 ;;
        --monitor=*) monitor="''${1#--monitor=}"; shift ;;
        --all) monitor=""; shift ;;
        -*) echo "unknown flag: $1" >&2; exit 2 ;;
        *) id="$1"; shift ;;
      esac
    done
    if [ -z "$id" ]; then echo "usage: we-on <workshop-id|path|WE-tile> [--monitor NAME|--all] (default: all monitors)" >&2; exit 2; fi
    case "$id" in
      we:*) id="''${id#we:}" ;;
      */*) wdir="$id" ;;
      *) wdir="$dir/$id" ;;
    esac
    # support WE-<id>-<slug>.gif tile paths: basename starts with WE-
    base=$(basename "$wdir")
    case "$base" in
      WE-*) wid=$(printf '%s' "$base" | sed -E 's/^WE-([0-9]+).*/\1/'); wdir="$dir/$wid" ;;
    esac
    if [ ! -d "$wdir" ]; then echo "we-on: no such wallpaper: $wdir" >&2; exit 1; fi
    if [ ! -f "$wdir/scene.pkg" ]; then
      ${pkgs.libnotify}/bin/notify-send "Wallpaper Engine" "“$(basename "$wdir")” is not a scene (web wallpapers unsupported by linux-wallpaperengine)" -u critical 2>/dev/null || true
      echo "we-on: $wdir has no scene.pkg (web/unsupported)" >&2; exit 1
    fi
    wid=$(basename "$wdir")
    # Native provider owns everything from here: per-output backend,
    # transitions, matugen follow, restore, crash respawn.
    echo "=== $(date '+%F %T') we-on $wid dir=$wdir" >>"$statedir/we-on.log" 2>&1
    # Remember the current still so we-off can restore it.
    prev=$(${pkgs.python3}/bin/python3 -c 'import json; print(json.load(open("'"$HOME"'/.cache/ryogami/outputs.json")).get("*", {}).get("path", ""))' 2>/dev/null || true)
    [ -n "$prev" ] && printf '%s' "$prev" > "$statedir/prev-wallpaper"
    # No --monitor = broadcast to all monitors (the picker path).
    if [ -z "$monitor" ]; then
      exec ryogami wallpaper set "$wdir"
    else
      exec ryogami wallpaper set "$wdir" --screen "$monitor"
    fi
  '';

  we-off = pkgs.writeShellScriptBin "we-off" ''
    set -euo pipefail
    # Native provider owns the backend now; restoring a still stops the scene.
    prev=$(cat "$HOME/.cache/wallpaper-engine/prev-wallpaper" 2>/dev/null || true)
    if [ -n "$prev" ] && [ -f "$prev" ]; then
      exec ryogami wallpaper set "$prev"
    fi
    echo "we-off: no previous wallpaper recorded" >&2
    exit 1
  '';

  # we-pick: Super+W handler. Opens the unified Quickshell wallpaper picker
  # (ryogami stills + Engine tiles). Falls back to ryogami's browser if the
  # shell IPC is unreachable.
  we-pick = pkgs.writeShellScriptBin "we-pick" ''
    set -euo pipefail
    # Sync tiles first so newly added scenes are already listed on open.
    we-sync-tiles >/dev/null 2>&1 || true
    if timeout 5 ${pkgs.quickshell}/bin/quickshell -c shell ipc call qsbar picker wallpaper >/dev/null 2>&1; then
      exit 0
    fi
    exec ryogami wallpaper ui
  '';
in
{
  options.programs.wallpaper-engine = {
    enable = lib.mkEnableOption "Wallpaper Engine scenes via ryogami's native Engine provider";

    package = lib.mkPackageOption pkgs "linux-wallpaperengine" { };
  };

  config = lib.mkIf cfg.enable {
    environment.systemPackages = [
      cfg.package
      pkgs.quickshell
      pkgs.libnotify
      pkgs.imagemagick
      we-list
      we-sync-tiles
      we-on
      we-off
      we-pick
      we-patch-scenes
    ];

    # Backend on the daemon's PATH (provider spawns it per output).
    systemd.user.services.ryogami.path = [ cfg.package ];

    # Native Engine provider: patched ryogami with daemon/engine.go, built
    # from the upstream tree + ~/nixos/pkgs/ryogami-we/ryogami-engine.patch.
    # Upstream flake input keeps tracking main; conflicts fail at patch time.
    systemd.user.services.ryogami.serviceConfig.ExecStart = lib.mkForce
      "${ryogamiWe}/bin/ryogami";

    # ABI-matched quickshell for the wall-ui picker: the ambient PATH
    # quickshell (nixpkgs latest) injects Qt 6.11.2 libs under the shell's
    # pinned 6.11.1 QML tree, breaking the picker's QtMultimedia import
    # (Super+Alt+W dead). Pin to ryoku's own nixpkgs quickshell instead.
    systemd.user.services.ryogami.environment.RYOGAMI_QUICKSHELL_BIN =
      "${inputs.ryoku-nixpkgs.legacyPackages.${pkgs.stdenv.hostPlatform.system}.quickshell}/bin/quickshell";
  };
}

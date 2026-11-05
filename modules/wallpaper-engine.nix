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

  ryokPkgs = inputs.ryoku.packages.${pkgs.stdenv.hostPlatform.system} or { };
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

  # we-compat: validate a scene + record compatibility. Daemon self-heals
  # these shapes at load; this records what was needed so we-list and
  # we-on can refuse-or-warn instead of hitting a backend abort.
  # Status file: ~/.cache/wallpaper-engine/compat.tsv (id, ok|patched|failed, reason).
  we-compat = pkgs.writeShellScriptBin "we-compat" ''
    set -euo pipefail
    dir="''${WE_DIR:-$HOME/Wallpaper-Engine}"
    statedir="$HOME/.cache/wallpaper-engine"
    mkdir -p "$statedir"
    if [ "$#" -ne 1 ]; then echo "usage: we-compat <workshop-id>" >&2; exit 2; fi
    case "$1" in ""|*[!0-9]*) echo "we-compat: not a workshop id: $1" >&2; exit 2 ;; esac
    id="$1"
    d="$dir/$id"
    record() { # record <status> <reason...>
      printf '%s\t%s\t%s\n' "$id" "$1" "''${*:2}" >>"$statedir/compat.tsv.tmp"
      grep -v "^$id"$'\t' "$statedir/compat.tsv" 2>/dev/null >"$statedir/compat.tsv.tmp2" || true
      cat "$statedir/compat.tsv.tmp2" "$statedir/compat.tsv.tmp" 2>/dev/null | tail -n 200 >"$statedir/compat.tsv"
      rm -f "$statedir/compat.tsv.tmp" "$statedir/compat.tsv.tmp2"
      echo "$id: $1 ''${*:2}"
    }
    [ -d "$d" ] || { record failed "directory missing"; exit 1; }
    [ -f "$d/scene.pkg" ] || { record failed "no scene.pkg (web wallpaper?)"; exit 1; }
    report=$(${pkgs.python3}/bin/python3 - "$d" <<'PYEOF' 2>&1 || echo "PYFAIL"
import json, re, struct, sys
d = sys.argv[1]
notes = []
raw = open(d + "/scene.pkg", "rb").read()
# PKGV (any version: 0012, 0024, ...): u32 len + magic, u32 count,
# then per file: u32 namelen + name bytes (packed, no padding) +
# u32 data-offset (from data base = table end) + u32 size.
hlen = struct.unpack("<I", raw[0:4])[0]
if raw[4:8] != b"PKGV":
    print("FATAL:not a PKGV container"); sys.exit(0)
o = 4 + hlen
def u32():
    global o
    v = struct.unpack("<I", raw[o:o+4])[0]; o += 4; return v
def sstr():
    global o
    n = u32(); s = raw[o:o+n]; o += n; return s
names = []
try:
    n = u32()
    entries = []
    for _ in range(n):
        name = sstr().decode(); off = u32(); ln = u32()
        entries.append((name, off, ln))
    base = o
    # validate: offsets sequential from 0, sizes fit the file
    expect = 0
    for name, off, ln in entries:
        if off != expect or base + off + ln > len(raw):
            raise ValueError("table does not validate")
        expect = off + ln
    names = [name for name, _, _ in entries]
except Exception:
    print("FATAL:entry table unreadable"); sys.exit(0)
if "scene.json" not in names:
    print("FATAL:no scene.json in pkg"); sys.exit(0)
print("OK:pkg container readable")
for f in ("preview.gif", "preview.jpg", "preview.png"):
    import os
    if os.path.exists(d + "/" + f):
        print("OK:preview " + f); break
else:
    print("WARN:no preview file (tile will be blank)")
PYEOF
)
    echo "$report"
    if echo "$report" | grep -q "^FATAL"; then
      record failed "$(echo "$report" | grep '^FATAL' | head -n1 | cut -d: -f2-)"
      exit 1
    fi
    # Repair scan on scene.json (mirrors the daemon normalizer): report only.
    # scene.json usually lives inside scene.pkg — extract before analyzing.
    fixes=$(${pkgs.python3}/bin/python3 - "$d" <<'PYEOF' 2>&1 || true
import json, os, re, struct, sys
d = sys.argv[1]
sj = os.path.join(d, "scene.json")
if os.path.isfile(sj):
    raw = open(sj, "rb").read().decode("utf-8", "replace")
else:
    # scene.json usually lives inside scene.pkg: walk the entry table
    # (header is a sized string: u32 len + magic, NOT a fixed offset;
    # entries are packed [len][name][off][size], data sequential).
    raw = ""
    blob = open(d + "/scene.pkg", "rb").read()
    o = 0
    def u32():
        global o
        v = struct.unpack("<I", blob[o:o+4])[0]; o += 4; return v
    def sstr():
        global o
        n = u32(); s = blob[o:o+n]; o += n; return s
    try:
        magic = sstr()
        if magic[:4] != b"PKGV":
            raise ValueError("bad magic")
        n = u32()
        entries = []
        for _ in range(n):
            name = sstr().decode(); off = u32(); ln = u32()
            entries.append((name, off, ln))
        base = o
        for name, off, ln in entries:
            if name == "scene.json":
                raw = blob[base+off:base+off+ln].decode("utf-8", "replace")
                break
    except Exception:
        raw = ""
if not raw:
    print("unparseable"); sys.exit(0)
fixed = re.sub(r",(\s*[\}\]])", r"\1", raw)
try:
    doc = json.loads(fixed)
except Exception:
    print("unparseable"); sys.exit(0)
out = []
if fixed != raw:
    out.append("trailing-commas")
# nested effect/material files: strict parsers reject trailing commas too.
for r, _, files in os.walk(d):
    for fn in files:
        if not fn.endswith(".json"):
            continue
        fp = os.path.join(r, fn)
        try:
            s = open(fp, encoding="utf-8", errors="replace").read()
        except Exception:
            continue
        if re.sub(r",(\s*[\}\]])", r"\1", s) != s:
            out.append("nested-comma:" + os.path.relpath(fp, d))
            break
    else:
        continue
    break
for ob in doc.get("objects", []):
    if isinstance(ob.get("padding"), str):
        out.append("padding#%s" % ob.get("id"))
if not doc.get("general", {}).get("orthogonalprojection"):
    out.append("ortho-auto")
print("+".join(out) if out else "clean")
PYEOF
)
    # scene.json may live only inside the pkg; fall back to extracting it.
    if [ "$fixes" = "unparseable" ]; then record failed "scene.json unparseable"; exit 1; fi
    if [ -n "$fixes" ] && [ "$fixes" != "clean" ]; then record patched "$fixes (daemon self-heals)";
    else record ok "clean"; fi
  '';

  we-list = pkgs.writeShellScriptBin "we-list" ''
    we-sync-tiles >/dev/null 2>&1 || true
    dir="''${WE_DIR:-$HOME/Wallpaper-Engine}"
    pdir="$HOME/.cache/wallpaper-engine-patched"
    compat="$HOME/.cache/wallpaper-engine/compat.tsv"
    for d in "$dir"/*/; do
      [ -d "$d" ] || continue
      id=$(basename "$d")
      [ "$id" = "assets" ] && continue
      title=$(${pkgs.python3}/bin/python3 -c "import json; print(json.load(open('$d/project.json')).get('title','?'))" 2>/dev/null || echo "?")
      if [ -f "$d/scene.pkg" ]; then
        if [ -f "$pdir/$id/scene.json" ]; then t="scene+patched"; else t="scene"; fi
      elif [ -f "$d/index.html" ]; then t="web(unsupported)";
      else t="unknown"; fi
      cstat=$(grep "^$id"$'\t' "$compat" 2>/dev/null | tail -n1 | cut -f2 || true)
      [ -n "$cstat" ] && t="$t [$cstat]"
      printf '%s\t%s\t%s\n' "$id" "$t" "$title"
    done
  '';

  # we-add: download a Workshop scene by URL/ID, save to the library,
  # compat-check it, and apply it. Usage:
  #   we-add <url|id> [--no-apply] [--force] [--user NAME]
  # Steam login is interactive (Wallpaper Engine is paid; anonymous fails).
  we-add = pkgs.writeShellScriptBin "we-add" ''
    set -euo pipefail
    dir="''${WE_DIR:-$HOME/Wallpaper-Engine}"
    mkdir -p "$dir"
    id=""
    apply=1
    force=0
    user="''${WE_STEAM_USER:-}"
    while [ "$#" -gt 0 ]; do
      case "$1" in
        --no-apply) apply=0; shift ;;
        --force) force=1; shift ;;
        --user) user="$2"; shift 2 ;;
        --user=*) user="''${1#--user=}"; shift ;;
        -*) echo "unknown flag: $1" >&2; exit 2 ;;
        *)
          arg="$1"
          id=$(printf '%s' "$arg" | sed -E 's/^.*[?&]id=([0-9]+).*$/\1/;t;d' 2>/dev/null || true)
          [ -z "$id" ] && id=$(printf '%s' "$arg" | grep -oE '^[0-9]+$' || true)
          shift ;;
      esac
    done
    case "$id" in ""|*[!0-9]*) echo "usage: we-add <workshop-url-or-id> [--no-apply] [--force] [--user NAME]" >&2; exit 2 ;; esac
    if [ -d "$dir/$id" ] && [ "$force" -eq 0 ]; then
      echo "we-add: $id already in library; running compat check"
      we-compat "$id" || true
      [ "$apply" -eq 1 ] && exec we-on "$id"
      exit 0
    fi
    command -v steamcmd >/dev/null 2>&1 || { echo "we-add: steamcmd not installed (add it via packages.nix + switch)" >&2; exit 1; }
    if [ -z "$user" ]; then
      printf 'Steam username: '
      read -r user
      [ -n "$user" ] || { echo "we-add: username required (paid app, anonymous fails)" >&2; exit 1; }
    fi
    tmp="$HOME/.cache/wallpaper-engine/weadd-$id-$$"
    mkdir -p "$tmp"
    # NOTE: temp dir lives under $HOME, NOT /tmp: the nixpkgs steamcmd is a
    # bubblewrap FHS env whose /tmp is a private mount — a fresh /tmp dir is
    # invisible inside it ("Can't chdir to /tmp/...").
    trap 'rm -rf "$tmp"' EXIT
    echo "we-add: downloading $id via steamcmd (login $user; Guard code if asked)…"
    if ! steamcmd +force_install_dir "$tmp" +login "$user" +workshop_download_item 431960 "$id" +quit; then
      echo "we-add: steamcmd failed (bad login? Guard? not owned?)" >&2
      exit 1
    fi
    src="$tmp/steamapps/workshop/content/431960/$id"
    [ -d "$src" ] || { echo "we-add: download produced nothing at $src" >&2; exit 1; }
    rm -rf "$dir/$id"
    mkdir -p "$dir/$id"
    cp -a "$src"/. "$dir/$id"/
    echo "we-add: saved to $dir/$id"
    if ! we-compat "$id"; then
      echo "we-add: compat check failed — kept files for inspection; not applying" >&2
      exit 1
    fi
    [ "$apply" -eq 1 ] && exec we-on "$id"
    echo "we-add: done (not applied: --no-apply)"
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

  # we-doctor: update guard. Run after any ryoku update / nix flake update
  # (also runs automatically once per session, see the oneshot below) to
  # catch upstream changes that quietly break the Engine integration:
  #   1. the daemon must be our patched build (ExecStart = ryogami-we)
  #   2. hyprctl must be reachable from the unit's PATH (liveSlots needs it)
  #   3. the catalog must hold we-type entries (scanner wired)
  #   4. the daemon socket must answer (wall.outputs round-trip)
  # Failure => desktop notification + ~/.cache/wallpaper-engine/doctor.log.
  we-doctor = pkgs.writeShellScriptBin "we-doctor" ''
    set -uo pipefail
    log="$HOME/.cache/wallpaper-engine/doctor.log"
    mkdir -p "$(dirname "$log")"
    : > "$log"
    fail=0
    note() { echo "$1" | tee -a "$log"; }
    check() { # check <label> <command...>
      local label="$1"; shift
      if "$@" >/dev/null 2>&1; then
        note "ok   $label"
      else
        note "FAIL $label"
        fail=1
      fi
    }

    note "=== we-doctor $(date '+%F %T')"

    # 1. patched daemon build
    exe=$(systemctl --user show ryogami.service -p ExecStart --value 2>/dev/null | grep -o 'path=[^;]*' | head -n1 | cut -d= -f2-)
    if echo "$exe" | grep -q "ryogami-we"; then
      note "ok   daemon is the patched build"
    else
      note "FAIL daemon is not ryogami-we (got: ''${exe:-unset})"
      fail=1
    fi

    # 2. hyprctl reachable from the unit PATH (liveSlots dependency)
    hypr_ok=0
    while IFS= read -r p; do
      if [ -x "$p/hyprctl" ]; then hypr_ok=1; break; fi
    done < <(systemctl --user show ryogami.service -p Environment --value 2>/dev/null \
      | tr ' ' '\n' | sed -n 's/^PATH=//p' | tr ':' '\n')
    if [ "$hypr_ok" -eq 1 ]; then
      note "ok   hyprctl on daemon PATH"
    else
      note "FAIL hyprctl missing from ryogami unit PATH (scenes die on the preview still)"
      fail=1
    fi

    # 3. catalog holds we entries
    check "catalog has we entries" ${pkgs.python3}/bin/python3 -c "import json,glob,os; p=os.path.expanduser('~/.cache/ryogami/wallpaper/index.json'); d=json.load(open(p)) if os.path.exists(p) else {}; assert any(v.get('type')=='we' for v in d.values())"

    # 4. daemon socket round-trip
    check "daemon socket answers" ryogami wallpaper repaint

    if [ "$fail" -eq 1 ]; then
      note "result: BROKEN — details above"
      ${pkgs.libnotify}/bin/notify-send -u critical "Wallpaper Engine" "Integration check failed after update — run: we-doctor" 2>/dev/null || true
    else
      note "result: OK"
    fi
    exit "$fail"
  '';
in
{
  options.programs.wallpaper-engine = {
    enable = lib.mkEnableOption "Wallpaper Engine scenes via ryogami's native Engine provider";

    package = lib.mkPackageOption pkgs "linux-wallpaperengine" { };
  };

  config = lib.mkIf cfg.enable {
    assertions = [
      {
        assertion = ryokPkgs ? ryoku-ryogami;
        message = "programs.wallpaper-engine: ryoku has no packages for system ${pkgs.stdenv.hostPlatform.system} (only x86_64-linux is supported).";
      }
    ];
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
      we-doctor
      we-add
      we-compat
    ];

    # Backend + hyprctl on the daemon's PATH (the provider spawns the
    # backend per output; liveSlots() shells hyprctl to enumerate outputs).
    # Upstream 9925dc6 dropped hyprctl from runtimePackages (WM-provider
    # refactor), stranding Engine scenes on the preview still — declare the
    # dependency here so future runtimePackages churn cannot repeat that.
    systemd.user.services.ryogami.path = [
      cfg.package
      ryokPkgs.ryoku-hyprland
    ];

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

    # Update guard: one passive check per session (and on demand via
    # `we-doctor`) so upstream changes that break the integration surface
    # as a notification instead of a mystery.
    systemd.user.services.we-doctor = {
      description = "Wallpaper Engine integration check";
      after = [ "ryogami.service" "graphical-session.target" ];
      wantedBy = [ "graphical-session.target" ];
      serviceConfig = {
        Type = "oneshot";
        ExecStart = "${we-doctor}/bin/we-doctor";
      };
    };
  };
}

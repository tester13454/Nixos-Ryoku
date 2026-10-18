# pins — the pins.nix registry toolkit.
#
# Pins are self-contained modules in pins/<name>.nix (auto-imported by
# the pins.nix loader); pins-lock.nix (generated, committed) maps each
# pin's short source spec to a nixpkgs rev + tarball hash.
#
# SOURCE SPECS (expanded by `pins resolve`):
#   mesa-26.2.3        exact version
#   mesa-26.2 / mesa26 best match: highest 26.2.x / 26.x
#   mesa               latest
#   mesa-26.2*         FLOATING prefix — re-resolved on --refresh,
#                      gated by the pin's glibc-compat condition
#   mesa->=26.2  mesa-<27  mesa->=26.2-<26.3   bounds
#   nixpkgs@2026-09-19 date snapshot; nixpkgs/<rev> / URLs: passthrough
#
# CONDITION TYPES (see pins.nix for the preset sugar):
#   glibc-compat   { type; target = "hyprland"; dep = "mesa"; }
#   version-until  { type; pkg; min }   stale-path { type; pkg; path }
#   manual         never auto-removed; reported only
#
# Usage:
#   pins [check] [--pin NAME]   status; exit 0 all inactive, 1 some active, 2 error
#   pins apply [--pin NAME]     delete expired/disabled pins
#   pins list                   registry overview (eval-only, fast)
#   pins enable|disable NAME    flip a pin's master switch
#   pins remove NAME            delete a pin (file removal + lock regen)
#   pins add NAME [--source SPEC] [--condition-type TYPE] [--target T]
#        [--dep D] [--gate-pkg P] [--pkg P] [--min M] [--path P]
#        [--apply-pkg PKG] [--description D] [--yes]
#                               scaffold pins/NAME.nix (interactive when a
#                               tty and no --yes)
#   pins resolve [--refresh] [--force] [--re-resolve NAME]
#   pins migrate                 convert legacy marker blocks in pins.nix
#                               into pins/<name>.nix files
#   pins doctor [--save-baseline F] [--compare F] [--rca OLD NEW]
#                               smoke-test the running system (graphics
#                               stack, audio, PAM, critical services)
#
# Env: NIXIFIED_DIR (default $HOME/nixos), NIXIFIED_FLAKE (default nixos).
# GITHUB_TOKEN (optional) raises the resolver's GitHub API rate limit.
{
  lib,
  writeShellApplication,
  nix,
  binutils,
  coreutils,
  gnugrep,
  gnused,
  python3,
  vulkan-tools,
  procps,
  systemd,
}:
writeShellApplication {
  name = "pins";

  runtimeInputs = [
    nix
    binutils
    coreutils
    gnugrep
    gnused
    python3
    vulkan-tools
    procps
    systemd
  ];

  text = ''
    set -euo pipefail

    DIR="''${NIXIFIED_DIR:-$HOME/nixos}"
    FLAKE="''${NIXIFIED_FLAKE:-nixos}"
    PINS="$DIR/pins.nix"
    PINDIR="$DIR/pins"

    die() {
      echo "pins: $*" >&2
      exit 2
    }

    warn() {
      echo "pins: WARNING: $*" >&2
    }

    [ -d "$DIR" ] || die "flake directory not found: $DIR (set NIXIFIED_DIR)"
    [ -f "$DIR/flake.nix" ] || die "not a flake: $DIR/flake.nix missing"

    ROOT="$DIR#nixosConfigurations.$FLAKE"

    # Eval an attrpath from the nixosConfigurations root: "config.x.y" is
    # looked up under config, "pkgs.x.y" at the root (matches pins.nix docs).
    eval_path() {
      local p="$1"
      case "$p" in
        config.*) p="''${p#config.}"; nix eval --raw "$ROOT.config.$p" 2>/dev/null ;;
        pkgs.*)   p="''${p#pkgs.}";   nix eval --raw "$ROOT.pkgs.$p" 2>/dev/null ;;
        *)        nix eval --raw "$ROOT.$p" 2>/dev/null ;;
      esac
    }

    # Download/build a store path if it is not on disk yet.
    ensure_realised() {
      if [ ! -e "$1" ]; then
        nix build --no-link "$1" >/dev/null 2>&1 || nix-store -r "$1" >/dev/null
      fi
      [ -e "$1" ] || die "could not realise store path: $1"
    }

    # Highest GLIBC_X.Y symbol version required by the lib files matching
    # a glob under a package outPath (e.g. "lib/libgallium-*.so").
    pkg_max_glibc() {
      # $2 is an intentional glob (e.g. lib/libgallium-*.so)
      # shellcheck disable=SC2086
      objdump -T "$1"/$2 2>/dev/null \
        | grep -oE 'GLIBC_2\.[0-9]+' \
        | sed 's/^GLIBC_//' \
        | sort -uV \
        | tail -1
    }

    # Highest glibc store version pinned into an ELF's RUNPATH.
    elf_glibc() {
      readelf -d "$1" 2>/dev/null \
        | grep -oE 'glibc-[0-9]+\.[0-9]+' \
        | sed 's/^glibc-//' \
        | sort -uV \
        | tail -1
    }

    pin_names() {
      # A failed eval must be loud: "cannot evaluate" is an ERROR (exit 2),
      # not an empty registry. Previously a broken config crashed the JSON
      # parse, fell through to "no pins registered", and check exited 0 —
      # silently green on a broken evaluation.
      local out rc=0
      out="$(nix eval --json "$ROOT.config.myPins" --apply 'builtins.attrNames' 2>/dev/null)" || rc=$?
      [ "$rc" -eq 0 ] || die "cannot evaluate config.myPins — is the flake broken? (exit $rc)"
      echo "$out" | python3 -c 'import json,sys; print("\n".join(json.load(sys.stdin)))'
    }

    pin_enabled() {
      [ "$(nix eval "$ROOT.config.myPins.\"$1\".enable" 2>/dev/null || echo false)" = "true" ]
    }

    cond() {
      nix eval --raw "$ROOT.config.myPins.\"$1\".condition.\"$2\"" 2>/dev/null || true
    }

    # One-line lock summary for a pin (parsed straight from pins-lock.nix).
    lock_info() {
      local name="$1" lock="$DIR/pins-lock.nix"
      [ -f "$lock" ] || return 0
      python3 - "$lock" "$name" <<'PYEOF'
import re, sys
text = open(sys.argv[1]).read()
m = re.search(r"sources\.%s = \{(.*?)\};" % re.escape(sys.argv[2]), text, re.S)
if m:
    f = dict(re.findall(r'(\w+) = "([^"]*)";', m.group(1)))
    if f:
        print(f"    source: {f.get('resolvedVersion','?')} @ {f.get('rev','?')[:12]}"
              f" ({f.get('sourceDate','?')}) [{f.get('policy','?')}]")
PYEOF
    }

    # Evaluate one pin's condition. Prints ACTIVE or EXPIRED; errors die.
    eval_condition() {
      local name="$1" type
      type="$(cond "$name" type)"
      case "$type" in
        manual)
          echo "ACTIVE (manual)"
          ;;
        glibc-compat)
          local binpkg binpat deppkg depglob binout depout binfile glibc_bin glibc_dep
          binpkg="$(cond "$name" binaryPkg)"; [ -n "$binpkg" ] || die "pin $name: missing binaryPkg"
          binpat="$(cond "$name" binaryPattern)"; [ -n "$binpat" ] || die "pin $name: missing binaryPattern"
          deppkg="$(cond "$name" depPkg)"; [ -n "$deppkg" ] || die "pin $name: missing depPkg"
          depglob="$(cond "$name" depLibGlob)"; [ -n "$depglob" ] || die "pin $name: missing depLibGlob"
          binout="$(eval_path "$binpkg")" || die "pin $name: cannot evaluate $binpkg"
          ensure_realised "$binout"
          binfile=""
          for cand in $binpat; do
            [ -e "$binout/bin/$cand" ] && { binfile="$binout/bin/$cand"; break; }
          done
          [ -n "$binfile" ] || die "pin $name: no binary matching '$binpat' under $binout/bin"
          glibc_bin="$(elf_glibc "$binfile")"
          [ -n "$glibc_bin" ] || die "pin $name: no glibc store pin in RUNPATH of $binfile"
          depout="$(eval_path "$deppkg")" || die "pin $name: cannot evaluate $deppkg"
          ensure_realised "$depout"
          glibc_dep="$(pkg_max_glibc "$depout" "$depglob")"
          [ -n "$glibc_dep" ] || die "pin $name: no GLIBC symbols in $depout/$depglob"
          if [ "$(printf '%s\n' "$glibc_dep" "$glibc_bin" | sort -V | head -1)" = "$glibc_dep" ]; then
            echo "EXPIRED (dep needs glibc $glibc_dep, binary runs on $glibc_bin)"
          else
            echo "ACTIVE (dep needs glibc $glibc_dep, binary runs on $glibc_bin)"
          fi
          ;;
        version-until)
          local pkg min eff
          pkg="$(cond "$name" pkg)"; [ -n "$pkg" ] || die "pin $name: missing pkg"
          min="$(cond "$name" min)"; [ -n "$min" ] || die "pin $name: missing min"
          eff="$(eval_path "$pkg.version")" || die "pin $name: cannot evaluate $pkg.version"
          if [ "$eff" = "$min" ] || [ "$(printf '%s\n' "$eff" "$min" | sort -V | head -1)" = "$min" ]; then
            echo "EXPIRED (effective $eff >= until $min)"
          else
            echo "ACTIVE (effective $eff < until $min)"
          fi
          ;;
        stale-path)
          local pkg path eff
          pkg="$(cond "$name" pkg)"; [ -n "$pkg" ] || die "pin $name: missing pkg"
          path="$(cond "$name" path)"; [ -n "$path" ] || die "pin $name: missing path"
          eff="$(eval_path "$pkg.outPath")" || die "pin $name: cannot evaluate $pkg.outPath"
          if [ "$eff" = "$path" ]; then
            echo "ACTIVE (still the stale build)"
          else
            echo "EXPIRED (store path moved)"
          fi
          ;;
        *)
          die "pin $name: unknown condition type '$type'"
          ;;
      esac
    }

    # --- pin removal (file-based, legacy fallback) ---------------------

    has_legacy_markers() {
      grep -q "^ *# pin: $1 begin" "$PINS" 2>/dev/null
    }

    # Remove one pin: prefer deleting pins/NAME.nix; fall back to legacy
    # marker sed with a loud warning. Regenerates the lock afterwards.
    remove_pin() {
      local name="$1" file="$PINDIR/$1.nix"
      if [ -f "$file" ]; then
        cp "$file" "$BAK/$(basename "$file").bak"
        rm -f "$file"
        if [ -d "$DIR/.git" ]; then
          git -C "$DIR" rm -q --ignore-unmatch "pins/$name.nix" >/dev/null 2>&1 || true
        fi
        echo "pins: removed pins/$name.nix" >&2
      elif has_legacy_markers "$name"; then
        warn "pin $name uses LEGACY monolithic marker blocks in pins.nix"
        warn "legacy blocks are fragile — migrate with: pins migrate"
        sed -i "/pin: $name begin/,/pin: $name end/d" "$PINS"
        cp "$PINS" "$BAK/pins.nix.bak"
      else
        warn "pin $name has no pins/$name.nix and no marker blocks; skipping" 
        return 1
      fi
    }

    # Regenerate pins-lock.nix (drops entries of removed pins) + eval sanity.
    finalize_removal() {
      NIXIFIED_DIR="$DIR" NIXIFIED_FLAKE="$FLAKE" python3 ${./resolve.py} >/dev/null 2>&1 \
        || die "lock regeneration failed — run: pins resolve"
      nix eval --raw "$ROOT.config.system.build.toplevel.drvPath" >/dev/null \
        || die "post-removal evaluation failed — backups in $BAK"
      (cd "$DIR" && nix flake lock >/dev/null) || die "nix flake lock failed after removal"
    }

    BAK="''${XDG_CACHE_HOME:-$HOME/.cache}/pins"

    cmd="''${1:-check}"
    [ $# -gt 0 ] && shift

    case "$cmd" in
      check|apply)
        MODE="$cmd"
        PINFILTER=""
        while [ $# -gt 0 ]; do
          case "$1" in
            --pin)
              [ $# -ge 2 ] || die "--pin needs a name"
              PINFILTER="$2"; shift 2 ;;
            *) die "usage: pins $MODE [--pin NAME]" ;;
          esac
        done

        # A pin_names failure (broken flake eval) must be loud: swallowing
        # it here turned "cannot evaluate" into a green "no pins
        # registered". die exits 2 = evaluation error.
        NAMES="$(pin_names)" || die "cannot evaluate config.myPins — is the flake broken?"
        if [ -z "$NAMES" ]; then
          echo "pins: no pins registered" >&2
          exit 0
        fi

        declare -a REMOVABLE=()
        ANY_ACTIVE=0
        while IFS= read -r name; do
          [ -n "$name" ] || continue
          if [ -n "$PINFILTER" ] && [ "$name" != "$PINFILTER" ]; then continue; fi
          STATUS="$(eval_condition "$name")"
          if ! pin_enabled "$name"; then
            STATUS="EXPIRED (disabled — applies nothing)"
          fi
          echo "pin $name: $STATUS"
          lock_info "$name" || true
          case "$STATUS" in
            EXPIRED*) REMOVABLE+=("$name") ;;
            ACTIVE*) ANY_ACTIVE=1 ;;
          esac
        done <<< "$NAMES"

        if [ "$MODE" = "check" ]; then
          if [ "''${#REMOVABLE[@]}" -gt 0 ]; then
            echo "pins: removable pins: ''${REMOVABLE[*]} (run 'pins apply')" >&2
          fi
          if [ "$ANY_ACTIVE" -eq 1 ]; then
            exit 1
          fi
          exit 0
        fi

        if [ "''${#REMOVABLE[@]}" -eq 0 ]; then
          echo "pins: nothing to remove" >&2
          exit 0
        fi

        mkdir -p "$BAK"
        cp "$PINS" "$BAK/pins.nix.bak"

        REMOVED=()
        for name in "''${REMOVABLE[@]}"; do
          if remove_pin "$name"; then
            REMOVED+=("$name")
          fi
        done

        if [ "''${#REMOVED[@]}" -eq 0 ]; then
          echo "pins: nothing removable found; files untouched" >&2
          exit 0
        fi

        finalize_removal

        echo "pins: removed pins: ''${REMOVED[*]}" >&2
        echo "pins: backups in $BAK — run 'nixified switch' or 'nixified boot' to activate." >&2
        exit 0
        ;;

      list)
        LIST_JSON="$(nix eval --json "$ROOT.config.myPins" --apply \
          'builtins.mapAttrs (n: p: { inherit (p) enable source; type = p.condition.type or "none"; })' \
          2>/dev/null)" || die "cannot evaluate config.myPins"
        python3 - "$LIST_JSON" <<'PYEOF'
import json, sys
pins = json.loads(sys.argv[1])
if not pins:
    print("no pins registered")
    raise SystemExit
for n in sorted(pins):
    p = pins[n]
    state = "on " if p["enable"] else "off"
    pol = "float" if p["source"].endswith("*") else "fixed"
    src = p["source"] or "(hand-written)"
    print(f"{n:24} [{state}] {p['type']:14} {src} ({pol})")
PYEOF
        ;;

      enable|disable)
        NAME="''${1:-}"
        [ -n "$NAME" ] || die "usage: pins $cmd NAME"
        FILE="$PINDIR/$NAME.nix"
        WANT="true"; [ "$cmd" = "disable" ] && WANT="false"
        if [ -f "$FILE" ]; then
          if ! grep -qE '^\s*enable = (true|false);' "$FILE"; then
            die "$FILE has no explicit 'enable =' line — add one to use pins enable/disable"
          fi
          cp "$FILE" "$BAK/$NAME.bak" 2>/dev/null || { mkdir -p "$BAK"; cp "$FILE" "$BAK/$NAME.bak"; }
          sed -i -E "0,/enable = (true|false);/s//enable = $WANT;/" "$FILE"
          echo "pins: $NAME -> enable = $WANT" >&2
          [ "$WANT" = "false" ] && warn "a disabled pin applies nothing and is removable via 'pins apply'"
        elif has_legacy_markers "$NAME"; then
          die "$NAME is a LEGACY marker-block pin — edit pins.nix by hand or run: pins migrate"
        else
          die "no pin named $NAME (looked for $FILE)"
        fi
        ;;

      remove)
        NAME="''${1:-}"
        [ -n "$NAME" ] || die "usage: pins remove NAME"
        mkdir -p "$BAK"
        if [ -f "$PINDIR/$NAME.nix" ] || has_legacy_markers "$NAME"; then
          remove_pin "$NAME"
          finalize_removal
          echo "pins: $NAME removed; lock regenerated" >&2
        else
          die "no pin named $NAME (no pins/$NAME.nix, no marker blocks)"
        fi
        ;;

      add)
        NAME=""; SPEC=""; CONDTYPE=""; TARGET=""; DEP=""; GATEPKG=""
        APPLYPKG=""; DESC=""; PKGP=""; MIN=""; PATHV=""; ASSUME_YES=0
        while [ $# -gt 0 ]; do
          case "$1" in
            --source) SPEC="$2"; shift 2 ;;
            --condition-type) CONDTYPE="$2"; shift 2 ;;
            --target) TARGET="$2"; shift 2 ;;
            --dep) DEP="$2"; shift 2 ;;
            --gate-pkg) GATEPKG="$2"; shift 2 ;;
            --apply-pkg) APPLYPKG="$2"; shift 2 ;;
            --description) DESC="$2"; shift 2 ;;
            --pkg) PKGP="$2"; shift 2 ;;
            --min) MIN="$2"; shift 2 ;;
            --path) PATHV="$2"; shift 2 ;;
            --yes) ASSUME_YES=1; shift ;;
            --*) die "unknown flag $1" ;;
            *)
              if [ -z "$NAME" ]; then NAME="$1"; else die "unexpected argument: $1"; fi
              shift ;;
          esac
        done
        [ -n "$NAME" ] || die "usage: pins add NAME --source SPEC [flags] (run 'pins help add' for all)"

        # Interactive fill-in when attached to a terminal and not --yes.
        if [ "$ASSUME_YES" -eq 0 ] && [ -t 0 ] && [ -t 1 ]; then
          if [ -z "$SPEC" ]; then
            read -r -p "source spec (e.g. mesa-26.2.3, mesa-26.2*): " SPEC
          fi
          if [ -z "$CONDTYPE" ]; then
            read -r -p "condition type [glibc-compat/version-until/stale-path/manual] (default glibc-compat): " CONDTYPE
            CONDTYPE="''${CONDTYPE:-glibc-compat}"
          fi
          case "$CONDTYPE" in
            glibc-compat)
              [ -z "$TARGET" ] && read -r -p "target binary [hyprland]: " TARGET
              TARGET="''${TARGET:-hyprland}"
              [ -z "$DEP" ] && read -r -p "dependency package [mesa]: " DEP
              DEP="''${DEP:-mesa}"
              ;;
            version-until)
              [ -z "$PKGP" ] && read -r -p "pkg attrpath: " PKGP
              [ -z "$MIN" ] && read -r -p "until version: " MIN
              ;;
            stale-path)
              [ -z "$PKGP" ] && read -r -p "pkg attrpath: " PKGP
              [ -z "$PATHV" ] && read -r -p "stale outPath: " PATHV
              ;;
          esac
          if [ -z "$APPLYPKG" ]; then
            read -r -p "apply template [mesa] (empty = TODO comment): " APPLYPKG
          fi
        fi

        [ -n "$SPEC" ] || die "a --source spec is required"
        CONDTYPE="''${CONDTYPE:-manual}"
        if [ "$CONDTYPE" = "glibc-compat" ] && { [ -z "$TARGET" ] || [ -z "$DEP" ]; }; then
          die "glibc-compat needs --target and --dep (or interactive mode)"
        fi
        if [ "$CONDTYPE" = "version-until" ] && { [ -z "$PKGP" ] || [ -z "$MIN" ]; }; then
          die "version-until needs --pkg and --min"
        fi
        if [ "$CONDTYPE" = "stale-path" ] && { [ -z "$PKGP" ] || [ -z "$PATHV" ]; }; then
          die "stale-path needs --pkg and --path"
        fi

        [ -d "$PINDIR" ] || mkdir -p "$PINDIR"
        [ -f "$PINDIR/$NAME.nix" ] && die "pins/$NAME.nix already exists"
        mkdir -p "$BAK"

        python3 - "$PINDIR/$NAME.nix" "$NAME" "$SPEC" "$CONDTYPE" "$TARGET" "$DEP" \
          "$GATEPKG" "$APPLYPKG" "$DESC" "$PKGP" "$MIN" "$PATHV" <<'PYEOF'
import sys
(outfile, name, spec, condtype, target, dep,
 gatepkg, applypkg, desc, pkgp, minv, pathv) = sys.argv[1:13]

cond_lines = []
if condtype == "glibc-compat":
    cond_lines = [
        "        condition = {",
        '          type = "glibc-compat";',
        f'          target = "{target}";',
        f'          dep = "{dep}";',
        "        };",
    ]
elif condtype == "version-until":
    cond_lines = [
        "        condition = {",
        '          type = "version-until";',
        f'          pkg = "{pkgp}";',
        f'          min = "{minv}";',
        "        };",
    ]
elif condtype == "stale-path":
    cond_lines = [
        "        condition = {",
        '          type = "stale-path";',
        f'          pkg = "{pkgp}";',
        f'          path = "{pathv}";',
        "        };",
    ]
else:
    cond_lines = [
        "        condition = {",
        '          type = "manual";',
        "        };",
    ]

apply_lines = None
if applypkg == "mesa":
    apply_lines = [
        "      hardware.graphics.package = source.mesa;",
        "      hardware.graphics.package32 = source.pkgsi686Linux.mesa;",
    ]
elif applypkg:
    sys.exit(f"pins: no apply template for '{applypkg}' (known: mesa); "
             f"re-run without --apply-pkg and wire the overrides by hand")
if apply_lines is None:
    apply_lines = [
        "      # TODO: the overrides this pin forces while enabled",
        "      # (see pins/mesa-glibc.nix for an example)",
    ]

desc = desc or f"{name} pin (created by pins add)"

out = [
    f"# pins/{name}.nix — managed by the pins toolkit.",
    "{ config, lib, pkgs, ... }:",
    "",
    "let",
    f"  lock = (import ../pins-lock.nix).sources.{name}",
    f'    or (throw "pin {name}: no lock entry — run: pins resolve");',
    "",
    "  source = import (builtins.fetchTarball {",
    "    inherit (lock) url sha256;",
    "  }) { inherit (pkgs.stdenv.hostPlatform) system; config.allowUnfree = true; };",
    "in",
    "{",
    "  config = lib.mkMerge [",
    "    {",
    f"      myPins.{name} = {{",
    "        enable = true;",
    f'        description = "{desc}";',
    f'        source = "{spec}";',
]
if gatepkg:
    out.append(f'        gatePkg = "{gatepkg}";')
out += cond_lines
out += [
    "      };",
    "    }",
    "",
    f"    (lib.mkIf config.myPins.{name}.enable {{",
]
out += apply_lines
out += [
    "    })",
    "  ];",
    "}",
]
open(outfile, "w").write("\n".join(out) + "\n")
print(f"pins: wrote {outfile}")
PYEOF

        if [ -d "$DIR/.git" ]; then
          git -C "$DIR" add "pins/$NAME.nix" >/dev/null 2>&1 || true
        fi
        echo "pins: next: pins resolve   # expands '$SPEC' into pins-lock.nix" >&2
        if [ "$ASSUME_YES" -eq 1 ]; then
          NIXIFIED_DIR="$DIR" NIXIFIED_FLAKE="$FLAKE" python3 ${./resolve.py}
        fi
        ;;

      resolve)
        NIXIFIED_DIR="$DIR" NIXIFIED_FLAKE="$FLAKE" exec python3 ${./resolve.py} "$@"
        ;;

      migrate)
        [ -f "$PINS" ] || die "pins registry not found: $PINS"
        NIXIFIED_DIR="$DIR" NIXIFIED_FLAKE="$FLAKE" python3 ${./migrate.py}
        ;;

      doctor)
        NIXIFIED_DIR="$DIR" NIXIFIED_FLAKE="$FLAKE" exec python3 ${./doctor.py} "$@"
        ;;

      help|-h|--help)
        cat >&2 <<'USAGE'
usage: pins [check] [--pin NAME]    status of all pins
       pins apply [--pin NAME]       remove expired/disabled pins
       pins list                     registry overview
       pins enable|disable NAME      flip a pin's master switch
       pins remove NAME               delete a pin + regenerate the lock
       pins add NAME --source SPEC [--condition-type TYPE] [--target T]
            [--dep D] [--gate-pkg P] [--apply-pkg PKG] [--pkg P] [--min M]
            [--path P] [--description D] [--yes]
       pins resolve [--refresh] [--force] [--re-resolve NAME]
       pins migrate                   legacy marker blocks -> pins/*.nix
       pins doctor [--save-baseline F] [--compare F] [--rca OLD NEW]
                   [--json] [--only a,b] [--skip a,b]

source specs: mesa-26.2.3 | mesa-26.2 | mesa26 | mesa | mesa-26.2*
              mesa->=26.2 | mesa-<27 | mesa->=26.2-<26.3
              nixpkgs@2026-09-19 | nixpkgs/<rev> | https://...
USAGE
        ;;
      *)
        die "unknown command '$cmd' (try: pins help)"
        ;;
    esac
  '';

  meta = with lib; {
    description = "pins.nix registry toolkit: check, apply, resolve, add, list, migrate, doctor";
    license = licenses.mit;
    platforms = platforms.linux;
    maintainers = [ ];
    mainProgram = "pins";
  };
}

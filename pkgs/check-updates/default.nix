# check-updates — upstream version checker + auto-bumper for locally
# packaged software (pkgs/<name>/) that tracks an external source.
#
# This is the complement to check-pins: pins hold backgrades on purpose;
# these are packages we vendor locally because nixpkgs lags or the
# upstream URL broke. Each registry line:
#
#   name|flake-pkg-attr|nix-file|probe-type|url-template
#
# probe types:
#   urlprobe       HEAD-probe the url template ({v} = version); the CDN
#                  answers 200 for existing files (genymotion's answers
#                  403 for removed/missing ones — 200 is the only "exists"
#                  signal). Candidates are generated from the current
#                  version (patch +1..5, minor +1..3, major +1).
#   gitlab-archive same probing against a GitLab -/archive/{v}/ tarball.
#   redirect       For version-agnostic URLs: HEAD-probe the url (no {v});
#                  the server 303-redirects to the current build and the
#                  Location header names its version
#                  (.../Builds/<flavor>/<version>/...). The current
#                  upstream version is read from the redirect target, so
#                  --apply prefetches the same URL for the new hash. Used
#                  for Epic's launcher CDN.
#
# Usage:
#   check-updates            report; exit 0 up-to-date, 1 updates found, 2 error
#   check-updates --apply    bump version + hashes automatically:
#                            - prefetch the new source and rewrite the
#                              version/hash lines,
#                            - then build the package and auto-fix any
#                              fixed-output hash mismatch (e.g. npmDepsHash)
#                              by parsing "specified/got" from the log,
#                            - leave git changes uncommitted.
#   check-updates --only <name>
#                            restrict both modes to one registry entry (the
#                            unattended per-package timers use this).
#
# Env: NIXIFIED_DIR (default $HOME/nixos), NIXIFIED_FLAKE (default nixos).
{
  lib,
  writeShellApplication,
  nix,
  curl,
  coreutils,
  gnugrep,
  gnused,
}:
writeShellApplication {
  name = "check-updates";

  runtimeInputs = [ nix curl coreutils gnugrep gnused ];

  text = ''
    set -euo pipefail

    DIR="''${NIXIFIED_DIR:-$HOME/nixos}"
    FLAKE="''${NIXIFIED_FLAKE:-nixos}"

    MODE="check"
    ONLY=""
    while [ "$#" -gt 0 ]; do
      case "$1" in
        --check) MODE="check" ;;
        --apply) MODE="apply" ;;
        --only)
          shift
          ONLY="''${1:-}"
          [ -n "$ONLY" ] || { echo "usage: check-updates [--check|--apply] [--only <name>]" >&2; exit 2; }
          ;;
        --only=*) ONLY="''${1#--only=}" ;;
        *) echo "usage: check-updates [--check|--apply] [--only <name>]" >&2; exit 2 ;;
      esac
      shift
    done

    [ -d "$DIR" ] || { echo "check-updates: flake dir not found: $DIR" >&2; exit 2; }

    # name|pkg-attr|nix-file|probe-type|url-template
    REGISTRY=(
      "genymotion|genymotion|pkgs/genymotion/genymotion.nix|urlprobe|https://dl.genymotion.com/releases/genymotion-{v}/genymotion-{v}-linux_x64.run"
      "tiktok-desktop|tiktok-desktop|pkgs/tiktok-desktop/default.nix|gitlab-archive|https://gitlab.com/linuxbombay/tiktok/application/-/archive/{v}/application-{v}.tar.bz2"
      "epic-games-launcher|epic-games-launcher|pkgs/epic-games-launcher/default.nix|redirect|https://launcher-public-service-prod06.ol.epicgames.com/launcher/api/installer/download/EpicGamesLauncher-x86_64.AppImage"
    )

    url_exists() {
      # HEAD probe; only 200 counts (CDNs vary on "missing" codes: 403/404)
      [ "$(curl -s -o /dev/null -w "%{http_code}" -I --max-time 20 "''${1//\{v\}/$2}")" = "200" ]
    }

    gen_candidates() {
      # a.b.c -> plausible next releases, newest last
      local a=$1 b=$2 c=$3 i j
      for i in 1 2 3 4 5; do echo "$a.$b.$((c + i))"; done
      for j in 1 2 3; do echo "$a.$((b + j)).0"; done
      echo "$((a + 1)).0.0"
    }

    # $1 probe type, $2 template/url, $3 current version -> newest upstream version (or "")
    latest_upstream() {
      local best=""
      case "$1" in
        # redirect: version-agnostic URL. The server 303-redirects to the
        # current build and the Location header names its version
        # (.../Builds/<flavor>/<version>/...); the URL-encoding hides the
        # "+" of the version's git-hash suffix as %2B. A HEAD is enough —
        # nothing is downloaded.
        redirect)
          local loc
          loc="$(curl -sI --max-time 20 "$2" | tr -d '\r' \
            | grep -im1 '^location:' \
            | sed -e 's/^[Ll]ocation:[[:space:]]*//' -e 's/%2B/+/g')"
          best="$(printf '%s' "$loc" | grep -oE 'Builds/[^/]+/[^/]+/' | cut -d/ -f3)"
          ;;
        # urlprobe / gitlab-archive: HEAD-probe the {v}-templated URL for
        # plausible next versions; the highest existing one wins.
        *)
          local a b c cand
          IFS=. read -r a b c <<< "$3"
          for cand in $(gen_candidates "$a" "$b" "$c" | sort -uV); do
            if url_exists "$2" "$cand"; then best="$cand"; fi
          done
          ;;
      esac
      printf '%s' "$best"
    }

    current_version() {
      grep -m1 -oE 'version = "[^"]+"' "$DIR/$1" | cut -d'"' -f2
    }

    # Attempt to build a package; if a fixed-output hash mismatches, rewrite
    # the specified hash to the got one in the nix file and retry (max 3x).
    build_fix_hashes() {
      local attr="$1" file="$2" attempt out log spec got
      for attempt in 1 2 3; do
        if out="$(nix build --no-link --print-out-paths "$DIR#nixosConfigurations.$FLAKE.pkgs.$attr" 2>&1)"; then
          printf '%s\n' "$out" | tail -1
          return 0
        fi
        log="$out"
        spec="$(printf '%s\n' "$log" | grep -oE 'specified:[[:space:]]*sha256-[A-Za-z0-9+/=]+' | head -1 | sed 's/specified:[[:space:]]*//')"
        got="$(printf '%s\n' "$log" | grep -oE 'got:[[:space:]]*sha256-[A-Za-z0-9+/=]+' | head -1 | sed 's/got:[[:space:]]*//')"
        if [ -z "$spec" ] || [ -z "$got" ]; then
          echo "check-updates: $attr: build failed (non-hash error); last output:" >&2
          printf '%s\n' "$log" | tail -5 >&2
          return 1
        fi
        echo "check-updates: $attr: fixing hash mismatch ($spec -> $got), attempt $attempt" >&2
        sed -i "s|$spec|$got|g" "$DIR/$file"
      done
      echo "check-updates: $attr: hash still mismatching after 3 fixes" >&2
      return 1
    }

    FOUND=0
    OUTDATED=()
    entry() {
      local line="$1" name attr file tmpl cur new
      IFS='|' read -r name attr file ptype tmpl <<< "$line"
      [ -z "$ONLY" ] || [ "$name" = "$ONLY" ] || return 0
      cur="$(current_version "$file")" || { echo "check-updates: $name: no version line in $file" >&2; return 0; }
      new="$(latest_upstream "$ptype" "$tmpl" "$cur")"
      if [ -z "$new" ] || [ "$new" = "$cur" ]; then
        echo "check-updates: $name: up to date ($cur)"
      else
        echo "check-updates: $name: UPDATE available $cur -> $new"
        FOUND=1
        OUTDATED+=("$name|$attr|$file|$new|$tmpl")
      fi
    }

    for line in "''${REGISTRY[@]}"; do entry "$line"; done

    if [ "$MODE" = "check" ]; then
      if [ "$FOUND" -eq 1 ]; then
        echo "check-updates: updates available (run 'check-updates --apply')" >&2
        exit 1
      fi
      exit 0
    fi

    if [ "''${#OUTDATED[@]}" -eq 0 ]; then
      echo "check-updates: nothing to apply" >&2
      exit 0
    fi

    BAK="''${XDG_CACHE_HOME:-$HOME/.cache}/check-updates"
    mkdir -p "$BAK"

    for line in "''${OUTDATED[@]}"; do
      IFS='|' read -r name attr file new tmpl <<< "$line"
      cur="$(current_version "$file")"
      cp "$DIR/$file" "$BAK/$(basename "$file").bak"
      # Fetch the new source hash up front (fetchurl/sha256 style lines).
      if newhash="$(nix-prefetch-url "''${tmpl//\{v\}/$new}" 2>/dev/null)"; then
        sri="$(nix hash convert --to sri "sha256:$newhash")"
        sed -i "s|$cur|$new|; s|hash = \"sha256-[A-Za-z0-9+/=]*\";|hash = \"$sri\";|; s|sha256 = \"sha256-[A-Za-z0-9+/=]*\";|sha256 = \"$sri\";|" "$DIR/$file"
        echo "check-updates: $name: bumped $cur -> $new (source hash updated)" >&2
      else
        sed -i "0,/version = \"$cur\"/s||version = \"$new\"|" "$DIR/$file"
        echo "check-updates: $name: bumped $cur -> $new (hash prefetch failed; hash-fix loop will correct)" >&2
      fi
      if build_fix_hashes "$attr" "$file"; then
        echo "check-updates: $name: build OK at $new" >&2
      else
        echo "check-updates: $name: bump left UNVERIFIED — review $DIR/$file (backup in ~/.cache/check-updates)" >&2
      fi
    done
    exit 0
  '';

  meta = with lib; {
    description = "Checks locally packaged software (pkgs/*) for upstream updates; --apply bumps version + hashes";
    license = licenses.mit;
    platforms = platforms.linux;
    maintainers = [ ];
    mainProgram = "check-updates";
  };
}

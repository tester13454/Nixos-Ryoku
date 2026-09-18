{ lib
, writeShellApplication
, nix
, git
, openssh
, nixos-rebuild
}:

writeShellApplication {
  name = "nixified";

  runtimeInputs = [ nix git openssh nixos-rebuild ];

  text = ''
    set -euo pipefail

    DIR="''${NIXIFIED_DIR:-/home/mst/nixos}"
    FLAKE="''${NIXIFIED_FLAKE:-nixos}"
    TARGET="$DIR#$FLAKE"

    usage() {
      cat >&2 <<USAGE
    Usage: nixified <command> [options]

      nixified update [flake-args] [-- rebuild-args]
        nix flake update + sudo nixos-rebuild switch + git commit + git push + clean
        Flags before '--' go to 'nix flake update'.
        Flags after  '--' go to 'nixos-rebuild switch'.
        With no '--', extra args go to 'nixos-rebuild switch'.
        Env: NIXIFIED_DIR (default /home/mst/nixos)
             NIXIFIED_FLAKE (default nixos)
             NIXIFIED_NO_COMMIT=1  skip commit+push
             NIXIFIED_NO_PUSH=1    commit but don't push
             NIXIFIED_NO_CLEAN=1   skip prune/gc/optimise step
             NIXIFIED_KEEP_GENERATIONS=N  generations to keep (default 3)
             NIXIFIED_ADD_UNTRACKED=1  'git add -A' instead of tracked-only
             NIXIFIED_MSG="custom message"  override commit message

      nixified clean
        delete all generations except the last N (system + user profiles),
        then 'nix store gc' + 'nix store optimise'.
        Env: NIXIFIED_KEEP_GENERATIONS=N (default 3)

      nixified switch [-- rebuild-args | rebuild-args]
        sudo nixos-rebuild switch --flake $TARGET [args] (no flake update, no commit)
      nixified boot [-- rebuild-args | rebuild-args]
        sudo nixos-rebuild boot --flake $TARGET [args]
      nixified check [flake-args]
        nix flake check $DIR [args]
      nixified diff
        git -C $DIR status + diff --stat
    USAGE
    }

    # Split argv on the first '--': left -> flake args, right -> rebuild args.
    # If no '--', everything is a rebuild arg (most common: --show-trace).
    split_on_dashdash() {
      FLAKE_ARGS=()
      REBUILD_ARGS=()
      _seen_dashdash=0
      for _a in "$@"; do
        if [ "$_seen_dashdash" -eq 0 ] && [ "$_a" = "--" ]; then
          _seen_dashdash=1
        elif [ "$_seen_dashdash" -eq 0 ]; then
          FLAKE_ARGS+=("$_a")
        else
          REBUILD_ARGS+=("$_a")
        fi
      done
      # No '--' seen: treat all input as rebuild args (flake update runs bare).
      if [ "$_seen_dashdash" -eq 0 ]; then
        REBUILD_ARGS=("''${FLAKE_ARGS[@]}")
        FLAKE_ARGS=()
      fi
    }

    require_dir() {
      if [ ! -d "$DIR" ]; then
        echo "nixified: directory not found: $DIR (set NIXIFIED_DIR)" >&2
        exit 1
      fi
      cd "$DIR"
    }

    commit_and_push() {
      if [ "''${NIXIFIED_NO_COMMIT:-0}" = "1" ]; then
        echo "nixified: NIXIFIED_NO_COMMIT=1, skipping commit" >&2
        return 0
      fi
      if [ ! -d "$DIR/.git" ]; then
        echo "nixified: not a git repo ($DIR), skipping commit" >&2
        return 0
      fi
      # Best-judgement scope: flake.lock + all *tracked* modifications.
      # Untracked files (downloads, secrets, scratch) are left alone unless
      # NIXIFIED_ADD_UNTRACKED=1 explicitly opts into 'git add -A'.
      git add flake.lock 2>/dev/null || true
      if [ "''${NIXIFIED_ADD_UNTRACKED:-0}" = "1" ]; then
        git add -A
      else
        git add -u
      fi
      if git diff --cached --quiet; then
        echo "nixified: nothing to commit, skipping" >&2
        return 0
      fi
      _msg="''${NIXIFIED_MSG:-chore(flake): update $(date -u +%F)}"
      git commit -m "$_msg"
      if [ "''${NIXIFIED_NO_PUSH:-0}" = "1" ]; then
        echo "nixified: NIXIFIED_NO_PUSH=1, skipping push" >&2
        return 0
      fi
      # shellcheck disable=SC2086
      git push ''${NIXIFIED_PUSH_ARGS:-}
    }

    cmd_update() {
      split_on_dashdash "$@"
      require_dir
      sudo -v
      echo "==> nix flake update (''${FLAKE_ARGS[*]:-defaults})" >&2
      nix flake update "''${FLAKE_ARGS[@]}"
      echo "==> sudo nixos-rebuild switch --flake $TARGET ''${REBUILD_ARGS[*]}" >&2
      sudo nixos-rebuild switch --flake "$TARGET" "''${REBUILD_ARGS[@]}"
      commit_and_push
      if [ "''${NIXIFIED_NO_CLEAN:-0}" = "1" ]; then
        echo "nixified: NIXIFIED_NO_CLEAN=1, skipping clean" >&2
      else
        cmd_clean
      fi
      echo "==> done" >&2
    }

    cmd_switch() {
      require_dir
      sudo -v
      # Accept both 'nixified switch --show-trace' and 'nixified switch -- --show-trace'
      if [ "''${1:-}" = "--" ]; then shift; fi
      echo "==> sudo nixos-rebuild switch --flake $TARGET $*" >&2
      sudo nixos-rebuild switch --flake "$TARGET" "$@"
    }

    cmd_boot() {
      require_dir
      sudo -v
      if [ "''${1:-}" = "--" ]; then shift; fi
      echo "==> sudo nixos-rebuild boot --flake $TARGET $*" >&2
      sudo nixos-rebuild boot --flake "$TARGET" "$@"
    }

    cmd_check() {
      require_dir
      nix flake check "$DIR" "$@"
    }

    cmd_diff() {
      require_dir
      git status --short --branch
      git diff --stat
    }

    cmd_clean() {
      _keep="''${NIXIFIED_KEEP_GENERATIONS:-3}"
      sudo -v
      echo "==> pruning generations (keeping last $_keep)" >&2
      sudo nix-env -p /nix/var/nix/profiles/system --delete-generations "+$_keep"
      if [ -e "$HOME/.nix-profile" ] || [ -L "$HOME/.nix-profile" ]; then
        # Declarative-only setups may have an empty user profile; never fatal.
        nix-env --delete-generations "+$_keep" || true
      else
        echo "nixified: no user profile at $HOME/.nix-profile, skipping" >&2
      fi
      echo "==> collecting dead store paths" >&2
      sudo nix store gc
      echo "==> optimising store (hardlink identical files)" >&2
      sudo nix store optimise
      echo "==> clean done" >&2
    }

    case "''${1:-}" in
      update) shift; cmd_update "$@" ;;
      switch) shift; cmd_switch "$@" ;;
      boot) shift; cmd_boot "$@" ;;
      check) shift; cmd_check "$@" ;;
      diff|status) shift; cmd_diff "$@" ;;
      clean|gc) shift; cmd_clean "$@" ;;
      -h|--help|help|"") usage; [ -z "''${1:-}" ] && exit 1 || exit 0 ;;
      *) echo "nixified: unknown command '$1'" >&2; usage; exit 1 ;;
    esac
  '';

  meta = with lib; {
    description = "NixOS flake helper: update + rebuild switch + git commit/push + store clean in one command";
    license = licenses.mit;
    platforms = platforms.linux;
    maintainers = [ ];
    mainProgram = "nixified";
  };
}

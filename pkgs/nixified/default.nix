{ lib
, pkgs
, writeShellApplication
, nix
, git
, openssh
, coreutils
, nixos-rebuild
  # Toolkit deps. In hosts these resolve to the overlay's builds; in the
  # standalone packages output (no overlay) they build from source.
, pins ? pkgs.callPackage ../pins { }
, check-updates ? pkgs.callPackage ../check-updates { }
}:

writeShellApplication {
  name = "nixified";

  runtimeInputs = [ nix git openssh coreutils nixos-rebuild pins check-updates ];

  text = ''
    set -euo pipefail

    DIR="''${NIXIFIED_DIR:-$HOME/nixos}"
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
        Env: NIXIFIED_DIR (default $HOME/nixos)
             NIXIFIED_FLAKE (default nixos)
             NIXIFIED_NO_COMMIT=1  skip commit+push
             NIXIFIED_NO_PUSH=1    commit but don't push
             NIXIFIED_NO_CLEAN=1   skip prune/gc/optimise step
             NIXIFIED_NO_SIGN=1    skip re-signing the Secure Boot boot chain after switch/boot
             NIXIFIED_KEEP_GENERATIONS=N  generations to keep (default 3)
             NIXIFIED_ADD_UNTRACKED=1  'git add -A' instead of tracked-only
             NIXIFIED_MSG="custom message"  override commit message
             NIXIFIED_PINS_AUTO=0    skip the pins guard after update
             NIXIFIED_PINS_RESOLVE=1  re-resolve floating pins after update (network)
             NIXIFIED_DOCTOR=0       skip pins doctor pre/post-update smoke tests
             NIXIFIED_DOCTOR_TIMEOUT=N  hard deadline (s) for the pre-update baseline (default 300)
             NIXIFIED_AUTO_ROLLBACK=1  roll back without prompting when doctor fails
              NIXIFIED_COMMIT_AFTER_ROLLBACK=1  commit even after a rollback
              NIXIFIED_COMMIT_DESPITE_FAILURES=1  commit even when the doctor found regressions and no rollback was done
              NIXIFIED_UPDATES_AUTO=1  also auto-apply upstream version bumps (default: report only)
              NIXIFIED_REPAIR=0  never offer the AI repair agent on failure
              NIXIFIED_REPAIR_AUTO=1  launch the repair agent without prompting
              NIXIFIED_REPAIR_MODEL=p/m  model for the repair agent
              NIXIFIED_REPAIR_MAX_ROUNDS=N  agent iterations before giving up (default 3)

      nixified repair [logfile]
        run the AI repair orchestrator (nix-repair) against a captured
        failure log (default: the newest in
        ~/.local/state/nixified/failed-updates/)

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
      nixified pin …
        passthrough to the pins toolkit (check/apply/resolve/add/list/
        enable/disable/remove/migrate/doctor — see: pins help)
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

    # Offer the AI repair agent after a captured failure. Conventions:
    # [ -t 0 ] guard (non-interactive never blocks), default N, and a
    # hard off-switch (NIXIFIED_REPAIR=0). The orchestrator (nix-repair)
    # owns everything from the shadow worktree to the verified merge; on
    # its success the update flow resumes with the commit step so the fix
    # is pushed like any other update.
    maybe_repair() {
      local log="$1"
      [ "''${NIXIFIED_REPAIR:-1}" = "0" ] && return 0
      command -v nix-repair >/dev/null 2>&1 || return 0
      local go=0
      if [ "''${NIXIFIED_REPAIR_AUTO:-0}" = "1" ]; then
        go=1
      elif [ -t 0 ]; then
        local ans=""
        read -r -p "nixified: automatically repair with the AI agent? [y/N] " ans
        case "''${ans:-}" in y|Y|yes|YES) go=1 ;; esac
      fi
      [ "$go" -eq 1 ] || return 0
      echo "==> launching repair agent (shadow worktree; nothing is activated without your approval)" >&2
      if nix-repair repair "$log"; then
        export NIXIFIED_REPAIR_SUCCEEDED=1
        return 0
      fi
      echo "nixified: repair did not succeed — the failure log and any agent" >&2
      echo "nixified: worktree are kept for manual inspection." >&2
      return 1
    }

    # Post-activation hook: re-sign this machine's boot chain. A rebuild
    # rewrites the boot manager and the kernel copies on the ESP and drops
    # sbctl's signatures, so with Secure Boot on the firmware would refuse the
    # generation that was just activated. Only present on machines with the
    # Fortnite mode enabled (that is what installs `cachyos-eac-sign`), and that
    # script never touches the CachyOS-signed files, so repeating it is safe.
    # Advisory by design: a failure is reported loudly but never undoes a switch
    # that already happened. NIXIFIED_NO_SIGN=1 disables it.
    maybe_sign_boot_chain() {
      if [ "''${NIXIFIED_NO_SIGN:-0}" = "1" ]; then
        echo "nixified: NIXIFIED_NO_SIGN=1, skipping boot-chain signing" >&2
        return 0
      fi
      if ! command -v cachyos-eac-sign >/dev/null 2>&1; then
        return 0
      fi
      # A long build easily outlives the sudo timestamp taken at the start.
      if ! sudo -v >/dev/null 2>&1; then
        echo "nixified: WARNING: sudo is not available — re-sign before rebooting:" >&2
        echo "nixified:   sudo cachyos-eac-sign" >&2
        return 0
      fi
      echo "==> re-signing the boot chain (cachyos-eac-sign)" >&2
      if sudo cachyos-eac-sign; then
        echo "==> boot chain signed — the next reboot passes Secure Boot" >&2
        return 0
      fi
      echo "nixified: WARNING: boot-chain signing FAILED. With Secure Boot enabled" >&2
      echo "nixified: the firmware will refuse this generation. Before rebooting:" >&2
      echo "nixified:   sudo cachyos-eac-sign" >&2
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
      git add pins-lock.nix 2>/dev/null || true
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
      # Plug-and-play: skip push on machines with no configured remote/upstream
      # instead of failing the whole update. Commit still lands locally.
      if ! git remote >/dev/null 2>&1 || [ -z "$(git remote)" ]; then
        echo "nixified: no git remote configured, skipping push (commit kept locally)" >&2
        return 0
      fi
      if ! git rev-parse --abbrev-ref --symbolic-full-name '@{u}' >/dev/null 2>&1; then
        echo "nixified: current branch has no upstream, skipping push (commit kept locally)" >&2
        return 0
      fi
      # shellcheck disable=SC2086
      git push ''${NIXIFIED_PUSH_ARGS:-}
    }

    cmd_update() {
      split_on_dashdash "$@"
      require_dir
      sudo -v
      # --- Pin Doctor: pre-update baseline -----------------------------
      DOCTOR_BASE="''${XDG_CACHE_HOME:-$HOME/.cache}/pins/doctor-baseline.json"
      OLD_SYS="$(readlink -f /run/current-system)"
      if [ "''${NIXIFIED_DOCTOR:-1}" != "0" ]; then
        echo "==> pins doctor (pre-update baseline)" >&2
        # The suite has per-probe deadlines; this is the outer backstop so a
        # wedged probe can never stall the whole update. A baseline left over
        # from a previous run would fake regressions later, so drop it first
        # and keep only what this run writes. Output is shown, not swallowed:
        # one line per probe is the progress indicator.
        rm -f "$DOCTOR_BASE"
        timeout "''${NIXIFIED_DOCTOR_TIMEOUT:-300}" \
          pins doctor --save-baseline "$DOCTOR_BASE" >&2 || true
        if [ ! -f "$DOCTOR_BASE" ]; then
          echo "nixified: WARNING: no doctor baseline captured — the post-update" >&2
          echo "nixified: comparison will report the raw suite instead of regressions" >&2
        fi
      fi
      echo "==> nix flake update (''${FLAKE_ARGS[*]:-defaults})" >&2
      nix flake update "''${FLAKE_ARGS[@]}"
      echo "==> sudo nixos-rebuild switch --flake $TARGET ''${REBUILD_ARGS[*]}" >&2
      # The switch is the update's primary failure surface. Its output is
      # captured so a failure can be handed to the repair agent verbatim.
      FAIL_DIR="''${XDG_STATE_HOME:-$HOME/.local/state}/nixified/failed-updates"
      SWITCH_LOG="$(mktemp)"
      if sudo nixos-rebuild switch --flake "$TARGET" "''${REBUILD_ARGS[@]}" 2>&1 | tee "$SWITCH_LOG"; then
        rm -f "$SWITCH_LOG"
      else
        rc=$?
        mkdir -p "$FAIL_DIR"
        FAIL_LOG="$FAIL_DIR/$(date -u +%Y%m%d-%H%M%S).log"
        {
          echo "command: nixos-rebuild switch --flake $TARGET ''${REBUILD_ARGS[*]}"
          echo "exit: $rc"
          echo "date: $(date -u '+%Y-%m-%d %H:%M UTC')"
          echo "flake HEAD: $(git -C "$DIR" rev-parse HEAD 2>/dev/null || echo unknown)"
          echo
          cat "$SWITCH_LOG"
        } > "$FAIL_LOG"
        rm -f "$SWITCH_LOG"
        echo "==> switch FAILED (exit $rc) — log captured: $FAIL_LOG" >&2
        maybe_repair "$FAIL_LOG"
        if [ "''${NIXIFIED_REPAIR_SUCCEEDED:-0}" = "1" ]; then
          maybe_sign_boot_chain
          # The repaired system is live and doctor-checked; commit the fix
          # (tracked files only, per commit_and_push) and finish the flow.
          if [ -z "''${NIXIFIED_MSG:-}" ]; then
            export NIXIFIED_MSG="repair: AI-fixed update failure (harness + doctor green)"
          fi
          commit_and_push
          command -v nix-repair >/dev/null 2>&1 && nix-repair context "$DIR" >/dev/null 2>&1 || true
          echo "==> done (repaired)" >&2
          exit 0
        fi
        exit 1
      fi
      # The switch rewrote the boot manager; sign it before this run ends.
      maybe_sign_boot_chain
      # Pin registry guard: removes pins whose conditions expired, and
      # (opt-in, needs network) re-floats floating pins gate-checked.
      if [ "''${NIXIFIED_PINS_RESOLVE:-0}" = "1" ]; then
        echo "==> pins resolve --refresh (floating pins)" >&2
        pins resolve --refresh || true
      fi
      if [ "''${NIXIFIED_PINS_AUTO:-1}" != "0" ]; then
        echo "==> pins apply (pin guard)" >&2
        pins apply || true
      fi
      # Local-package update check: reports newer upstream versions; with
      # NIXIFIED_UPDATES_AUTO=1 it also bumps version + hashes (build-verified).
      echo "==> check-updates (local package versions)" >&2
      if [ "''${NIXIFIED_UPDATES_AUTO:-0}" = "1" ]; then
        check-updates --apply || true
      else
        check-updates || true
      fi
      # --- Pin Doctor: post-update verification ------------------------
      ROLLED_BACK=0
      DOCTOR_FAILED=0
      if [ "''${NIXIFIED_DOCTOR:-1}" != "0" ]; then
        echo "==> pins doctor (post-update)" >&2
        DOCTOR_OUT="$(mktemp)"
        if pins doctor --compare "$DOCTOR_BASE" >"$DOCTOR_OUT" 2>&1; then
          tail -n 1 "$DOCTOR_OUT" >&2
        else
          cat "$DOCTOR_OUT" >&2
          DOCTOR_FAILED=1
          NEW_SYS="$(readlink -f /run/current-system)"
          echo "==> pins doctor: regressions detected — root-cause analysis:" >&2
          RCA_OUT="$(mktemp)"
          pins doctor --rca "$OLD_SYS" "$NEW_SYS" | tee "$RCA_OUT" >&2
          SUGGESTION="$(grep -m1 '^pin-suggestion:' "$RCA_OUT" | cut -d' ' -f2- || true)"
          rm -f "$DOCTOR_OUT" "$RCA_OUT"
          # Rollback prompt (auto with NIXIFIED_AUTO_ROLLBACK=1).
          DO_ROLLBACK=0
          if [ "''${NIXIFIED_AUTO_ROLLBACK:-0}" = "1" ]; then
            DO_ROLLBACK=1
          elif [ -t 0 ]; then
            read -r -p "nixified: roll back to the previous generation? [y/N] " _ans
            case "''${_ans:-}" in y|Y|yes|YES) DO_ROLLBACK=1 ;; esac
          fi
          if [ "$DO_ROLLBACK" = "1" ]; then
            echo "==> sudo nixos-rebuild switch --rollback" >&2
            sudo nixos-rebuild switch --rollback >/dev/null 2>&1 || true
            ROLLED_BACK=1
            # The rollback reinstalled the old boot manager: re-sign it too.
            maybe_sign_boot_chain
            echo "nixified: rolled back. NOTE: flake.lock still describes the" >&2
            echo "nixified: broken update — add a pin (see suggestion above) or" >&2
            echo "nixified: revert flake.lock before the next rebuild." >&2
          fi
          # Pin-suggester: offer to create the suggested rollback pin.
          if [ -n "$SUGGESTION" ]; then
            echo "nixified: suggested rollback pin:" >&2
            echo "  $SUGGESTION" >&2
            CREATE_PIN=0
            if [ -t 0 ] && [ "$ROLLED_BACK" = "0" ]; then
              read -r -p "nixified: create it now? [y/N] " _ans2
              case "''${_ans2:-}" in y|Y|yes|YES) CREATE_PIN=1 ;; esac
            fi
            if [ "$CREATE_PIN" = "1" ]; then
              # shellcheck disable=SC2086
              $SUGGESTION && pins resolve || true
              echo "nixified: pin created — rebuild to activate it." >&2
            fi
          fi
        fi
      fi
      # Commit policy: never push a known-broken update. After a rollback
      # the lock describes the broken rev (kept locally for inspection);
      # when the doctor failed but no rollback was performed, committing
      # would publish the same breakage to every other machine that pulls
      # the repo — so it is held back too, unless explicitly overridden.
      if [ "$ROLLED_BACK" = "1" ] && [ "''${NIXIFIED_COMMIT_AFTER_ROLLBACK:-0}" != "1" ]; then
        echo "nixified: skipping commit after rollback (set" >&2
        echo "nixified: NIXIFIED_COMMIT_AFTER_ROLLBACK=1 to commit anyway)" >&2
      elif [ "$DOCTOR_FAILED" = "1" ] && [ "''${NIXIFIED_COMMIT_DESPITE_FAILURES:-0}" != "1" ]; then
        echo "nixified: doctor found regressions and no rollback was performed —" >&2
        echo "nixified: NOT committing/pushing a known-broken flake.lock." >&2
        echo "nixified: fix forward (see the pin suggestion above) or set" >&2
        echo "nixified: NIXIFIED_COMMIT_DESPITE_FAILURES=1 to push anyway." >&2
      else
        # A repair-agent success counts as verified: the fix passed the
        # orchestrator harness and the post-switch doctor before we got here.
        if [ "''${NIXIFIED_REPAIR_SUCCEEDED:-0}" = "1" ] && [ -z "''${NIXIFIED_MSG:-}" ]; then
          export NIXIFIED_MSG="repair: AI-fixed update failure (harness + doctor green)"
        fi
        commit_and_push
      fi
      # Refresh the repair agent's context after every green update so its
      # repo map / pin digest / last-good state never go stale.
      command -v nix-repair >/dev/null 2>&1 && nix-repair context "$DIR" >/dev/null 2>&1 || true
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
      # Same failure capture as the update flow: a failed switch is the
      # other activation point worth offering the repair agent for.
      FAIL_DIR="''${XDG_STATE_HOME:-$HOME/.local/state}/nixified/failed-updates"
      SWITCH_LOG="$(mktemp)"
      if sudo nixos-rebuild switch --flake "$TARGET" "$@" 2>&1 | tee "$SWITCH_LOG"; then
        rm -f "$SWITCH_LOG"
      else
        rc=$?
        mkdir -p "$FAIL_DIR"
        FAIL_LOG="$FAIL_DIR/$(date -u +%Y%m%d-%H%M%S).log"
        {
          echo "command: nixos-rebuild switch --flake $TARGET $*"
          echo "exit: $rc"
          echo "date: $(date -u '+%Y-%m-%d %H:%M UTC')"
          echo "flake HEAD: $(git -C "$DIR" rev-parse HEAD 2>/dev/null || echo unknown)"
          echo
          cat "$SWITCH_LOG"
        } > "$FAIL_LOG"
        rm -f "$SWITCH_LOG"
        echo "==> switch FAILED (exit $rc) — log captured: $FAIL_LOG" >&2
        maybe_repair "$FAIL_LOG"
        if [ "''${NIXIFIED_REPAIR_SUCCEEDED:-0}" = "1" ]; then
          maybe_sign_boot_chain
          return 0
        fi
        return 1
      fi
      maybe_sign_boot_chain
    }

    cmd_boot() {
      require_dir
      sudo -v
      if [ "''${1:-}" = "--" ]; then shift; fi
      echo "==> sudo nixos-rebuild boot --flake $TARGET $*" >&2
      sudo nixos-rebuild boot --flake "$TARGET" "$@"
      maybe_sign_boot_chain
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
      pin|pins) shift; exec pins "$@" ;;
      clean|gc) shift; cmd_clean "$@" ;;
      repair) shift; exec nix-repair "$@" ;;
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

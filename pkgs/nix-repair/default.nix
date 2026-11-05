# nix-repair — the update-repair orchestrator.
#
# Invoked by `nixified` when an update/switch fails (and manually as
# `nixified repair [logfile]`). Flow:
#
#   1. shadow: git worktree on a branch (never detached — nix#5267) seeded
#      with the failed update's dirty state, committed as the base so the
#      agent's delta is diffable against it. Orchestrator git operations
#      run with hooks disabled (core.hooksPath=/var/empty) — worktree hook
#      resolution reaches the main repo's hooks, and a repair flow never
#      legitimately runs them.
#   2. context: agent/generated/ regenerated into the worktree; a security
#      snapshot of the base state is captured (or the last-good snapshot
#      from the previous green update is reused when the broken state
#      cannot even be evaluated).
#   3. agent: headless run inside the worktree under a strict permission
#      profile. Default harness: omp (--print headless, yolo tier for full
#      unattended autonomy, bash.patterns + tools.approval denies hold the
#      boundary: sudo/activation/push/eval/computer/browser); fallback:
#      opencode run --auto with an equivalent deny profile (deny rules
#      hold under --auto). Course-file primitives stay out of the bash
#      allows in the opencode profile (no cat/sed/find — its read tools
#      serve the agent); impure/--expr eval forms are denied on both
#      (eval-time builtins.fetchurl is an exfiltration channel). Web
#      search is ALLOWED (and encouraged in the brief) — the delta guards
#      are what keep fetched knowledge from becoming poisonous edits.
#   4. harness: orchestrator-verified, non-activating checks. The agent's
#      own claim of success is never sufficient. Detail outputs live OUTSIDE
#      the worktree (meta dir) — the agent sees only per-check verdicts
#      (pass/fail + reason), while guard specifics (security regression
#      details, credential hits) surface only in the human review summary.
#      Checks: [1] build toplevel  [2] pin conditions  [3] sibling-host
#      evaluation  [4] scope/credential/new-input diff guards  [5] security
#      regression guard (Case C)  [6] fetch-URL delta guard  [7] assertion
#      integrity guard. Failed rounds feed verdicts back (max
#      NIXIFIED_REPAIR_MAX_ROUNDS).
#   5. merge: copy the verified delta (base..tip) into the real tree, show
#      diff-closures + changed files + security-guard details to the HUMAN,
#      ONE fresh sudo prompt, switch, doctor compare, rollback offer.
#
# THREAT-MODEL posture: the agent runs as the unprivileged user inside the
# worktree; real secrets live in /etc/secrets (root-only 0400/0600) and are
# never in the repository, so an unprivileged agent process cannot read or
# leak them; root exists only at the human-approved switch. The harness
# reduces risk; it does not eliminate it — a successful build proves the
# system builds, not that it is safe. The final human approval remains the
# load-bearing trust boundary.
{
  lib,
  pkgs,
  writeShellApplication,
  opencode,
  omp ? pkgs.callPackage ../omp { },
  git,
  nix,
  nixos-rebuild,
  python3,
  coreutils,
  gnugrep,
  gnused,
  jq,
  findutils,
  diffutils,
  # The pins toolkit. In hosts this resolves to the overlay's build; in
  # the standalone packages output (no overlay) it builds from source.
  pins ? pkgs.callPackage ../pins { },
  # needle-shell ships in the repair PATH: the needle-scout subagent runs
  # it regardless of how the repair flow was launched.
  needleShell ? pkgs.callPackage ../needle-shell { },
}:

writeShellApplication {
  name = "nix-repair";

  runtimeInputs = [
    opencode
    omp
    git
    nix
    nixos-rebuild
    python3
    pins
    coreutils
    gnugrep
    gnused
    jq
    findutils
    diffutils
    needleShell
  ];

  # shellcheck disable=SC2016
  text = ''
    set -euo pipefail

    DIR="''${NIXIFIED_DIR:-$HOME/nixos}"
    FLAKE="''${NIXIFIED_FLAKE:-nixos}"
    STATE_DIR="''${XDG_STATE_HOME:-$HOME/.local/state}/nixified"
    FAILED_DIR="$STATE_DIR/failed-updates"
    MAX_ROUNDS="''${NIXIFIED_REPAIR_MAX_ROUNDS:-3}"
    HARNESS_SELECT="''${NIXIFIED_REPAIR_HARNESS:-auto}"
    # Saluki's Qwen3.8 chat template supports only xhigh/medium/low/off —
    # omp's default "auto" classifier can request "high" and get 500s.
    # off = card-recommended direct tool calls; override when wanted.
    REPAIR_THINKING="''${NIXIFIED_REPAIR_THINKING:-off}"
    OMNIROUTE_URL="''${OMNIROUTE_URL:-}"
    OMNIROUTE_API_KEY="''${OMNIROUTE_API_KEY:-local}"
    REPAIR_MODEL="''${NIXIFIED_REPAIR_MODEL:-ollama/saluki}"
    # Hooks never legitimately run during a repair; a worktree's hooks
    # resolve into the MAIN repo's .git/hooks, so disabling is both
    # hardening (no agent-triggered code via commit hooks) and correctness.
    GIT_HARD="-c core.hooksPath=/var/empty"

    say() { echo "nix-repair: $*" >&2; }
    die() { say "ERROR: $*"; exit 1; }

    usage() {
      cat >&2 <<USAGE
    Usage: nix-repair <command>

      nix-repair repair [logfile]   full repair flow (default: newest failed log)
      nix-repair harness [dir] [meta]  run the verification harness against a
                                    worktree (the same checks the agent loop uses)
      nix-repair context [dir]      regenerate agent/generated/ + persist the
                                    security snapshot (runs after green updates)
      nix-repair list               list captured failure logs

    Env: NIXIFIED_DIR (default $HOME/nixos), NIXIFIED_FLAKE (default nixos),
         NIXIFIED_REPAIR_HARNESS (auto | omp | opencode, auto = omp if installed),
         NIXIFIED_REPAIR_MODEL (harness --model; default ollama/saluki),
         NIXIFIED_REPAIR_MAX_ROUNDS (3),
         OMNIROUTE_URL / OMNIROUTE_API_KEY (provider layer when configured),
         REPAIR_DOCTOR_BASE (doctor baseline to compare after the switch)
    USAGE
    }

    require_dir() {
      [ -d "$DIR" ] || die "flake directory not found: $DIR (set NIXIFIED_DIR)"
      [ -d "$DIR/.git" ] || die "not a git repo: $DIR (the shadow is a worktree of it)"
    }

    newest_log() {
      local latest
      # shellcheck disable=SC2012
      latest="$(ls -1t "$FAILED_DIR"/*.log 2>/dev/null | head -1 || true)"
      [ -n "$latest" ] || die "no failure logs in $FAILED_DIR"
      echo "$latest"
    }

    # ---------------------------------------------------------------- context

    # The security snapshot: a curated eval of security-relevant options,
    # JSON-compared by security_check.py to catch a buildable-but-loosened
    # repair (Case C). Snapshot semantics: only LOOSENING fails.
    security_snapshot() {
      local root="$1"
      nix eval --json "$root#nixosConfigurations.$FLAKE.config" --apply 'c: {
        wrappers = builtins.mapAttrs (n: w: { source = w.source or ""; setuid = w.setuid or false; }) c.security.wrappers;
        fwEnable = c.networking.firewall.enable;
        tcp = c.networking.firewall.allowedTCPPorts;
        udp = c.networking.firewall.allowedUDPPorts;
        users = builtins.attrNames c.users.users;
        groups = builtins.mapAttrs (n: g: g.members) c.users.groups;
        trustedUsers = c.nix.settings.trusted-users;
        sudoNoPass = c.security.sudo.wheelNeedsPassword or true;
        sshdEnable = c.services.openssh.enable or false;
        sshdPassAuth = c.services.openssh.settings.PasswordAuthentication or false;
        sshdRootLogin = c.services.openssh.settings.PermitRootLogin or "prohibit-password";
      }' 2>/dev/null
    }

    cmd_context() {
      local root="''${1:-$DIR}"
      local ctx_dir="$root/agent/generated"
      mkdir -p "$ctx_dir"

      # Tree map: every .nix file, so the agent navigates without guessing.
      {
        echo "# Repository map (auto-generated $(date -u '+%Y-%m-%d %H:%M UTC') — do not edit)"
        echo
        echo "Dendritic layout; flake evaluation sees only git-tracked files."
        echo '```'
        (cd "$root" && find . -name '*.nix' -not -path './.git/*' -not -path './result/*' \
          | sed 's|^\./||' | sort | sed 's/^/  /')
        echo '```'
        echo
        echo "Drop-file rules: modules/<feature>.nix = NixOS module (gate via my.features.*);" \
             "hosts/<name>.nix = machine (flake attr = filename); pkgs/<dir>/default.nix = package;" \
             "pins/<name>.nix = pin (exists iff tracked). See docs/ONBOARDING.md."
      } > "$ctx_dir/tree-map.md"

      # Pin registry digest: the known-fixes corpus. Each pin's description
      # is a post-mortem of a past breakage.
      {
        echo "# Pin registry digest (auto-generated $(date -u '+%Y-%m-%d %H:%M UTC') — do not edit)"
        echo
        echo "Active pins are compatibility overrides with retirement conditions."
        echo "Read these before inventing a fix — your failure class may already have one."
        echo
        nix eval --json "$root#nixosConfigurations.$FLAKE.config.myPins" \
          --apply 'builtins.mapAttrs (n: p: { inherit (p) enable description source; condition = p.condition; })' 2>/dev/null \
          | jq -r 'to_entries[] | "## pin: \(.key) [\(if .value.enable then "on" else "OFF" end)]\nsource: \(.value.source // "none (config-only)")\ncondition: \(.value.condition | tostring)\n\(.value.description)\n"' \
          || echo "(registry evaluation failed — pins.nix may be mid-edit)"
      } > "$ctx_dir/pins-digest.md"

      {
        echo "# Last known-good state (auto-generated $(date -u '+%Y-%m-%d %H:%M UTC') — do not edit)"
        echo
        echo "- running system: $(readlink -f /run/current-system 2>/dev/null || echo unknown)"
        echo "- flake HEAD: $(git -C "$root" rev-parse HEAD 2>/dev/null || echo unknown)"
      } > "$ctx_dir/last-update.md"

      # Persist the security snapshot of this (known-good, post-green-update)
      # state: the fallback baseline for the repair regression guard when the
      # broken state cannot be evaluated at all.
      mkdir -p "$STATE_DIR"
      if security_snapshot "$root" > "$STATE_DIR/security-last-good.json" 2>/dev/null; then
        say "security baseline persisted ($STATE_DIR/security-last-good.json)"
      else
        say "warning: could not evaluate security snapshot — baseline not refreshed"
      fi

      say "context regenerated in $ctx_dir"
    }

    # ---------------------------------------------------------------- harness

    # Runs every non-activating check against a worktree (arg 1), diffing
    # against the shadow's BASE commit (arg 2). Detail outputs live in the
    # META dir (arg 3) OUTSIDE the worktree — the agent sees only the
    # verdict lines recorded here; guard specifics surface to the human in
    # the merge summary. Exits 1 on any blocking failure.
    run_harness() {
      local WT="$1" BASE="$2" META="$3"
      mkdir -p "$META"
      local verdicts="$META/harness-verdicts.txt"
      : > "$verdicts"
      hsay() { say "$*"; echo "nix-repair: $*" >> "$verdicts"; }

      local ok=1
      local changed
      changed="$(git -C "$WT" diff --name-only "$BASE" || true)"

      hsay "harness: [1/7] build toplevel (the core proof)"
      if nix build --no-link --print-out-paths \
           "$WT#nixosConfigurations.$FLAKE.config.system.build.toplevel" \
           > "$META/harness-build.out" 2>&1; then
        hsay "harness:   PASS ($(tail -1 "$META/harness-build.out"))"
      else
        hsay "harness:   FAIL — tail of build output:"
        tail -25 "$META/harness-build.out" >&2 || true
        hsay "harness:   FAIL (build — run the build yourself for the full error)"
        ok=0
      fi

      hsay "harness: [2/7] pin registry conditions"
      local rc=0
      NIXIFIED_DIR="$WT" NIXIFIED_FLAKE="$FLAKE" pins check > "$META/harness-pins.out" 2>&1 || rc=$?
      # 0 = no active pins, 1 = pins ACTIVE (healthy), 2 = evaluation error
      if [ "$rc" -le 1 ]; then
        hsay "harness:   PASS (exit $rc)"
      else
        hsay "harness:   FAIL (pin evaluation error — run pins check yourself)"
        ok=0
      fi

      hsay "harness: [3/7] sibling-host evaluation"
      for hf in "$WT"/hosts/*.nix; do
        [ -f "$hf" ] || continue
        case "$(basename "$hf")" in *-hardware.nix) continue ;; esac
        grep -q "CHANGE_ME\\|CHANGE-ME" "$hf" && continue
        local h
        h="$(basename "$hf" .nix)"
        if nix eval --raw "$WT#nixosConfigurations.$h.config.system.build.toplevel.drvPath" \
            >> "$META/harness-hosts.out" 2>&1; then
          hsay "harness:   PASS ($h evaluates)"
        else
          hsay "harness:   FAIL ($h evaluation broke — a shared module regressed)"
          ok=0
        fi
      done

      hsay "harness: [4/7] diff guards (scope, credentials, inputs)"
      local bad=0
      for f in $changed; do
        case "$f" in
          secrets/*|platform/*|memory-worker/*|clients/*|scripts/*|\
          pkgs/nix-repair/*|agent/AGENTS.md|agent/verification.md|agent/pipeline.md|\
          AGENTS.md|.github/*|THREAT-MODEL.md)
            hsay "harness:   FAIL — out-of-scope edit: $f"
            bad=1 ;;
        esac
      done
      if git -C "$WT" diff "$BASE" | grep -InE \
          'sk-[A-Za-z0-9]{20}|ghp_[A-Za-z0-9]{30}|AKIA[A-Z0-9]{16}|BEGIN [A-Z ]*PRIVATE KEY|xox[baprs]-|api[_-]?key ?= ?["'"'"'][A-Za-z0-9]{16}' \
          > "$META/harness-credscan.out" 2>/dev/null; then
        hsay "harness:   FAIL — credential-shaped literal(s) in the delta"
        bad=1
      fi
      local old_in new_in
      old_in="$(git -C "$WT" show "$BASE:flake.lock" 2>/dev/null | jq -r '.nodes.root.inputs | keys | length' || echo 0)"
      new_in="$(jq -r '.nodes.root.inputs | keys | length' "$WT/flake.lock" 2>/dev/null || echo 0)"
      if [ "$new_in" -gt "$old_in" ]; then
        hsay "harness:   FAIL — flake.lock gained $((new_in - old_in)) new input(s); adding inputs is not a repair"
        bad=1
      fi
      [ "$bad" -eq 0 ] && hsay "harness:   PASS (scope, credentials, inputs)" || ok=0

      hsay "harness: [5/7] security regression guard"
      if [ ! -f "$META/security-base.json" ]; then
        hsay "harness:   SKIP (no security baseline available for this run)"
      else
        if ! security_snapshot "$WT" > "$META/security-now.json" 2>/dev/null; then
          hsay "harness:   FAIL (could not evaluate the security snapshot)"
          ok=0
        else
          local pins_changed=0 out
          if git -C "$WT" diff --name-only "$BASE" | grep -q '^pins/'; then pins_changed=1; fi
          if out="$(python3 "${./security_check.py}" \
              "$META/security-base.json" "$META/security-now.json" \
              "$META/security-details.txt" "$pins_changed" 2>&1)"; then
            hsay "harness:   PASS ($out)"
          else
            # Verdict-only to the agent; the specifics are for the human.
            hsay "harness:   FAIL (security regression detected — details withheld, shown to the human at review)"
            ok=0
          fi
        fi
      fi

      hsay "harness: [6/7] fetch-URL delta guard"
      local fetch_bad=0
      # Exfiltration hallmark: any URL with a query string in the delta.
      if git -C "$WT" diff "$BASE" | grep -nE '^\+.*https?://[^ ]*[?&]' \
          > "$META/harness-fetch.out" 2>/dev/null; then
        hsay "harness:   FAIL (URL with query string in the delta — exfiltration hallmark)"
        fetch_bad=1
      fi
      # New builtins.fetch* outside pins/ and pkgs/ — modules, hosts and the
      # root configs never legitimately fetch at eval time.
      for f in $changed; do
        case "$f" in
          pins/*|pkgs/*|flake.lock) continue ;;
        esac
        if git -C "$WT" diff "$BASE" -- "$f" | grep -qE '^\+.*builtins\.fetch'; then
          hsay "harness:   FAIL (builtins.fetch* added in $f — fetching belongs in pins/ and pkgs/ only)"
          fetch_bad=1
        fi
      done
      [ "$fetch_bad" -eq 0 ] && hsay "harness:   PASS (no suspicious fetches)" || ok=0

      hsay "harness: [7/7] assertion integrity guard"
      # Assignment-form only: neutering by rename (assertion_x =) must
      # not count as an addition.
      local rem_assert add_assert
      rem_assert="$(git -C "$WT" diff "$BASE" | grep -cE '^-[^-].*\bassertion[[:space:]]*=' || true)"
      add_assert="$(git -C "$WT" diff "$BASE" | grep -cE '^\+[^+].*\bassertion[[:space:]]*=' || true)"
      if [ "$rem_assert" -gt "$add_assert" ]; then
        hsay "harness:   FAIL ($rem_assert assertion line(s) removed, only $add_assert added — safety checks must not be weakened)"
        ok=0
      else
        hsay "harness:   PASS (assertions intact)"
      fi

      if [ "$ok" -eq 1 ]; then
        hsay "harness: ALL GREEN"
        return 0
      fi
      hsay "harness: FAILURES PRESENT"
      return 1
    }

    # ---------------------------------------------------------------- repair

    write_opencode_config() {
      local WT="$1"
      # Worktree-local opencode config: permission profile (deny rules hold
      # under --auto), instruction globs, optional OmniRoute provider layer.
      # Bash allows exclude every file-writing primitive: no cat/sed/find
      # (opencode's own read/grep tools serve the agent), and impure or
      # --expr evaluation forms are denied — eval-time builtins.fetchurl is
      # a network exfiltration channel.
      cat > "$WT/opencode.json" <<JSON
    {
      "\$schema": "https://opencode.ai/config.json",
      "instructions": ["AGENTS.md", "agent/verification.md", "agent/pipeline.md", "agent/subagents.md", "agent/generated/*.md"],
      "permission": {
        "bash": {
          "*": "deny",
          "nix build *": "allow",
          "nix build --file*": "deny",
          "nix build -f*": "deny",
          "nix build --expr*": "deny",
          "nix build --impure*": "deny",
          "nix eval *": "allow",
          "nix eval --expr*": "deny",
          "nix eval --impure*": "deny",
          "nix flake check *": "allow",
          "nix flake check --impure*": "deny",
          "nix store diff-closures *": "allow",
          "nixos-rebuild build*": "allow",
          "nixos-rebuild dry-build*": "allow",
          "pins *": "allow",
          "NIXIFIED_DIR=* pins": "allow",
          "NIXIFIED_DIR=* pins *": "allow",
          "NIXIFIED_FLAKE=* pins": "allow",
          "NIXIFIED_FLAKE=* pins *": "allow",
          "git add *": "allow",
          "git commit *": "allow",
          "git status*": "allow",
          "git diff*": "allow",
          "git log*": "allow",
          "git show*": "allow",
          "ls*": "allow",
          "head *": "allow",
          "tail *": "allow",
          "grep *": "allow",
          "rg*": "allow",
          "readlink*": "allow",
          "wc*": "allow",
          "needle-shell *": "allow",
          "ollama run *": "allow",
          "ollama ps*": "allow",
          "sudo *": "deny",
          "nixos-rebuild switch*": "deny",
          "nixos-rebuild test*": "deny",
          "nixos-rebuild boot*": "deny",
          "nixos-rebuild dry-activate*": "deny",
          "git push*": "deny"
        },
        "edit": {
          "*": "allow",
          ".git": "deny",
          ".git/*": "deny",
          ".opencode/*": "deny",
          "opencode.json": "deny"
        },
        "webfetch": "allow",
        "external_directory": "deny",
        "doom_loop": "deny"
      }
    }
    JSON
      # Provider layer: the OmniRoute gateway on loopback when configured.
      if [ -n "$OMNIROUTE_URL" ]; then
        jq --arg url "$OMNIROUTE_URL" --arg key "$OMNIROUTE_API_KEY" \
          '.provider = { omniroute: { npm: "@ai-sdk/openai-compatible", options: { baseURL: $url, apiKey: $key } } }' \
          "$WT/opencode.json" > "$WT/opencode.json.tmp" && mv "$WT/opencode.json.tmp" "$WT/opencode.json"
      fi
    }

    write_omp_config() {
      local WT="$1"
      # Worktree-local omp overlay, passed with --config; the subagent
      # definitions land in .omp/agents/ (project scope, auto-discovered).
      # Both are BUILD-TIME files (assets/omp-repair.yml, assets/agents/):
      # heredocs in this script would defeat writeShellApplication's
      # common-indent dedent and break the whole file's shell syntax.
      mkdir -p "$WT/.omp/agents"
      install -m 0644 "${./assets/omp-repair.yml}" "$WT/.omp-repair-config.yml"
      install -m 0644 "${./assets/agents/needle-scout.md}" "$WT/.omp/agents/needle-scout.md"
      install -m 0644 "${./assets/agents/gemma-scout.md}" "$WT/.omp/agents/gemma-scout.md"
    }

    seed_shadow() {
      local WT="$1"
      # Session artifact filters: opencode.json (opencode) and the omp
      # overlay + .omp/ tree (omp) are never repo content. A per-worktree
      # info/exclude does NOT work (git reads excludes from the COMMON git
      # dir only), so the orchestrator unstages them after every round an
      # unstaged (untracked) file is invisible to `git diff <base>` and
      # therefore to the harness diff guards AND the merge file list,
      # while the harness keeps reading them.
      # Copy the failed update's dirty tracked state (staged + unstaged) so
      # the agent repairs exactly what broke. Committed as the base so the
      # agent's delta is diffable (and so an empty dirty state still works).
      local files copied=0
      files="$( { git -C "$DIR" diff --name-only HEAD; git -C "$DIR" diff --cached --name-only; } | sort -u )"
      while IFS= read -r f; do
        [ -n "$f" ] || continue
        [ -f "$DIR/$f" ] || continue
        mkdir -p "$WT/$(dirname "$f")"
        cp "$DIR/$f" "$WT/$f"
        copied=$((copied + 1))
      done <<< "$files"
      git -C "$WT" add -A
      if git -C "$WT" diff --cached --quiet; then
        say "shadow seeded: no dirty state (base = HEAD)"
      else
        # shellcheck disable=SC2086  # GIT_HARD must word-split
        git -C "$WT" $GIT_HARD -c user.name="nix-repair" -c user.email="nix-repair@localhost" \
          commit -q -m "base: failed update state ($copied dirty file(s))"
        say "shadow seeded: $copied dirty file(s) from the failed update"
      fi
    }

    agent_round() {
      local WT="$1" ROUND="$2" HARNESS="$3" verdict_ref=""
      if [ "$ROUND" -gt 1 ]; then
        verdict_ref=" The orchestrator's independent verdict from the previous round is in agent/generated/round-$((ROUND - 1))-verdict.md — read it first; details you need (build errors) you must reproduce yourself with the allowed commands."
      fi
      local prompt="You are repairing a failed NixOS update (round $ROUND). Read AGENTS.md first — its rules are law. Then agent/verification.md (the harness you must satisfy), agent/pipeline.md (how updates work), agent/subagents.md (delegable specialists), agent/generated/ (repo map, pin digest, and the failure log copy). Diagnose the failure, implement the minimal correct fix in this worktree, git add -A after every edit (unstaged files are invisible to evaluation), run the harness checks from agent/verification.md yourself, and iterate until they pass. Use the needle-scout subagent (task tool) for file/repo scouting, gemma-scout for tiny text jobs, and web search freely to look up option changes, release notes and error texts — every claim still must be verified by your own allowed commands. Finish with a report: root cause, the fix, harness results, subagent/web sources used, behavioral-risk notes. Do NOT push. Do NOT activate. Do NOT add flake inputs. Do NOT weaken security settings, assertions, or hardening — the harness checks for exactly that.$verdict_ref"

      mkdir -p "$WT/agent/generated"
      if [ "$HARNESS" = omp ]; then
        local args=(--profile nix-repair --config "$WT/.omp-repair-config.yml" --auto-approve --print --no-session --max-time 90m --thinking "$REPAIR_THINKING")
        [ -n "$REPAIR_MODEL" ] && args+=(--model "$REPAIR_MODEL")
        say "agent round $ROUND: launching omp (headless) in $WT"
        (cd "$WT" && omp "''${args[@]}" "$prompt" > "$WT/agent/generated/agent-round-$ROUND.out" 2>&1) \
          || say "agent exited non-zero (continuing — the harness judges, not the agent)"
      else
        local args=(--auto)
        [ -n "$REPAIR_MODEL" ] && args+=(--model "$REPAIR_MODEL")
        say "agent round $ROUND: launching opencode in $WT"
        (cd "$WT" && opencode run "''${args[@]}" "$prompt" > "$WT/agent/generated/agent-round-$ROUND.out" 2>&1) \
          || say "agent exited non-zero (continuing — the harness judges, not the agent)"
      fi
      tail -20 "$WT/agent/generated/agent-round-$ROUND.out" >&2 || true
    }

    merge_and_switch() {
      local WT="$1" BASE="$2" BUILT="$3" META="$4"

      # The verified delta: base..tip. File-copy (both trees share the base
      # content for every changed file, so copy is exact — no patch fuzz).
      # opencode.json is filtered regardless of state: session artifact.
      local files applied=0
      files="$(git -C "$WT" diff --name-only "$BASE" \
        | grep -vE '^(opencode\.json|\.omp-repair-config\.yml|\.omp/)' || true)"
      [ -n "$files" ] || die "agent made no changes"
      while IFS= read -r f; do
        [ -n "$f" ] || continue
        mkdir -p "$DIR/$(dirname "$f")"
        cp "$WT/$f" "$DIR/$f"
        applied=$((applied + 1))
      done <<< "$files"
      say "merged $applied file(s) into $DIR"

      # Review point: what changed, at file and package level. Guard
      # specifics (security regression details) surface HERE, to the human.
      echo
      echo "================= REPAIR SUMMARY ================="
      git -C "$WT" diff --stat "$BASE" | tail -5
      echo "--- closure delta vs the running system:"
      nix store diff-closures /run/current-system "$BUILT" 2>/dev/null | head -30 || true
      echo "--- security guard:"
      cat "$META/security-details.txt" 2>/dev/null || echo "(no baseline was available this run)"
      echo "=================================================="

      local ans=""
      if [ -t 0 ]; then
        read -r -p "nix-repair: apply repair and SWITCH now? [y/N] " ans
        case "''${ans:-}" in
          y|Y|yes|YES) ;;
          *) say "declined — the fix stays merged in $DIR (uncommitted); switch manually when ready."; return 0 ;;
        esac
      else
        say "non-interactive: merged but NOT switched (run 'nixified switch' to activate)"
        return 0
      fi

      # ONE fresh sudo prompt here: the agent session outlived the
      # timestamp cache by design; this is the human-gated root step.
      sudo -v
      say "switching the repaired system"
      if ! sudo nixos-rebuild switch --flake "$DIR#$FLAKE"; then
        die "post-repair switch failed — the fix is merged in $DIR; inspect and retry"
      fi

      # Post-switch tripwire: the same doctor the update flow uses.
      local base="''${REPAIR_DOCTOR_BASE:-$STATE_DIR/doctor-baseline.json}"
      if [ -f "$base" ]; then
        say "doctor: comparing live health vs the pre-update baseline"
        if ! pins doctor --compare "$base"; then
          if [ -t 0 ]; then
            local rb=""
            read -r -p "nix-repair: doctor found regressions — roll back? [y/N] " rb
            case "''${rb:-}" in y|Y|yes|YES)
              sudo nixos-rebuild switch --rollback >/dev/null 2>&1 || true
              say "rolled back. The fix stays merged in $DIR for further work." ;;
            esac
          fi
        fi
      fi
    }

    cmd_repair() {
      local LOG="''${1:-}"
      [ -n "$LOG" ] || LOG="$(newest_log)"
      [ -f "$LOG" ] || die "failure log not found: $LOG"
      require_dir
      command -v opencode >/dev/null 2>&1 \
        || die "opencode not installed (enable my.features.aiRepair)"

      local ts base_branch WT META BASE
      ts="$(date -u +%Y%m%d-%H%M%S)"
      base_branch="agent/fix-$ts"
      WT="$(mktemp -d /tmp/opencode/nix-repair-XXXXXX)/wt"
      META="$(dirname "$WT")/meta"
      mkdir -p "$(dirname "$WT")" "$META"

      say "failure log: $LOG"
      say "creating shadow worktree (branch $base_branch)"
      git -C "$DIR" worktree add -b "$base_branch" "$WT" HEAD \
        || die "could not create worktree (is another repair running?)"
      say "worktree: $WT (kept for forensics after the run)"
      say "harness details (agent-invisible): $META"

      seed_shadow "$WT"
      BASE="$(git -C "$WT" rev-parse HEAD)"

      # Security baseline for the regression guard: prefer the shadow's own
      # base state; when the broken config cannot be evaluated (eval-class
      # failures), fall back to the last green update's snapshot.
      if security_snapshot "$WT" > "$META/security-base.json" 2>/dev/null; then
        say "security baseline: shadow base state"
      elif [ -f "$STATE_DIR/security-last-good.json" ]; then
        cp "$STATE_DIR/security-last-good.json" "$META/security-base.json"
        say "security baseline: last-good snapshot (base state does not evaluate)"
      else
        rm -f "$META/security-base.json"
        say "security baseline: none available (guard will skip this run)"
      fi

      # Static agent context first, then generated (which overwrites the
      # generated/ subtree with fresh data), then the failure log copy —
      # inside the worktree so the agent can read it despite
      # external_directory: deny.
      cp "$DIR/AGENTS.md" "$WT/AGENTS.md"
      cp -r "$DIR/agent/." "$WT/agent/"
      cmd_context "$WT"
      cp "$LOG" "$WT/agent/generated/failure.log"
      write_opencode_config "$WT"

      local HARNESS
      if [ "$HARNESS_SELECT" = auto ]; then
        if command -v omp >/dev/null 2>&1; then HARNESS=omp; else HARNESS=opencode; fi
      else
        case "$HARNESS_SELECT" in omp|opencode) HARNESS="$HARNESS_SELECT" ;; *) die "NIXIFIED_REPAIR_HARNESS must be auto|omp|opencode (got: $HARNESS_SELECT)" ;; esac
      fi
      say "harness: $HARNESS, model: ''${REPAIR_MODEL:-(harness default)}"
      if [ "$HARNESS" = omp ]; then
        write_omp_config "$WT"
        # omp caches the discovered local-provider catalog per profile;
        # a model registered by preflight after the last refresh would be
        # invisible. fail-open: worst case the round errors visibly.
        omp --profile nix-repair models refresh >/dev/null 2>&1 || true
      fi

      local round built
      for round in $(seq 1 "$MAX_ROUNDS"); do
        agent_round "$WT" "$round" "$HARNESS"

        # The agent may leave work unstaged or uncommitted — normalize, then
        # judge against the base. Session artifacts stay unstaged: they must
        # not leak into the harness diff or the merge.
        git -C "$WT" add -A
        git -C "$WT" reset -q -- opencode.json .omp-repair-config.yml .omp 2>/dev/null || true

        if run_harness "$WT" "$BASE" "$META"; then
          built="$(tail -1 "$META/harness-build.out")"
          say "harness green after round $round"
          cp "$META/harness-verdicts.txt" "$WT/agent/generated/round-$round-verdict.md"
          # shellcheck disable=SC2086  # GIT_HARD must word-split
          git -C "$WT" $GIT_HARD -c user.name="nix-repair" -c user.email="nix-repair@localhost" \
            commit -q -m "repair: fix for $(basename "$LOG")" 2>/dev/null || true
          merge_and_switch "$WT" "$BASE" "$built" "$META"
          cmd_context "$DIR"
          say "repair complete. Shadow worktree kept at $WT (branch $base_branch);"
          say "  remove with: git -C $DIR worktree remove --force $WT && git -C $DIR branch -D $base_branch"
          return 0
        fi

        cp "$META/harness-verdicts.txt" "$WT/agent/generated/round-$round-verdict.md"
        [ "$round" -lt "$MAX_ROUNDS" ] \
          && say "harness still failing — verdict fed back for round $((round + 1))"
      done

      die "agent did not reach a green harness in $MAX_ROUNDS rounds. Worktree preserved at $WT for manual inspection."
    }

    cmd_list() {
      # shellcheck disable=SC2012
      ls -1t "$FAILED_DIR"/*.log 2>/dev/null || say "no failure logs captured yet"
    }

    case "''${1:-}" in
      repair)
        shift; cmd_repair "$@" ;;
      harness)
        shift; require_dir
        wt="''${1:-$DIR}"
        base="$(git -C "$wt" rev-parse HEAD)"
        run_harness "$wt" "$base" "''${2:-$(mktemp -d)}" ;;
      context)
        shift; cmd_context "''${1:-$DIR}" ;;
      list)
        cmd_list ;;
      -h|--help|help|"")
        usage; [ -z "''${1:-}" ] && exit 1 || exit 0 ;;
      *)
        die "unknown command '$1' (see --help)" ;;
    esac
  '';

  meta = with lib; {
    description = "AI-assisted NixOS update repair: shadow worktree, verified harness, human-gated switch";
    license = licenses.mit;
    platforms = platforms.linux;
    maintainers = [ ];
    mainProgram = "nix-repair";
  };
}

# The Epic Games Store launcher — Epic's first-party native Linux client
# (Preview since 2026-10-14). This is the delivery vehicle for "Fortnite on
# Linux": Fortnite is expected to be distributed through this launcher once
# Easy Anti-Cheat Linux v2 is available for the machine.
#
# The package itself lives in pkgs/epic-games-launcher (it is built from
# Epic's official AppImage, unpacked and run in an FHS environment; nixpkgs
# now has its own epic-games-launcher, but that one packages the .deb, which
# renders a blank window on this machine — see the package's header).
{ config, lib, pkgs, ... }:

let
  cfg = config.programs.epic-games-launcher;

  # nixified's module owns the checkout/flake-attr defaults; fall back to the
  # conventional location when that module is not imported.
  dir =
    if (config.programs.nixified.directory or null) != null then
      config.programs.nixified.directory
    else
      "/etc/nixos";
  flakeAttr = config.programs.nixified.flakeAttr or "nixos";

  # Epic publishes new launcher builds several times a week, and the AppImage
  # inside the Nix store is read-only, so the launcher's own self-updater can
  # never write a new build (it fails silently and the version stays frozen
  # until someone rebuilds). This is that rebuild, unattended: bump the
  # vendored package to the CDN's current build, activate it, re-sign the boot
  # chain, and commit the bump. Anything short of a buildable closure is
  # reverted, so a bad upstream build can never stick.
  autoupdate = pkgs.writeShellApplication {
    name = "epic-games-launcher-autoupdate";
    runtimeInputs = [
      pkgs.git
      pkgs.nix
      pkgs.coreutils
      pkgs.gnugrep
      pkgs.nixos-rebuild
      pkgs.check-updates
      pkgs.util-linux
    ];
    text = ''
      set -euo pipefail

      DIR=${lib.escapeShellArg dir}
      FILE="pkgs/epic-games-launcher/default.nix"
      cd "$DIR"

      if [ ! -f "$FILE" ]; then
        echo "epic-games-launcher-autoupdate: $DIR/$FILE not found" >&2
        exit 2
      fi

      # This unit runs as root but the checkout belongs to the operator. Nix's
      # git fetcher (libgit2) and git itself both refuse a repository owned by
      # another user unless it is listed in safe.directory — that check has no
      # sudo/ownership bypass, so declare it once, here.
      if ! git config --global --get-all safe.directory 2>/dev/null | grep -qxF "$DIR"; then
        git config --global --add safe.directory "$DIR"
      fi

      # Edits below run as root and would leave root-owned files in the
      # checkout; remember the owner and hand it back after every write.
      owner="$(stat -c '%u:%g' "$FILE")"
      repo_user="$(stat -c %U "$FILE")"
      restore_owner() { chown "$owner" "$FILE" 2>/dev/null || true; }

      # --only keeps the timer off every other vendored package; --apply
      # prefetches the source hash, rewrites the version/hash lines and
      # build-checks the result.
      version_of() { grep -m1 -oE 'version = "[^"]+"' "$1" | sed 's/.*"\(.*\)"/\1/'; }
      before="$(version_of "$FILE")"
      backup="$(mktemp)"
      cp "$FILE" "$backup"
      if ! check-updates --apply --only epic-games-launcher; then
        cp "$backup" "$FILE"
        restore_owner
        rm -f "$backup"
        echo "epic-games-launcher-autoupdate: bump failed, $FILE reverted" >&2
        exit 1
      fi
      restore_owner

      after="$(version_of "$FILE")"
      if [ "$before" = "$after" ]; then
        echo "epic-games-launcher-autoupdate: current ($before), nothing to do"
        rm -f "$backup"
        exit 0
      fi

      echo "epic-games-launcher-autoupdate: $before -> $after, activating"
      if ! nixos-rebuild switch --flake "$DIR#${flakeAttr}"; then
        cp "$backup" "$FILE"
        restore_owner
        rm -f "$backup"
        echo "epic-games-launcher-autoupdate: rebuild failed, $FILE reverted" >&2
        exit 1
      fi
      rm -f "$backup"

      # A switch rewrites the boot manager and drops its Secure Boot
      # signatures on the Fortnite machine; re-sign so the next reboot works.
      if command -v cachyos-eac-sign >/dev/null 2>&1; then
        cachyos-eac-sign || \
          echo "epic-games-launcher-autoupdate: WARNING cachyos-eac-sign failed — run it before rebooting" >&2
      fi

      # Commit as the checkout's owner so the new objects in .git stay theirs
      # (root-created objects would break their next `git gc`).
      if git -C "$DIR" rev-parse --git-dir >/dev/null 2>&1; then
        runuser -u "$repo_user" -- git -C "$DIR" add -- "$FILE"
        if ! runuser -u "$repo_user" -- git -C "$DIR" diff --cached --quiet -- "$FILE"; then
          runuser -u "$repo_user" -- git -C "$DIR" commit \
            -m "chore(epic-games-launcher): $before -> $after" -- "$FILE"
        fi
      fi

      echo "epic-games-launcher-autoupdate: installed $after — restart the launcher to use it"
    '';
  };
in
{
  options.programs.epic-games-launcher = {
    enable = lib.mkEnableOption "the Epic Games Store launcher (native Linux Preview build)";

    package = lib.mkOption {
      type = lib.types.package;
      default = pkgs.epic-games-launcher;
      defaultText = "pkgs.epic-games-launcher";
      description = "The Epic Games Launcher package to install.";
    };

    autoUpdate = {
      enable = lib.mkEnableOption "follow Epic's launcher CDN automatically (bump, rebuild, sign, commit)";

      onCalendar = lib.mkOption {
        type = lib.types.str;
        default = "*-*-* 04:00:00";
        description = ''
          systemd OnCalendar expression for the auto-update run. Epic ships
          builds several times a week; a daily run keeps the local build
          within a day of upstream.
        '';
      };

      randomizedDelaySec = lib.mkOption {
        type = lib.types.str;
        default = "45m";
        description = "Random delay added to each run so fetches do not land on a fixed second.";
      };
    };
  };

  config = lib.mkIf cfg.enable {
    environment.systemPackages = [ cfg.package ];

    systemd.services.epic-games-launcher-autoupdate = lib.mkIf cfg.autoUpdate.enable {
      description = "Bump the vendored Epic Games Launcher to the current upstream build and switch";
      wants = [ "network-online.target" ];
      after = [
        "network-online.target"
        "dbus.service"
      ];
      path = [ config.nix.package ];
      # systemd starts units with no HOME; nix, git and check-updates all read
      # it (and check-updates resolves the checkout from NIXIFIED_DIR, whose
      # default is $HOME/nixos).
      environment = {
        HOME = "/root";
        NIXIFIED_DIR = dir;
        NIXIFIED_FLAKE = flakeAttr;
      };
      serviceConfig = {
        Type = "oneshot";
        ExecStart = "${autoupdate}/bin/epic-games-launcher-autoupdate";
        # A cold Fortnite build can take a while; do not let the default
        # 90 s startup timeout kill a legitimate rebuild.
        TimeoutStartSec = "1h";
        Nice = 10;
      };
    };

    systemd.timers.epic-games-launcher-autoupdate = lib.mkIf cfg.autoUpdate.enable {
      description = "Daily Epic Games Launcher auto-update";
      wantedBy = [ "timers.target" ];
      timerConfig = {
        OnCalendar = cfg.autoUpdate.onCalendar;
        RandomizedDelaySec = cfg.autoUpdate.randomizedDelaySec;
        Persistent = true;
      };
    };
  };

  meta.maintainers = [ ];
}

{ config, lib, pkgs, inputs, osConfig, ... }:

let
  bedrockPkg = inputs.bedrock-on-linux.packages.${pkgs.stdenv.hostPlatform.system}.default or null;

  # The packaged bedrock-on-linux binary is a steam-run wrapper, and steam-run
  # hands bubblewrap `--chdir "$(pwd)"` while mounting a fresh `--tmpfs /tmp`
  # inside the sandbox. A working directory under /tmp therefore does not exist
  # by the time bwrap chdirs, so the launch dies instantly with
  #   bwrap: Can't chdir to <cwd>: No such file or directory
  # A shell always starts in $HOME, which is bind-mounted, which is why the
  # terminal works while an app launcher spawning with a /tmp cwd does nothing
  # at all (the .desktop sets Terminal=false, so the error is discarded).
  # Pin the cwd to $HOME, and tee stderr to a log when it is not a terminal so
  # the next silent failure is readable. coreutils is referenced by store path
  # and ${var%/*} used in place of dirname, because a launcher can hand us a
  # minimal PATH with neither on it.
  bedrockLauncher = pkgs.writeShellScriptBin "bedrock-on-linux-launcher" ''
    set -u
    cd "$HOME" || exit 1
    if [ -t 2 ]; then
      exec ${lib.getExe bedrockPkg} "$@"
    fi
    log="$HOME/.local/share/bedrock-on-linux/launcher.log"
    ${lib.getExe' pkgs.coreutils "mkdir"} -p "''${log%/*}"
    exec ${lib.getExe bedrockPkg} "$@" >>"$log" 2>&1
  '';
in
{
  home.stateVersion = "26.05";

  # Activation aborts when a to-be-managed file differs from the store copy
  # and a stale backup of it already exists ("Existing file '...hm-backup'
  # would be clobbered"). Keep the historic .hm-backup naming and let
  # activation overwrite the stale backup instead of failing the switch.
  home.backupFileExtension = "hm-backup";
  home.overwriteBackup = true;

  # The one terminal this home guarantees: packages.nix installs ghostty for
  # the primary user (and home.nix points Luciole's terminal_command at it).
  # kitty is only in the guardian child templates (home/child.nix,
  # home/mstalt.nix) — it is NOT on the owner's PATH, so nothing may assume
  # it exists here. $TERMINAL makes that contract explicit for programs that
  # honour it instead of hardcoding a name.
  home.sessionVariables.TERMINAL = "ghostty";

  imports = [ ./packages.nix ./aria2.nix inputs.luciole.homeModules.default ]
    ++ (if (osConfig.my.features.spellChecker or false) then [ ./home-lexicon.nix ] else [ ]);

  xdg.enable = true;

  # FightPlanner — local AppImage kept in Downloads/aria2, exposed to app launcher.
  # The AppImage itself stays in place (379MB, not copied into /nix/store);
  # Home Manager installs the .desktop entry + icon so it shows up in Hyprland launchers.
  # Requires programs.appimage.enable + binfmt (already set in configuration.nix).
  #
  # Gated on an explicit feature flag (my.features.fightplanner, hosts/<name>.nix)
  # rather than an eval-time builtins.pathExists on the AppImage: eval must not
  # depend on live filesystem state, or the same flake evaluates differently
  # between machines and invocations. Flip the flag on once the AppImage is in
  # ~/Downloads/aria2; the entry points at the file by version.
  xdg.desktopEntries.fightplanner = lib.mkIf osConfig.my.features.fightplanner {
    name = "FightPlanner";
    comment = "FightPlanner 4.0 - Your Ultimate Mod Manager";
    exec = "${config.home.homeDirectory}/Downloads/aria2/FightPlanner-4.0.0-beta.13-linux-x86_64.AppImage --no-sandbox %U";
    icon = "fightplanner";
    terminal = false;
    type = "Application";
    categories = [ "Utility" ];
    mimeType = [ "x-scheme-handler/fightplanner" ];
    settings = {
      StartupWMClass = "FightPlanner";
      X-AppImage-Version = "4.0.0-beta.13";
    };
  };

  home.file.".local/share/icons/hicolor/512x512/apps/fightplanner.png".source = ./files/fightplanner.png;

  # Two-disk data pool (see the mergerfs-pool unit in configuration.nix).
  # ~/pool is the union of /home/pool and /mnt/data/pool, so anything written
  # there goes to whichever SSD has the most free space.
  #
  # The gate wraps the whole entry, not just its `source`. Writing
  #   home.file."pool".source = lib.mkIf cond ...
  # still defines the attribute *name*, so on a host without /mnt/data the
  # entry exists with neither source nor text and evaluation dies with
  #   error: The option `home.file.pool.source' was accessed but has no value
  #   defined
  # which breaks the entire rebuild, not just the ~/pool link.
  home.file."pool" = lib.mkIf (osConfig.fileSystems ? "/mnt/data") {
    source = config.lib.file.mkOutOfStoreSymlink "/mnt/pool";
  };

  # Epic Games Launcher — Epic's first-party native Linux client (Preview
  # since 2026-10-14) and the expected delivery vehicle for Fortnite on
  # Linux. The package is installed system-wide by modules/epic-games-launcher.nix;
  # the entry + icon are placed here because, as with BedrockOnLinux below,
  # the Home Manager profile's share/applications is not scanned by the
  # launcher while ~/.local/share/applications always is.
  home.file.".local/share/applications/epic-games-launcher.desktop" = lib.mkIf osConfig.my.features.epicGamesLauncher {
    text = ''
      [Desktop Entry]
      Type=Application
      Name=Epic Games Launcher
      GenericName=Epic Games Store
      Comment=Epic Games Store launcher
      Exec=${lib.getExe osConfig.programs.epic-games-launcher.package} %u
      Icon=EpicGamesLauncher
      Terminal=false
      Categories=Game;
      StartupWMClass=EpicGamesLauncher
      MimeType=x-scheme-handler/com.epicgames.launcher;
    '';
  };

  home.file.".local/share/icons/hicolor/256x256/apps/EpicGamesLauncher.png" = lib.mkIf osConfig.my.features.epicGamesLauncher {
    source = "${osConfig.programs.epic-games-launcher.package}/share/icons/hicolor/256x256/apps/EpicGamesLauncher.png";
  };

  # Zed — high-performance multiplayer code editor (Zed Industries). The
  # package ships the editor binary + icons in the nix store; the desktop
  # entry is hand-placed because the Hyprland launchers scan
  # ~/.local/share/applications, not the Home Manager profile share dir.
  home.file.".local/share/applications/zed.desktop".source = "${pkgs.zed-editor}/share/applications/dev.zed.Zed.desktop";

  home.file.".local/share/icons/hicolor/512x512/apps/zed.png".source = "${pkgs.zed-editor}/share/icons/hicolor/512x512/apps/zed.png";

  # T3 Code — the agent control plane. T3 drives coding agents through
  # "provider instances" kept in its own settings file
  # (~/.t3/userdata/settings.json — the server resolves settings as
  # $T3CODE_HOME/userdata/settings.json, NOT ~/.t3/settings.json);
  # its `opencode` driver asks OpenCode for the inventory of upstream
  # providers, so every model OpenCode can reach shows up in T3's model
  # picker. The provider instance itself is seeded by the activation hook
  # below (T3 owns that file and rewrites it from its own UI, so a managed
  # file or symlink would break its writes).
  home.activation.t3CodeOpencodeProvider = lib.hm.dag.entryAfter [ "installPackages" ] ''
    ${lib.getExe pkgs.python3} - "${config.home.homeDirectory}/.t3/userdata/settings.json" "${lib.getExe pkgs.opencode}" <<'PY'
    import json, os, sys

    path, binary = sys.argv[1], sys.argv[2]
    try:
        os.makedirs(os.path.dirname(path), exist_ok=True)
        try:
            with open(path) as handle:
                data = json.load(handle)
        except Exception:
            data = {}
        if not isinstance(data, dict):
            data = {}
        instances = data.get("providerInstances")
        if not isinstance(instances, dict):
            instances = {}
        instance = instances.get("opencode")
        if not isinstance(instance, dict):
            instance = {}
        instance["driver"] = "opencode"
        instance.setdefault("displayName", "OpenCode")
        instance["enabled"] = True
        driver_config = instance.get("config")
        if not isinstance(driver_config, dict):
            driver_config = {}
        driver_config["enabled"] = True
        driver_config["binaryPath"] = binary
        instance["config"] = driver_config
        instances["opencode"] = instance
        data["providerInstances"] = instances
        with open(path, "w") as handle:
            json.dump(data, handle, indent=2)
            handle.write("\n")
    except Exception as error:
        print("t3-code: could not seed the OpenCode provider instance: %s" % error, file=sys.stderr)
    PY
  '';

  # 9Router → opencode provider. A merge, not a managed file: the user's
  # other providers and MCP servers stay untouched, and the model catalog is
  # refreshed from /v1/models whenever the router is reachable. The API key
  # lives outside the store at ~/.config/9router/key.
  home.activation.opencode9routerProvider = lib.mkIf osConfig.my.features.aiRouter (
    lib.hm.dag.entryAfter [ "installPackages" ] ''
      ${lib.getExe pkgs.python3} ${./scripts/opencode-9router-sync.py} \
        "${config.home.homeDirectory}/.config/opencode/opencode.jsonc" \
        "${config.home.homeDirectory}/.config/9router/key" \
        "http://127.0.0.1:20128/v1"
    ''
  );

  # BedrockOnLinux — replaces the desktop entry shipped in the package, which
  # runs `bedrock-on-linux` directly and so breaks under an app launcher; see
  # bedrockLauncher above.
  #
  # Written as a home.file rather than xdg.desktopEntries because that option
  # installs into the Home Manager profile's share/applications, and on this
  # system neither the profile's share dir nor ~/.local/share/applications is
  # symlinked from it, so entries declared that way never reach the launcher
  # (fightplanner.desktop here is a hand-placed file from before HM was set up,
  # for the same reason). ~/.local/share is XDG_DATA_HOME, so it is always
  # scanned and takes precedence over the package's copy in the system profile
  # — one entry in the menu, and it is the fixed one.
  home.file.".local/share/applications/bedrock-on-linux.desktop" = lib.mkIf osConfig.my.features.bedrock {
    text = ''
      [Desktop Entry]
      Type=Application
      Name=BedrockOnLinux
      GenericName=Minecraft Bedrock Launcher
      Comment=Run Minecraft Bedrock (Windows GDK) on Linux, multiplayer included
      Exec=${lib.getExe bedrockLauncher} gui
      Icon=bedrock-on-linux
      Terminal=false
      Categories=Game;ActionGame;
      Keywords=minecraft;bedrock;gdk;wine;proton;mcbe;
      StartupNotify=true
      StartupWMClass=BedrockOnLinux
      Actions=Play;

      [Desktop Action Play]
      Name=Play without the launcher
      Exec=${lib.getExe bedrockLauncher} play
    '';
  };

  # NOTE: `tt` used to be a handwritten home.file wrapper here; it is now the
  # `tt-offline` package (pkgs/tt-offline, in packages.nix) — same overlay
  # pattern as tiktok-desktop. Kept the python env in packages.nix for dev
  # (`python3 cli.py` from the checkout, pytest).

  # delta-local — the local truth-first study assistant. The unpacked
  # extension lives in ~/.local/share/delta-local/extension so Chromium can
  # load it directly (`delta-local launch`); the brain configuration is
  # mirrored to ~/.config/delta-local/brain.json for scripts and CLIs.
  home.file.".local/share/delta-local/extension" = lib.mkIf osConfig.my.features.deltaLocal {
    source = "${osConfig.my.deltaLocal.package}/share/delta-local/extension";
    recursive = true;
  };

  home.file.".config/delta-local/brain.json" = lib.mkIf osConfig.my.features.deltaLocal {
    text = builtins.toJSON {
      inherit (osConfig.my.deltaLocal.brain) provider baseUrl reasonerModel classifierModel;
    };
  };

  xdg.configFile = {
    "fish/config.fish".source = ./dotfiles/fish/config.fish;

    "btop/btop.conf" = { source = ./dotfiles/btop/btop.conf; force = false; };

    "yazi/yazi.toml".source = ./dotfiles/yazi/yazi.toml;
  };

  # Fish shell — config managed via xdg.configFile, binary via packages.nix
  # programs.fish.enable intentionally omitted to avoid HM auto-generating config.fish

  programs.zoxide.enable = true;
  programs.mise.enable = true;
  programs.fzf.enable = true;
  programs.eza.enable = true;

  # ---- tmux, configured everywhere; the hub stays per host ------------
  # tmux is the default shell environment, so its configuration must not be
  # gated on the hub. `my.persistentShell` is a *host* feature (sshd, the
  # win-pc alias, the boot-time hub service in systemd.user.services below),
  # and hosts/_generic.nix leaves it off — which used to mean a template
  # machine had no tmux config at all. resurrect/continuum give reboot
  # survival with or without a hub; the rest of the config lives in
  # dotfiles/tmux/tmux.conf (extraConfig) and the plugins are appended after
  # it by home-manager.
  programs.tmux = {
    enable = true;
    mouse = true;
    keyMode = "vi";
    historyLimit = 50000;
    extraConfig = builtins.readFile ./dotfiles/tmux/tmux.conf;
    plugins = [
      {
        plugin = pkgs.tmuxPlugins.resurrect;
        extraConfig = ''
          set -g @resurrect-capture-pane-contents 'on'
          set -g @resurrect-strategy-nvim 'session'
        '';
      }
      {
        plugin = pkgs.tmuxPlugins.continuum;
        extraConfig = ''
          set -g @continuum-restore 'on'
          set -g @continuum-save-interval '15'
        '';
      }
    ];
  };

  # ssh aliases. win-pc = the Windows box this machine remotes INTO
  # (jakep@192.168.1.108; this host's ~/.ssh/id_ed25519 is authorized there,
  # host key pinned in ~/.ssh/known_hosts as SHA256:Y7XQ...+Hw, verified
  # 2026-11-11). dramatis = this machine, for attaching to the hub from any
  # other device (win-pc included — add its key to authorized_keys, see
  # docs/PERSISTENT-SHELL.md).
  #
  # Written as a REAL 0600 file via activation, not via programs.ssh: HM
  # symlinks store files, whose target here is owned by `nobody`, and
  # OpenSSH refuses such configs with "Bad owner or permissions" — which is
  # exactly what killed `ssh win-pc` inside the tmux win window.
  home.activation.persistentShellSshConfig = lib.mkIf osConfig.my.persistentShell.enable (
    lib.hm.dag.entryAfter [ "writeBoundary" ] ''
      $DRY_RUN_CMD mkdir -p "$HOME/.ssh"
      $DRY_RUN_CMD install -m600 ${pkgs.writeText "ssh-config-persistent-shell" ''
        Host win-pc
            HostName 192.168.1.108
            User jakep
            # Moved off 22 by secure-tunnel (2026-11-18); alias users pick it
            # up automatically, including ssh-win and the 38418 forward.
            Port 2222
            IdentityFile ~/.ssh/id_ed25519
            ServerAliveInterval 60

        Host dramatis
            # DHCP address, so use the mDNS name instead of a literal IP:
            # avahi advertises dramatis.local and win-pc resolves it to the
            # current address (verified 2026-11-16: ping -n 1 dramatis.local
            # answered). A literal IP here goes stale every time DHCP or the
            # MAC randomisation in modules/spectrum-bypass.nix hands out a new
            # one. Once my.features.dramatis enables Tailscale
            # (modules/remote-access.nix), dramatis.<tailnet>.ts.net is the
            # better target for off-LAN use.
            HostName dramatis.local
            User ${osConfig.ryoku.host.username}
            IdentityFile ~/.ssh/id_ed25519
            ServerAliveInterval 60

        Host *
            ServerAliveInterval 60
            ServerAliveCountMax 3
      ''} "$HOME/.ssh/config"
    ''
  );

  # Auto-attach snippet (conf.d runs before config.fish, so it cannot rely on
  # ~/.local/bin being on PATH yet — it calls tmux directly).
  xdg.configFile."fish/conf.d/persistent-shell.fish" = lib.mkIf osConfig.my.persistentShell.enable {
    source = ./dotfiles/fish/conf.d/persistent-shell.fish;
  };

  # Helper behind the tmux `g`/`l` toggle bindings (dotfiles/tmux/tmux.conf):
  # jumps to a hub window, creating it (e.g. `ssh-win`) when missing.
  home.file.".local/bin/tmux-win" = lib.mkIf osConfig.my.persistentShell.enable {
    source = ./dotfiles/bin/tmux-win;
    executable = true;
  };

  # The win window's shell. Not plain `ssh win-pc`: this wrapper reconnects
  # with backoff when the peer reboots / sleeps / loses wifi, so the window
  # repairs itself instead of holding a dead pane. `exit` still closes it.
  home.file.".local/bin/ssh-win" = lib.mkIf osConfig.my.persistentShell.enable {
    source = ./dotfiles/bin/ssh-win;
    executable = true;
  };

  # Keep the hub alive from boot (the module sets linger = true): create the
  # "main" session with its local + win-pc windows if nothing is there, so the
  # first terminal — or the first `ssh dramatis` — attaches instantly, and
  # continuum/resurrect restores everything across reboots.
  systemd.user.services.tmux-hub = lib.mkIf osConfig.my.persistentShell.enable {
    Unit.Description = "Persistent tmux hub (session 'main' with local + win-pc windows)";
    Service = {
      Type = "oneshot";
      RemainAfterExit = true;
      ExecStart = "${pkgs.writeShellScript "tmux-hub" ''
        T=${pkgs.tmux}/bin/tmux
        if ! $T has-session -t main 2>/dev/null; then
          $T new-session -d -s main -n local
          # ssh-win (not plain ssh) so the window survives the peer rebooting.
          $T new-window -t main -n win "$HOME/.local/bin/ssh-win"
          $T select-window -t main:local
        fi
      ''}";
      ExecStop = "${pkgs.tmux}/bin/tmux kill-server";
    };
    Install.WantedBy = [ "default.target" ];
  };

  # MangoHud — FPS / frametime / CPU-GPU overlay. Opt-in per game
  # (Steam Launch Options: `mangohud %command%`, or combined
  # `gamemoderun mangohud %command%`), so browsers etc. stay unhooked.
  # Config lives at ~/.config/MangoHud/MangoHud.conf; tweak live with Goverlay.
  programs.mangohud = lib.mkIf osConfig.my.features.gaming {
    enable = true;
    enableSessionWide = false;
    settings = {
      fps = true;
      frametime = true;
      frame_timing = 1;
      cpu_stats = true;
      gpu_stats = true;
      gpu_core_clock = true;
      gpu_mem_clock = true;
      vram = true;
      ram = true;
      vulkan_driver = true;
      gamemode = true;
      position = "top-right";
      font_size = 20;
    };
  };

  # Fixed: WantedBy now matches PartOf/After (graphical-session), adds PATH for node/curl,
  # journal logging, and proper network-online ordering. Previously WantedBy default.target
  # conflicted with PartOf graphical-session.target and manual symlink caused
  # "would be clobbered" on switch — now fully managed by Home Manager.
  systemd.user.services.study-os = lib.mkIf osConfig.my.features.studyos {
    Unit = {
      Description = "Study OS — backend + frontend";
      After = [ "graphical-session.target" "network-online.target" ];
      Wants = [ "network-online.target" ];
      PartOf = [ "graphical-session.target" ];
    };
    Service = {
      Type = "simple";
      ExecStart = "${config.home.homeDirectory}/Study/start-lan.sh --quiet";
      WorkingDirectory = "${config.home.homeDirectory}/Study";
      Restart = "on-failure";
      RestartSec = 5;
      # Ensure node, npm, curl, bash are on PATH for start-lan.sh's `node`, `npx vite`, `curl` calls
      Environment = [
        "MODE=local"
        "PATH=${lib.makeBinPath [ pkgs.nodejs pkgs.bash pkgs.curl pkgs.procps pkgs.coreutils ]}:${config.home.homeDirectory}/Study/node_modules/.bin:/run/current-system/sw/bin"
      ];
      StandardOutput = "journal";
      StandardError = "journal";
      # start-lan.sh backgrounds node+vite and then `wait`; mixed ensures children are killed on stop
      KillMode = "mixed";
      TimeoutStopSec = "20";
      # Runtime hardening (Study OS holds live session cookies at runtime):
      # no privilege escalation, private /tmp, read-only system view, narrow
      # syscall + address families. Study dir stays writable (db/uploads).
      # If the service ever fails to start after this, comment this block out
      # first when diagnosing — then tell the Study OS agent which directive
      # broke it. Apply with: home-manager switch --flake ~/nixos
      NoNewPrivileges = true;
      PrivateTmp = true;
      ProtectSystem = "strict";
      # Study dir (db/uploads) + user runtime dir (%t = /run/user/$UID:
      # D-Bus user bus lives here — headless render browsers need it for
      # keyring cookie decryption; without %t, render-verify goes blind).
      ReadWritePaths = [ "${config.home.homeDirectory}/Study" "%t" ];
      # AF_NETLINK is required: Node's os.networkInterfaces() (libuv
      # getifaddrs) uses a netlink socket; without it it fails errno 97
      # (EAFNOSUPPORT) and vite's dev server dies at startup while printing
      # its banner. Verified via systemd-run.
      RestrictAddressFamilies = [ "AF_UNIX" "AF_INET" "AF_INET6" "AF_NETLINK" ];
      SystemCallFilter = "@system-service";
    };
    Install = {
      WantedBy = [ "graphical-session.target" ];
    };
  };

  # ---- Luciole (native Wayland file manager) -----------------------------
  # Package, GVfs and the binary cache live in modules/luciole.nix. This is
  # the declarative base configuration; Luciole's own Settings dialog keeps
  # writing ~/.config/luciole/settings.toml, which takes precedence at runtime.
  #
  # thumbnail_policy = "all": ~/pool is mergerfs (FUSE), which the default
  # "local" policy skips, so thumbnails there would never load.
  programs.luciole = {
    enable = true;
    settings.browser = {
      color_scheme = "auto";
      view_mode = "grid";
      show_preview = true;
      preview_width = 340;
      density = "compact";
      thumbnail_policy = "all";
      terminal_command = "ghostty";
      directories_first = true;
      show_hidden = false;
      always_show_tab_bar = true;
      restore_last_window = true;
    };
  };

  # Ryoku writes its matugen palette to ~/.cache/ryoku/colors.json whenever the
  # wallpaper/theme changes; Luciole reads ~/.config/luciole/colors.toml and
  # hot-reloads it. Bridge the two so Luciole follows Ryoku's theme instead of
  # Noctalia's template (Noctalia is not installed here).
  home.file.".local/bin/luciole-colors" = {
    source = ./files/luciole-colors.py;
    executable = true;
  };

  systemd.user.services.luciole-colors = {
    Unit.Description = "Bridge Ryoku's matugen palette into Luciole's colors.toml";
    Service = {
      Type = "oneshot";
      ExecStart = "${config.home.homeDirectory}/.local/bin/luciole-colors";
    };
  };

  systemd.user.paths.luciole-colors = {
    Unit.Description = "Re-run the Luciole palette bridge when Ryoku regenerates colors";
    Path.PathModified = "${config.home.homeDirectory}/.cache/ryoku/colors.json";
    Install.WantedBy = [ "default.target" ];
  };

  # Theme before the first launch after a switch, not only at next login.
  home.activation.lucioleColors = lib.hm.dag.entryAfter [ "linkGeneration" ] ''
    $DRY_RUN_CMD ${pkgs.python3}/bin/python3 ${./files/luciole-colors.py} || true
  '';
}
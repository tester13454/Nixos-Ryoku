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

  # OmniRoute's models are the ones the gateway actually serves for this
  # key (its /v1/models catalogue), not the `auto/*` routing aliases: those
  # aliases are dispatched server-side to upstreams the operator may not
  # have provisioned, so advertising them made the picker offer models that
  # could not actually be used. Keep this list in sync with the gateway:
  #   curl -s http://127.0.0.1:20128/v1/models (with the client key)
  omnirouteModels = [
    "kiro/claude-haiku-4.5"
    "kiro/claude-sonnet-4.5"
    "kiro/deepseek-3.2"
    "kiro/glm-5"
    "kiro/minimax-m2.1"
    "kiro/minimax-m2.5"
    "kiro/qwen3-coder-next"
    "kr/claude-haiku-4.5"
    "kr/claude-sonnet-4.5"
    "kr/deepseek-3.2"
    "kr/glm-5"
    "kr/minimax-m2.1"
    "kr/minimax-m2.5"
    "kr/qwen3-coder-next"
  ];
in
{
  home.stateVersion = "26.05";

  # Activation aborts when a to-be-managed file differs from the store copy
  # and a stale backup of it already exists ("Existing file '...hm-backup'
  # would be clobbered"). Keep the historic .hm-backup naming and let
  # activation overwrite the stale backup instead of failing the switch.
  home.backupFileExtension = "hm-backup";
  home.overwriteBackup = true;

  imports = [ ./packages.nix ./aria2.nix ] ++ (if (osConfig.my.features.spellChecker or false) then [ ./home-lexicon.nix ] else [ ]);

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
  # picker.
  #
  # OmniRoute reaches T3 through that chain: the global OpenCode config
  # below declares an `omniroute` provider (OpenAI-compatible) pointing at
  # the local gateway (127.0.0.1:20128/v1, see modules/ai-repair.nix). The
  # gateway's client key never enters the store — OpenCode reads it from
  # ~/.config/rea-studio/omniroute.key (the file REA Studio uses), and the
  # activation hook below guarantees that file exists, so the {file:...}
  # reference can never turn into a hard OpenCode config error.
  home.file.".config/opencode/opencode.json" = lib.mkIf osConfig.my.features.aiRepairOmniroute {
    text = builtins.toJSON {
      "$schema" = "https://opencode.ai/config.json";
      autoupdate = false;
      share = "disabled";
      provider.omniroute = {
        npm = "@ai-sdk/openai-compatible";
        name = "OmniRoute";
        options = {
          baseURL = "http://127.0.0.1:20128/v1";
          apiKey = "{file:${config.home.homeDirectory}/.config/rea-studio/omniroute.key}";
        };
        models = lib.genAttrs omnirouteModels (id: { name = id; });
      };
    };
  };

  # T3 owns ~/.t3/userdata/settings.json and rewrites it from its own UI,
  # so the OpenCode provider instance is seeded by a merge instead of a
  # managed file: a Home Manager symlink there would be read-only and would
  # break T3's own writes. The binary path is pinned to the store path so
  # the instance also works when T3 is started from the app launcher, where
  # the login PATH is not present.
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

  # The OmniRoute client key lives outside the store: created empty here
  # (mode 600) and filled by the operator, or by REA Studio's Setup panel,
  # which writes the same path.
  home.activation.omnirouteClientKey = lib.hm.dag.entryAfter [ "installPackages" ] ''
    key="$HOME/.config/rea-studio/omniroute.key"
    if [ ! -e "$key" ]; then
      umask 077
      mkdir -p "$HOME/.config/rea-studio"
      : > "$key"
    fi
    chmod 600 "$key" || true
  '';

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
}
{ config, lib, pkgs, inputs, osConfig, ... }:

let
  bedrockPkg = inputs.bedrock-on-linux.packages.${pkgs.stdenv.hostPlatform.system}.default;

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

  imports = [ ./packages.nix ./aria2.nix ./home-lexicon.nix ];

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
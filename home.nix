{ config, lib, pkgs, inputs, ... }: {
  home.username = "mst";
  home.homeDirectory = "/home/mst";
  home.stateVersion = "26.05";

  imports = [ ./packages.nix ./aria2.nix ];

  xdg.enable = true;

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

  # Fixed: WantedBy now matches PartOf/After (graphical-session), adds PATH for node/curl,
  # journal logging, and proper network-online ordering. Previously WantedBy default.target
  # conflicted with PartOf graphical-session.target and manual symlink caused
  # "would be clobbered" on switch — now fully managed by Home Manager.
  systemd.user.services.study-os = {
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
    };
    Install = {
      WantedBy = [ "graphical-session.target" ];
    };
  };
}
{
  config,
  lib,
  pkgs,
  ...
}:
let
  cfg = config.my.reaStudio;
  user = config.ryoku.host.username;
  homeDir = config.users.users.${user}.home;
in {
  options.my.reaStudio = {
    enable = lib.mkEnableOption "Rea Studio (enabled by default when my.features.rea is on)";
    port = lib.mkOption {
      type = lib.types.port;
      default = 8733;
      description = "Loopback port for the Rea Studio web UI.";
    };
    model = lib.mkOption {
      type = lib.types.strMatching "[A-Za-z0-9._:/+@-]+";
      default = "kr/claude-sonnet-4.5";
      description = "Default OmniRoute model id used by the analysis agent.";
    };
    provider = lib.mkOption {
      type = lib.types.enum [ "omniroute" ];
      default = "omniroute";
      description = "Model provider. OmniRoute is the local gateway on 127.0.0.1:20128.";
    };
    jobTimeout = lib.mkOption {
      type = lib.types.ints.positive;
      default = 3600;
      description = "Hard timeout for one analysis job, in seconds.";
    };
  };

  config = lib.mkMerge [
    {
      my.reaStudio.enable = lib.mkDefault config.my.features.rea;
    }

    (lib.mkIf cfg.enable {
      assertions = [
        {
          assertion = cfg.provider != "omniroute" || config.my.features.aiRepairOmniroute;
          message = "my.reaStudio.provider = \"omniroute\" requires my.features.aiRepairOmniroute = true (the local gateway on 127.0.0.1:20128).";
        }
        {
          assertion = cfg.provider != "omniroute" || config.my.features.aiRepair;
          message = "my.reaStudio.provider = \"omniroute\" currently requires my.features.aiRepair = true, because modules/ai-repair.nix gates the OmniRoute container on that feature.";
        }
      ];

      home-manager.users.${user} = {
        home.packages = [
          pkgs.rea-agents
          pkgs.rea-studio
          pkgs.ghidra
          pkgs.jdk21
          pkgs.procps
          pkgs.zenity
        ];

        home.sessionVariables = {
          GHIDRA_INSTALL_DIR = "${pkgs.ghidra}/lib/ghidra";
          JAVA_HOME = "${pkgs.jdk21}";
          REA_ANALYSIS_PROVIDER = "ghidra";
          OMNIROUTE_URL = "http://127.0.0.1:20128/v1";
        };

        home.file.".local/share/applications/rea-studio.desktop".text = ''
          [Desktop Entry]
          Type=Application
          Name=REA Studio
          GenericName=Reverse-Engineering Studio
          Comment=Analyze binaries and applications with REA, Ghidra, OmniRoute and opencode
          Exec=${pkgs.coreutils}/bin/env REA_STUDIO_PORT=${toString cfg.port} ${pkgs.rea-studio}/bin/rea-studio-open
          Icon=${pkgs.rea-studio}/share/icons/hicolor/scalable/apps/rea-studio.svg
          Terminal=false
          Categories=Development;Utility;
          Keywords=reverse engineering;ghidra;disassembly;decompiler;binary;malware;
          StartupNotify=true
          StartupWMClass=ReaStudio
        '';

        systemd.user.services.rea-studio = {
          Unit = {
            Description = "Rea Studio — local REA reverse-engineering UI";
            After = [ "graphical-session.target" "network-online.target" ];
            Wants = [ "network-online.target" ];
            PartOf = [ "graphical-session.target" ];
          };
          Service = {
            Type = "simple";
            ExecStart = "${pkgs.rea-studio}/bin/rea-studio --host 127.0.0.1 --port ${toString cfg.port} --model ${cfg.model}";
            WorkingDirectory = homeDir;
            Restart = "on-failure";
            RestartSec = 5;
            Environment = [
              "REA_STUDIO_PORT=${toString cfg.port}"
              "REA_STUDIO_MODEL=${cfg.model}"
              "REA_STUDIO_PROVIDER=${cfg.provider}"
              "REA_STUDIO_JOB_TIMEOUT=${toString cfg.jobTimeout}"
              "REA_STUDIO_STATE_DIR=${homeDir}/.local/state/rea-studio"
              "GHIDRA_INSTALL_DIR=${pkgs.ghidra}/lib/ghidra"
              "JAVA_HOME=${pkgs.jdk21}"
              "REA_ANALYSIS_PROVIDER=ghidra"
              "OMNIROUTE_URL=http://127.0.0.1:20128/v1"
            ];
            StandardOutput = "journal";
            StandardError = "journal";
            NoNewPrivileges = true;
            PrivateTmp = true;
            RestrictAddressFamilies = [ "AF_UNIX" "AF_INET" "AF_INET6" "AF_NETLINK" ];
          };
          Install.WantedBy = [ "graphical-session.target" ];
        };
      };
    })
  ];
}

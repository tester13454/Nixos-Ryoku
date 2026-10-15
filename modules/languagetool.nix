{ config, lib, pkgs, ... }:
{
  config = lib.mkIf config.my.features.languagetool {
    services.languagetool = {
      enable = true;
      port = 8081;
      public = false;
      jvmOptions = [ "-Xmx3g" ];
      settings.languageModel = "/var/lib/languagetool/ngrams";
    };

    systemd.tmpfiles.rules = [
      "d /var/lib/languagetool 0755 root root -"
      "d /var/lib/languagetool/ngrams 0755 root root -"
    ];

    systemd.services.lt-proxy = {
      description = "LanguageTool Groq-augmenting proxy";
      after = [ "network-online.target" "languagetool.service" ];
      wants = [ "network-online.target" ];
      wantedBy = [ "multi-user.target" ];
      serviceConfig = {
        User = config.ryoku.host.username;
        EnvironmentFile = "/home/mst/.config/lt-proxy.env";
        ExecStart = "${pkgs.python3}/bin/python3 /home/mst/nixos/scripts/proxy.py";
        Restart = "on-failure";
      };
    };
  };
}

{ config, lib, pkgs, ... }:
{
  config = lib.mkIf config.my.features.spellChecker {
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
      # Leading dash: a missing env file must not break `nixos-rebuild switch`
      # itself (the unit fails below with instructions instead).
      serviceConfig = {
        User = config.ryoku.host.username;
        EnvironmentFile = "-${config.ryoku.host.homeDirectory}/.config/lt-proxy.env";
        # proxy.py is copied into the store at eval time — the unit must
        # not depend on the live flake checkout surviving at $FLAKE_DIR.
        ExecStart = "${pkgs.python3}/bin/python3 ${../scripts/proxy.py}";
        Restart = "on-failure";
      };
      # Fail fast with the fix, not a bare EnvironmentFile error.
      serviceConfig.ExecStartPre =
        "${pkgs.writeShellScript "lt-proxy-secret-check" ''
          if [ ! -s "${config.ryoku.host.homeDirectory}/.config/lt-proxy.env" ]; then
            echo "lt-proxy: missing ${config.ryoku.host.homeDirectory}/.config/lt-proxy.env (GROQ_API_KEY) — see secrets/lt-proxy.env.example + scripts/provision-secrets.sh" >&2
            exit 1
          fi
        ''}";
    };
  };
}

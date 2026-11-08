{ config, lib, pkgs, ... }:
let
  downloadDir = "${config.home.homeDirectory}/Downloads/aria2";
  stateDir = "${config.xdg.dataHome}/aria2";
  sessionFile = "${stateDir}/session";
  staticConfig = config.xdg.configFile."aria2/aria2.conf".source;
  startAria2 = pkgs.writeShellScript "aria2-secure-start" ''
    set -euo pipefail
    runtimeDir="''${XDG_RUNTIME_DIR:-/run/user/$(id -u)}/aria2"
    credentialFile="''${CREDENTIALS_DIRECTORY:-}/aria2-rpc-secret"
    runtimeConfig="$runtimeDir/aria2.conf"
    umask 077
    mkdir -p "$runtimeDir" "${stateDir}"
    if [ ! -s "$credentialFile" ]; then
      echo "aria2: missing RPC credential ($HOME/.config/aria2/rpc-secret) — run scripts/provision-secrets.sh" >&2
      exit 1
    fi
    if [ ! -e "${sessionFile}" ]; then
      : > "${sessionFile}"
    fi
    secret="$(cat "$credentialFile")"
    if [ -z "$secret" ]; then
      echo "aria2: empty RPC credential — delete $HOME/.config/aria2/rpc-secret and run scripts/provision-secrets.sh" >&2
      exit 1
    fi
    tmpConfig="$runtimeConfig.tmp"
    {
      cat "${staticConfig}"
      printf 'rpc-secret=%s\n' "$secret"
    } > "$tmpConfig"
    chmod 600 "$tmpConfig"
    mv -f "$tmpConfig" "$runtimeConfig"
    exec ${lib.getExe pkgs.aria2} --conf-path="$runtimeConfig" --enable-rpc
  '';
in
{
  programs.aria2 = {
    enable = true;
    package = pkgs.aria2;
    systemd.enable = false;
    settings = {
      dir = downloadDir;
      continue = true;
      check-integrity = true;
      remote-time = true;
      http-accept-gzip = true;
      check-certificate = true;
      uri-selector = "feedback";
      max-concurrent-downloads = 5;
      split = 16;
      max-connection-per-server = 16;
      min-split-size = "1M";
      piece-length = "1M";
      file-allocation = "falloc";
      no-file-allocation-limit = "5M";
      disk-cache = "64M";
      max-tries = 10;
      retry-wait = 5;
      timeout = 60;
      connect-timeout = 20;
      save-session = sessionFile;
      input-file = sessionFile;
      save-session-interval = 60;
      log-level = "warn";
      enable-rpc = true;
      rpc-listen-all = false;
      rpc-listen-port = 6800;
      # No browser client uses this RPC (only local tooling + the secret),
      # so cross-origin browser requests are denied outright — rpc-secret
      # stays the auth for local clients. If you ever add a web UI (e.g.
      # aria-ng), it must be served from an allowed origin or this flips
      # back to true deliberately.
      rpc-allow-origin-all = false;
      enable-dht = true;
      dht-listen-port = 6881;
      listen-port = 6881;
      bt-enable-lpd = true;
      bt-max-peers = 50;
      bt-save-metadata = true;
      bt-load-saved-metadata = true;
      max-overall-upload-limit = "2M";
      max-upload-limit = "1M";
      seed-ratio = 1.0;
      seed-time = 30;
      bt-detach-seed-only = true;
    };
  };

  systemd.user.services.aria2 = {
    Unit = {
      Description = "Aria2 download daemon";
      Documentation = "man:aria2c(1)";
      After = [ "network-online.target" ];
      Wants = [ "network-online.target" ];
      X-Restart-Triggers = [ "${staticConfig}" ];
    };
    Service = {
      ExecStart = "${startAria2}";
      Restart = "on-failure";
      RestartSec = 5;
      UMask = "0077";
      LoadCredential = "aria2-rpc-secret:${config.home.homeDirectory}/.config/aria2/rpc-secret";
      StandardOutput = "journal";
      StandardError = "journal";
    };
    Install = {
      WantedBy = [ "default.target" ];
    };
  };
}

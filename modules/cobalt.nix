# Cobalt media backend container (Podman backend).
#
# The image is pinned rather than :latest: a mutable tag makes deployments
# non-reproducible (an unseen upstream update would change behavior on the
# next pull without any config change). Bumping it is a deliberate edit.
{ config, lib, pkgs, ... }:

let
  image = "ghcr.io/imputnet/cobalt:7.10.2";

  # Pulling the image is a preflight, not a side effect of starting the
  # container. On a fresh machine the image is absent, and the pull that
  # virtualisation.oci-containers runs as the container unit's first step
  # raced boot: it needed DNS/network before network-online.target, failed
  # once, never retried, and left Cobalt stopped until someone restarted the
  # unit by hand. This retries and the container is ordered after it.
  pullImage = pkgs.writeShellScript "preflight-cobalt-image" ''
    set -uo pipefail
    for attempt in 1 2 3 4 5; do
      if ${pkgs.podman}/bin/podman image exists "${image}"; then
        echo "preflight/cobalt: image ${image} present, skipping"
        exit 0
      fi
      if ${pkgs.podman}/bin/podman pull "${image}"; then
        echo "preflight/cobalt: pulled ${image}"
        exit 0
      fi
      echo "preflight/cobalt: pull failed (attempt $attempt/5), retrying in 30s" >&2
      ${pkgs.coreutils}/bin/sleep 30
    done
    echo "preflight/cobalt: could not pull ${image}; the container stays stopped" >&2
    exit 1
  '';
in {
  config = lib.mkIf config.my.features.cobalt {
    virtualisation.podman = {
      enable = true;
      dockerCompat = false;
      defaultNetwork.settings.dns_enabled = true;
    };

    virtualisation.oci-containers = {
      backend = "podman";
      containers.cobalt = {
        inherit image;
        ports = [ "127.0.0.1:9000:9000" ];
        environment = {
          API_URL = "http://localhost:9000";
        };
      };
    };

    systemd.services.preflight-cobalt-image = {
      description = "Preflight: pull the pinned Cobalt image (skip-if-present)";
      wantedBy = [ "multi-user.target" ];
      after = [ "network-online.target" ];
      wants = [ "network-online.target" ];
      path = [ pkgs.podman pkgs.coreutils ];
      serviceConfig = {
        Type = "oneshot";
        RemainAfterExit = true;
        ExecStart = "${pullImage}";
        TimeoutStartSec = "20min";
      };
    };

    # podman-<container> is the unit virtualisation.oci-containers generates
    # for the podman backend. Its own pull is still there as a fallback, but a
    # failure now retries instead of leaving the container dead for the boot.
    systemd.services."podman-cobalt" = {
      after = [ "network-online.target" "preflight-cobalt-image.service" ];
      wants = [ "network-online.target" "preflight-cobalt-image.service" ];
      serviceConfig = {
        Restart = "on-failure";
        RestartSec = "1min";
      };
    };
  };
}

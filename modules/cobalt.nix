# Cobalt media backend container (Podman backend).
{
  config,
  lib,
  ...
}: {
  config = lib.mkIf config.my.features.cobalt {
    virtualisation.podman = {
      enable = true;
      dockerCompat = false;
      defaultNetwork.settings.dns_enabled = true;
    };

    virtualisation.oci-containers = {
      backend = "podman";
      containers.cobalt = {
        image = "ghcr.io/imputnet/cobalt:latest";
        ports = [ "127.0.0.1:9000:9000" ];
        environment = {
          API_URL = "http://localhost:9000";
        };
      };
    };
  };
}

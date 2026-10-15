# Cloudflare WARP Zero Trust client daemon.
{
  config,
  lib,
  ...
}: {
  config = lib.mkIf config.my.features.cloudflareWarp {
    services.cloudflare-warp.enable = true;
  };
}

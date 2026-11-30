# freellmapi — one OpenAI-compatible endpoint over the free tiers of ~87 LLM
# providers (1,300+ free model endpoints), with smart routing, automatic
# failover, per-key quota tracking and AES-256-GCM encrypted provider keys.
#
# Runs the project's published multi-arch image (ghcr.io/tashfeenahmed/
# freellmapi) under podman, pinned to a release tag — the same shape as the
# 9Router gateway in modules/ai-router.nix, and for the same reason: a
# mutable `:latest` makes an unseen upstream change land on the next pull.
#
# Provider keys, the unified `freellmapi-…` bearer token, routing state and
# analytics all live in the `freellmapi-data` podman volume, encrypted at
# rest with ENCRYPTION_KEY from the root-only env file. The unit is skipped
# until that file exists, so a fresh host never boots the proxy with a
# missing (or auto-generated) key.
#
# Dashboard + OpenAI API: http://127.0.0.1:3001  (/v1 for OpenAI clients,
# /v1/messages for Anthropic clients, /v1beta for Gemini CLI, /mcp for MCP)
# Docs: docs/FREELLMAPI.md
{ config, lib, ... }:

let
  cfg = config.my.freellmapi;
  # The container always listens on its upstream default; only the published
  # host port is configurable, so the app's own defaults stay untouched.
  containerPort = 3001;
  hasConfig = cfg.declarativeConfig != null;
in
{
  options.my.freellmapi = {
    enable = lib.mkEnableOption "FreeLLMAPI: a loopback OpenAI-compatible gateway over the free tiers of ~87 LLM providers";

    image = lib.mkOption {
      type = lib.types.str;
      default = "ghcr.io/tashfeenahmed/freellmapi:v0.16.27";
      description = ''
        Pinned release image. Bump deliberately: the tag is the version of
        the router (routing logic, provider quirks, dashboard) that runs.
        `latest` is deliberately not the default.
      '';
    };

    port = lib.mkOption {
      type = lib.types.port;
      default = 3001;
      description = "Host port the dashboard and the API are published on.";
    };

    bindAddress = lib.mkOption {
      type = lib.types.str;
      default = "127.0.0.1";
      description = ''
        Host interface the port is published on. The gateway is single-user
        and guarded only by the unified API key, so the default is loopback.
        Set "0.0.0.0" (plus openFirewall) only on a trusted LAN.
      '';
    };

    environmentFile = lib.mkOption {
      type = lib.types.path;
      default = "/etc/secrets/freellmapi.env";
      description = ''
        Root-only KEY=value file with at least ENCRYPTION_KEY (64 hex chars,
        `openssl rand -hex 32`). Optional overrides: PROXY_URL, HOST,
        PROXY_RATE_LIMIT_RPM, RESPONSE_CACHE, FREELLMAPI_COMPRESSION, …
        (see the project's .env.example). Never commit this file.
      '';
    };

    declarativeConfig = lib.mkOption {
      type = lib.types.nullOr lib.types.path;
      default = null;
      example = "/etc/secrets/freellmapi.config.json";
      description = ''
        Optional JSON startup config (FREEAPI_CONFIG_PATH) applied
        idempotently on every boot: the first admin account, provider keys,
        custom OpenAI-compatible endpoints, models, fallback rows and the
        routing strategy. Mounted read-only; it contains plaintext secrets,
        so keep it root-only (0600). See docs/FREELLMAPI.md.
      '';
    };

    extraEnvironment = lib.mkOption {
      type = lib.types.attrsOf lib.types.str;
      default = { };
      description = "Additional container environment variables (override the defaults).";
    };

    openFirewall = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = "Open the published port in the firewall (only meaningful with a non-loopback bindAddress).";
    };
  };

  config = lib.mkIf cfg.enable {
    virtualisation.podman.enable = true;

    virtualisation.oci-containers = {
      backend = "podman";
      containers.freellmapi = {
        inherit (cfg) image;
        ports = [ "${cfg.bindAddress}:${toString cfg.port}:${toString containerPort}" ];
        # SQLite (keys, models, routing state, analytics) — survives
        # container recreation and image bumps.
        volumes = [ "freellmapi-data:/app/server/data" ]
          ++ lib.optional hasConfig "${toString cfg.declarativeConfig}:/app/freellmapi.config.json:ro";
        environment = {
          NODE_ENV = "production";
          PORT = toString containerPort;
          # The container's own network namespace: publish on all of its
          # interfaces and let the port mapping restrict the host side.
          HOST = "0.0.0.0";
        } // lib.optionalAttrs hasConfig {
          FREEAPI_CONFIG_PATH = "/app/freellmapi.config.json";
        } // cfg.extraEnvironment;
        environmentFiles = [ cfg.environmentFile ];
        # Pull only when the pinned tag is not in the local store.
        pull = "missing";
      };
    };

    networking.firewall.allowedTCPPorts = lib.mkIf cfg.openFirewall [ cfg.port ];

    # Clean skip (not a failed unit) until the encryption key and the
    # optional startup config exist: NODE_ENV=production refuses to start
    # without ENCRYPTION_KEY.
    systemd.services.podman-freellmapi = {
      unitConfig.ConditionPathExists =
        [ cfg.environmentFile ] ++ lib.optional hasConfig cfg.declarativeConfig;
    };
  };
}

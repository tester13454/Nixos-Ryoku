# ai-router — 9Router, the local multi-provider AI gateway.
#
# One OpenAI-compatible endpoint on loopback in front of three kinds of
# upstreams:
#   * subscription / CLI providers — Antigravity, Claude Code, Codex, GitHub
#     Copilot, Cursor, Gemini CLI (OAuth / device code; no API key)
#   * free tiers — Kiro, OpenCode Free, iFlow, Qwen, Vertex credits
#   * API-key providers — OpenRouter, OpenAI, Anthropic, Groq, NVIDIA NIM,
#     GLM, Kimi, MiniMax, DeepSeek, xAI, Mistral, and 20+ more
#
# OAuth sessions and provider keys live in 9Router's own SQLite database in
# the `9router-data` podman volume (state survives container recreation).
# The dashboard password is read from the root-only env file
# (secrets/9router.env.example); the unit is skipped until that file exists,
# so a fresh host never comes up with the default dashboard password.
#
# Dashboard + API: http://127.0.0.1:20128  (/v1 for OpenAI clients)
# Docs: docs/AI-ROUTER.md
{ config, lib, ... }:
{
  config = lib.mkIf config.my.features.aiRouter {
    virtualisation.podman.enable = true;

    virtualisation.oci-containers = {
      backend = "podman";
      containers.${"9router"} = {
        # Pinned, not :latest — a mutable tag makes the gateway
        # non-reproducible (an unseen upstream update changes behavior on
        # the next pull). Bump deliberately.
        image = "docker.io/decolua/9router:0.5.116";
        ports = [
          "127.0.0.1:20128:20128" # dashboard + /v1
          "127.0.0.1:1455:1455" # Codex OAuth callback (fixed port)
        ];
        # OAuth tokens, provider keys, usage and runtime config.
        volumes = [ "9router-data:/app/data" ];
        environment = {
          DATA_DIR = "/app/data";
          PORT = "20128";
          HOSTNAME = "0.0.0.0";
          NODE_ENV = "production";
        };
        environmentFiles = [
          "/etc/secrets/9router.env"
        ];
        extraOptions = [
          "--pull=missing"
        ];
      };
    };

    # Clean skip (not a failed unit) until the dashboard password exists.
    systemd.services.podman-9router = {
      unitConfig.ConditionPathExists = "/etc/secrets/9router.env";
    };
  };
}

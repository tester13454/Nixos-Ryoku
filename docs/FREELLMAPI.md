# FreeLLMAPI — free-tier LLM gateway

`my.features.freellmapi = true` runs [FreeLLMAPI](https://github.com/tashfeenahmed/freellmapi)
as a loopback podman container. It is one OpenAI-compatible endpoint in front
of the free tiers of ~87 providers (Groq, Cerebras, Google, OpenRouter,
Cloudflare, Cohere, NVIDIA, Mistral, HuggingFace, Z.ai, … plus any custom
OpenAI-compatible endpoint such as the local Ollama or llama.cpp):

- **Surfaces** — `/v1/chat/completions`, `/v1/responses` (Codex CLI),
  `/v1/completions`, `/v1/images|videos|audio/...`, `/v1/embeddings`,
  `/v1/models`; `/v1/messages` (Anthropic / Claude Code); `/v1beta` (Gemini
  CLI); `/mcp` (ChatGPT and other MCP clients).
- **Routing** — six strategies over live per-model speed / capability /
  reliability scores, automatic failover on 429/5xx with cooldowns and key
  rotation, per-key RPM/RPD/TPM/TPD tracking so requests stay under every
  provider cap.
- **Keys** — provider keys are AES-256-GCM encrypted in SQLite; clients only
  ever see the unified `freellmapi-…` bearer token.

The image is pinned to a release tag (not `:latest`), because the router's
behaviour — routing, provider quirks, catalog — is the version that runs.
The pinned tag is currently `v0.16.27`; upstream git releases run ahead of
the published GHCR tags, so bump `my.freellmapi.image` when a newer tag
appears (`curl -s https://ghcr.io/v2/tashfeenahmed/freellmapi/tags/list`
after `docker login ghcr.io`-style auth, or the project's Releases page).

## Enable it

```nix
# hosts/<name>.nix
my.features.freellmapi = true;
```

`NODE_ENV=production` refuses to boot without `ENCRYPTION_KEY`, so create the
root-only env file first:

```bash
sudo install -d -m 0750 /etc/secrets
printf 'ENCRYPTION_KEY=%s\n' "$(openssl rand -hex 32)" \
  | sudo tee /etc/secrets/freellmapi.env >/dev/null
sudo chmod 600 /etc/secrets/freellmapi.env

sudo nixos-rebuild switch --flake ~/nixos#nixos
```

The container unit is skipped — cleanly, not as a failed unit — until that
file exists. It also carries any other setting from the project's
`.env.example`: `PROXY_URL`, `PROXY_RATE_LIMIT_RPM`, `RESPONSE_CACHE`,
`FREELLMAPI_COMPRESSION`, `STREAM_KEEPALIVE_MS`, `PROVIDER_TIMEOUT_<PLATFORM>`,
`FREEAPI_DB_BACKUP_*`, …

Losing or changing `ENCRYPTION_KEY` makes every stored provider key fail to
decrypt at once. It is not a re-encryption: rotate with the project's
`rotate-encryption-key` script inside the container while the server is
stopped, then update the env file.

## First run

1. Open <http://127.0.0.1:3001> and create the dashboard account. The first
   account is created in the browser on the server machine; nothing is
   exposed on the LAN.
2. **Keys** → add the provider keys you have (Groq, Gemini, Cerebras,
   OpenRouter, …) and grab the unified key from the page header — it is the
   `freellmapi-…` token every client uses.
3. **Models** → pick a routing strategy and reorder the fallback chain; every
   model shows live reliability, speed and intelligence scores.

Check it without the UI:

```bash
curl -s http://127.0.0.1:3001/api/ping
curl -s http://127.0.0.1:3001/v1/models \
  -H "Authorization: Bearer $FREELLMAPI_KEY" | jq -r '.data[].id' | head
```

## Use it

Point any OpenAI-compatible client at:

```
base URL: http://127.0.0.1:3001/v1
API key:  the unified freellmapi-… key
model:    auto            # router picks; also auto:fast, auto:smart,
          auto:<profile>  # a named fallback-chain profile, or a model id
```

Every response carries `X-Routed-Via: <platform>/<model>`, so you can see
which provider actually served it. Claude Code and the other supported agents
configure themselves from the live catalog:

```bash
npx freellmapi setup-claude --url http://localhost:3001 --api-key "$FREELLMAPI_KEY"
```

## Declarative startup config

Provider keys and the admin account can be declared instead of clicked,
applied idempotently on every boot:

```nix
my.freellmapi.declarativeConfig = "/etc/secrets/freellmapi.config.json";
```

```json
{
  "admin": { "email": "ops@example.com", "password": "change-me-min-8-chars" },
  "keys": [
    { "platform": "groq", "key": "gsk_...", "label": "main" },
    { "platform": "google", "key": "AIza..." }
  ],
  "customProviders": [
    {
      "baseUrl": "http://host.containers.internal:11434/v1",
      "label": "Ollama",
      "models": [ { "model": "llama3.1:8b", "displayName": "Local Llama", "supportsTools": true } ]
    }
  ],
  "routing": { "strategy": "balanced" }
}
```

The file is mounted read-only at `/app/freellmapi.config.json` and contains
plaintext secrets — keep it root-only (`0600`). An `admin` entry only applies
while no account exists, and it closes the unauthenticated first-run setup
window entirely. `host.containers.internal` is the host as seen from inside
the container; `127.0.0.1` there is the container itself.

## LAN access

The gateway is single-user and guarded only by the unified key, so it is
published on loopback by default. For another device on a trusted LAN:

```nix
my.freellmapi.bindAddress = "0.0.0.0";
my.freellmapi.openFirewall = true;
```

## State and backups

Everything lives in the `freellmapi-data` podman volume, mounted at
`/app/server/data` (`freeapi.db`: keys, models, routing state, analytics):

```bash
podman volume inspect freellmapi-data
podman run --rm -v freellmapi-data:/data:ro alpine tar czf - /data > freellmapi-data.tgz
```

Treat the volume and `/etc/secrets/freellmapi.env` as secrets. The app can
also keep its own encrypted backup (`FREEAPI_DB_BACKUP_PATH` /
`FREEAPI_DB_BACKUP_URL` + `FREEAPI_DB_BACKUP_KEY`), restoring it automatically
when the database is missing at startup.

## Troubleshooting

```bash
systemctl status podman-freellmapi
journalctl -u podman-freellmapi -n 100 --no-pager
podman logs freellmapi
curl -i http://127.0.0.1:3001/api/ping
```

- **Unit skipped** — `/etc/secrets/freellmapi.env` (or the declarative config
  file) is missing.
- **Forgotten dashboard password** — there is no email delivery; the one-time
  reset code is printed in the unit's journal (15-minute validity).
- **Port already in use** — set `my.freellmapi.port`.
- **Providers unreachable from the container** — a proxy on the host's
  `127.0.0.1` is not reachable from inside; use `PROXY_URL` with the host
  address (`host.containers.internal`), and make the proxy listen beyond
  loopback.
- **Streams die during long reasoning** — set `STREAM_KEEPALIVE_MS=15000` in
  the env file.

## Terms of service

Free tiers exist for prototyping; each provider's terms still apply when the
traffic is proxied through this router, and the project is explicit that it is
for personal experimentation, not production. Keep the gateway loopback-only,
use it with accounts you own, and pin the image version.

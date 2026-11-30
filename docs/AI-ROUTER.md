# AI Router — 9Router

`my.features.aiRouter = true` runs [9Router](https://github.com/decolua/9router)
as a loopback podman container. It exposes one OpenAI-compatible endpoint that
fans out to three kinds of upstreams:

- **Subscription / CLI providers** (no API key): **Antigravity**, Claude Code,
  OpenAI Codex, GitHub Copilot, Cursor, Gemini CLI.
- **Free tiers**: Kiro, OpenCode Free, iFlow, Qwen, Vertex credits.
- **API-key providers**: OpenRouter, OpenAI, Anthropic, Groq, NVIDIA NIM,
  GLM, Kimi, MiniMax, DeepSeek, xAI, Mistral, and others.

It keeps OAuth sessions, provider keys and usage in its own SQLite database,
routes with a 3-tier fallback (subscription → cheap → free), and can compress
tool output before it reaches the model.

## Enable it

```nix
# hosts/<name>.nix
my.features.aiRouter = true;
```

Then create the dashboard password (root-only) and switch:

```bash
sudo install -d -m 0750 /etc/secrets
printf 'INITIAL_PASSWORD=%s\n' "$(openssl rand -base64 24)" \
  | sudo tee /etc/secrets/9router.env >/dev/null
sudo chmod 600 /etc/secrets/9router.env

sudo nixos-rebuild switch --flake ~/nixos#nixos
```

The container unit is skipped until `/etc/secrets/9router.env` exists, so a
fresh machine never exposes the default password.

## First run

1. Open <http://127.0.0.1:20128> and log in with `INITIAL_PASSWORD`.
2. **Providers → Antigravity → Connect**, sign in with the Google account that
   has Antigravity access, and grant permissions. The token refreshes itself.
3. Optional: connect Kiro (`kr/`), OpenCode Free (no auth), Gemini CLI, or add
   API keys under **Providers → API key**.
4. **Endpoint → API Keys** creates the key OpenAI clients use. Copy it.

Check the router without the UI:

```bash
curl -s http://127.0.0.1:20128/api/health
curl -s http://127.0.0.1:20128/v1/models \
  -H "Authorization: Bearer $NINE_ROUTER_KEY" | jq -r '.data[].id'
```

## Use it

Point any OpenAI-compatible client at:

```
base URL: http://127.0.0.1:20128/v1
API key:  the key from Endpoint → API Keys
model:    ag/gemini-3-pro-high        # Antigravity
          ag/claude-sonnet-4-5        # Antigravity
          ag/claude-opus-4-5-thinking # Antigravity
          kr/claude-sonnet-4.5        # Kiro
          gc/gemini-3-pro-preview     # Gemini CLI
          <provider-alias>/<model-id> # any connected provider
```

The opencode provider is wired automatically (see below), so there is nothing
to add by hand. The generated entry looks like this:

```json
{
  "provider": {
    "9router": {
      "npm": "@ai-sdk/openai-compatible",
      "name": "9Router",
      "options": {
        "baseURL": "http://127.0.0.1:20128/v1",
        "apiKey": "{file:/home/<user>/.config/9router/key}"
      },
      "models": {
        "ag/gemini-3.8-flash-low": { "name": "ag/gemini-3.8-flash-low", "tool_call": true }
      }
    }
  }
}
```

## Auto routing

9Router has **no global `auto` model**. Its auto-routing primitive is a
**combo** — a named fallback chain you create in the dashboard. Create one
called `auto` (Providers/Combos → New combo) with, for example:

1. `ag/gemini-3.8-flash-low` (Antigravity, fast)
2. `ag/claude-sonnet-5-5` (Antigravity, stronger)
3. `kr/claude-sonnet-4.5` (Kiro free)
4. `gc/gemini-3-pro-preview` (Gemini CLI free)

The combo appears in `/v1/models` as `auto`, and the next home-manager switch
(or a manual sync run) adds `9router/auto` to opencode. Until you create one,
pick a concrete model such as `9router/ag/gemini-3.8-flash-low`.

## OpenCode / T3

The provider is merged into `~/.config/opencode/opencode.jsonc` automatically
on every home-manager switch (see `scripts/opencode-9router-sync.py`). The
merge preserves your other providers and MCP servers, and refreshes the model
catalog from `/v1/models` when the router is up. The API key is read from
`~/.config/9router/key` (mode 600), never from the Nix store.

Verify:

```bash
opencode models | grep -c '^9router/'
```

## State and backups

Everything lives in the `9router-data` podman volume:

```bash
podman volume inspect 9router-data
podman run --rm -v 9router-data:/data:ro alpine tar czf - /data > 9router-data.tgz
```

The database contains OAuth refresh tokens and provider keys. Treat the volume
and `/etc/secrets/9router.env` as secrets.

## Troubleshooting

```bash
systemctl status podman-9router
journalctl -u podman-9router -n 50 --no-pager
podman logs 9router
curl -i http://127.0.0.1:20128/api/health
```

- **Unit skipped** — `/etc/secrets/9router.env` is missing.
- **Antigravity connect fails** — the Google OAuth callback must reach
  `127.0.0.1:20128`; keep the dashboard on the host, not a remote machine.
- **Model list empty** — no provider is connected yet, or the key is wrong.

## Terms of service

Subscription sessions (Antigravity, Claude Code, Codex, Copilot, Cursor) are
not licensed for proxy use. 9Router shows a warning before connecting them;
the account may be restricted or banned. Use a separate account, keep the
gateway loopback-only, and pin the image version.

#!/usr/bin/env python3
"""Merge the 9Router provider into opencode's user config.

Called from home-manager activation. Reads the live model catalog from the
router when it is reachable, keeps the last known list when it is not, and
never touches the user's other providers or MCP servers.
"""
import json
import os
import sys
import urllib.request

cfg_path, key_path, base = sys.argv[1], sys.argv[2], sys.argv[3].rstrip("/")

FALLBACK = [
    "ag/gemini-4-argon-high",
    "ag/gemini-4-argon-medium",
    "ag/gemini-4-argon-low",
    "ag/gemini-3.8-flash",
    "ag/claude-sonnet-5-5",
    "ag/claude-opus-5-5",
]

try:
    with open(key_path) as f:
        key = f.read().strip()
except OSError:
    key = ""

ids = []
try:
    req = urllib.request.Request(base + "/models", headers={"Authorization": "Bearer " + key})
    with urllib.request.urlopen(req, timeout=8) as r:
        data = json.load(r)
    ids = [m["id"] for m in data.get("data", []) if isinstance(m, dict) and m.get("id")]
except Exception as exc:
    print(f"9router: model fetch failed ({exc}); keeping the last known catalog")

try:
    with open(cfg_path) as f:
        cfg = json.load(f)
except FileNotFoundError:
    cfg = {}
except Exception as exc:
    print(f"9router: {cfg_path} is not valid JSON ({exc}); skipping")
    sys.exit(0)

providers = cfg.setdefault("provider", {})
existing = providers.get("9router", {})
models = {mid: {"name": mid, "tool_call": True} for mid in ids}
if not models:
    models = existing.get("models") or {mid: {"name": mid, "tool_call": True} for mid in FALLBACK}

providers["9router"] = {
    "name": "9Router",
    "npm": "@ai-sdk/openai-compatible",
    "options": {
        "baseURL": base,
        "apiKey": "{file:" + key_path + "}",
    },
    "models": models,
}

tmp = cfg_path + ".tmp"
with open(tmp, "w") as f:
    json.dump(cfg, f, indent=2)
    f.write("\n")
os.chmod(tmp, 0o600)
os.replace(tmp, cfg_path)
print(f"9router: {len(models)} models in {cfg_path}")
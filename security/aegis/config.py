from __future__ import annotations

import json
import os
from pathlib import Path
from typing import Any


class Config:
    def __init__(self, data: dict[str, Any]) -> None:
        self.data = data

    @classmethod
    def load(cls, path: Path) -> "Config":
        with path.open("r", encoding="utf-8") as handle:
            return cls(json.load(handle))

    def get(self, dotted: str, default: Any = None) -> Any:
        node: Any = self.data
        for part in dotted.split("."):
            if not isinstance(node, dict) or part not in node:
                return default
            node = node[part]
        return default if node is None else node

    def section(self, dotted: str) -> "Config":
        value = self.get(dotted, {})
        return Config(value if isinstance(value, dict) else {})

    def path(self, dotted: str, default: str | None = None) -> Path | None:
        value = self.get(dotted, default)
        return Path(os.path.expanduser(str(value))) if value else None


def write_template(path: Path, data: dict[str, Any]) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(data, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    os.chmod(path, 0o600)


DEFAULT_SENSOR_SOURCES: dict[str, Any] = {
    "journald": {"enabled": True, "since": "-2 min", "max_lines": 2000},
    "auditd": {"enabled": True, "path": "/var/log/audit/audit.log"},
    "tetragon": {"enabled": False, "path": "/var/log/aegis/tetragon.json"},
    "integrity": {"enabled": True, "interval": 300},
    "appaudit": {"enabled": True, "path": "/var/lib/aegis/app-audit.jsonl"},
    "postgres": {"enabled": False, "dsn": "dbname=platform user=aegis_reader host=/run/postgresql"},
}


def sensor_template() -> dict[str, Any]:
    return {
        "host": "",
        "state_dir": "/var/lib/aegis",
        "key_file": "/var/lib/aegis/sensor-ed25519.key",
        "salt_file": "/var/lib/aegis/redaction-salt",
        "batch": {"max_events": 500, "flush_seconds": 10},
        "heartbeat_seconds": 30,
        "watcher": {
            "url": "https://127.0.0.1:8099/ingest",
            "ca": "",
            "cert": "",
            "key": "",
            "timeout": 20,
            "relay": [],
        },
        "sources": DEFAULT_SENSOR_SOURCES,
    }


def watcher_template() -> dict[str, Any]:
    return {
        "watcher_id": "",
        "state_dir": "/var/lib/aegis-watcher",
        "key_file": "/var/lib/aegis-watcher/watcher-ed25519.key",
        "rules_dir": "/etc/aegis/rules",
        "checkpoint_seconds": 900,
        "silence_seconds": 120,
        "error_window_seconds": 3600,
        "hosts": [],
        "allowed_pubkeys": [],
        "bind": {
            "host": "127.0.0.1",
            "port": 8099,
            "tls": {"cert": "", "key": "", "ca": ""},
        },
        "relay": {
            "enabled": False,
            "node_id": "",
            "key_file": "/var/lib/aegis-watcher/relay-x25519.key",
            "routes": {},
            "max_hops": 8,
        },
        "alerts": {
            "dedup_seconds": 900,
            "matrix": {
                "enabled": False,
                "homeserver": "http://127.0.0.1:8008",
                "room_id": "",
                "access_token_file": "/etc/secrets/aegis/matrix-token",
            },
            "discord": {
                "enabled": False,
                "webhook_file": "/etc/secrets/aegis/discord-webhook",
            },
        },
        "containment": {
            "min_tier": "tier1_edge",
            "devices": {},
            "github": {
                "enabled": False,
                "token_file": "/etc/secrets/aegis/github-dispatch-token",
                "repository": "",
                "event_type": "aegis-contain",
            },
        },
    }


def relay_template() -> dict[str, Any]:
    return {
        "node_id": "",
        "key_file": "/var/lib/aegis-relay/relay-x25519.key",
        "max_hops": 8,
        "max_chunk_size": 32768,
        "max_record_size": 262144,
        "routes": {},
        "timeout": 20,
        "bind": {"host": "127.0.0.1", "port": 8788},
    }

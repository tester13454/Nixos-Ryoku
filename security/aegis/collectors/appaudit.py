from __future__ import annotations

import json
from pathlib import Path
from typing import Any

from ..config import Config
from ..events import make_event
from ..util import read_json, atomic_write
from .base import Collector, Tailer


class AppAuditCollector(Collector):
    name = "appaudit"

    def __init__(self, cfg: Config, state_dir: Path, salt: bytes | None) -> None:
        self.enabled = bool(cfg.get("enabled", True))
        path = Path(str(cfg.get("path", "/var/lib/aegis/app-audit.jsonl")))
        self.tailer = Tailer(path, state_dir / "app-audit-offset.json")
        self.salt = salt

    def poll(self) -> list[dict[str, Any]]:
        if not self.enabled:
            return []
        events: list[dict[str, Any]] = []
        for line in self.tailer.read_lines():
            try:
                record = json.loads(line)
            except ValueError:
                continue
            if not isinstance(record, dict):
                continue
            events.append(
                make_event(
                    str(record.get("kind", "app")),
                    str(record.get("source", "app")),
                    data=record.get("data") or {},
                    actor=record.get("actor") or {},
                    subject=record.get("subject") or {},
                    labels=record.get("labels") or {},
                    ts=record.get("ts"),
                    salt=self.salt,
                )
            )
        return events


class PostgresAuditCollector(Collector):
    name = "postgres"

    def __init__(self, cfg: Config, state_dir: Path, salt: bytes | None) -> None:
        self.enabled = bool(cfg.get("enabled", False))
        self.dsn = str(cfg.get("dsn", ""))
        self.limit = int(cfg.get("batch", 200))
        self.state_path = state_dir / "postgres-audit-cursor.json"
        self.salt = salt

    def _last_id(self) -> int:
        try:
            return int(read_json(self.state_path).get("id", 0))
        except (OSError, ValueError, AttributeError):
            return 0

    def _save_id(self, value: int) -> None:
        atomic_write(self.state_path, json.dumps({"id": value}).encode("utf-8"))

    def poll(self) -> list[dict[str, Any]]:
        if not self.enabled or not self.dsn:
            return []
        import subprocess

        last = self._last_id()
        sql = (
            "SELECT id, ts, actor_id, actor_role, action, target, outcome, "
            "coalesce(detail::text, '{}') FROM security_audit "
            f"WHERE id > {last} ORDER BY id LIMIT {self.limit}"
        )
        try:
            result = subprocess.run(
                ["psql", self.dsn, "-X", "-A", "-t", "-F", "\x1f", "-c", sql],
                capture_output=True,
                timeout=20,
                text=True,
            )
        except (OSError, subprocess.SubprocessError):
            return []
        if result.returncode != 0:
            return []
        events: list[dict[str, Any]] = []
        newest = last
        for line in result.stdout.splitlines():
            parts = line.split("\x1f")
            if len(parts) < 8:
                continue
            try:
                row_id = int(parts[0])
            except ValueError:
                continue
            newest = max(newest, row_id)
            try:
                detail = json.loads(parts[7])
            except ValueError:
                detail = {"raw": parts[7]}
            events.append(
                make_event(
                    "app",
                    "postgres",
                    data={
                        "action": parts[4],
                        "outcome": parts[6],
                        "detail": detail,
                        "audit_id": row_id,
                    },
                    actor={"user": parts[2], "role": parts[3]},
                    subject={"target": parts[5]},
                    ts=parts[1],
                    salt=self.salt,
                )
            )
        if newest != last:
            self._save_id(newest)
        return events

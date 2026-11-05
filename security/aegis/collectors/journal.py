from __future__ import annotations

import json
import re
import subprocess
from pathlib import Path
from typing import Any

from ..config import Config
from ..events import get_path, make_event
from ..util import atomic_write, read_json
from .base import Collector

AUTH_PATTERNS = re.compile(
    r"(?i)(failed password|invalid user|authentication failure|accepted publickey|"
    r"accepted password|session opened|session closed|sudo:|su: |new session|"
    r"useradd|usermod|groupadd|passwd changed|pam_unix)"
)
SERVICE_PATTERNS = re.compile(
    r"(?i)(starting|started|stopping|stopped|failed|scheduled restart|"
    r"unit entered failed state|watchdog|core-dump)"
)
ADMIN_PATTERNS = re.compile(
    r"(?i)(kill-switch|switch|suspend|unsuspend|ban|unban|role|promote|demote|"
    r"quarantine|appeal|export|consent|byok|strike|wave|review|admin|"
    r"login|register|logout|password|email|impersonat)"
)

INTERESTING_UNITS = {
    "platform.service",
    "platform-memory-worker.service",
    "postgresql.service",
    "sshd.service",
    "systemd-logind.service",
    "auditd.service",
    "tailscaled.service",
    "aegis-sensor.service",
    "aegis-watcher.service",
    "nix-daemon.service",
    "podman.service",
}


class JournalCollector(Collector):
    name = "journald"

    def __init__(self, cfg: Config, state_dir: Path, salt: bytes | None) -> None:
        self.enabled = bool(cfg.get("enabled", True))
        self.since = str(cfg.get("since", "-2 min"))
        self.max_lines = int(cfg.get("max_lines", 2000))
        self.units = set(cfg.get("units", []) or []) | INTERESTING_UNITS
        self.state_path = state_dir / "journald-cursor.json"
        self.salt = salt

    def _cursor(self) -> str:
        try:
            return str(read_json(self.state_path).get("cursor", ""))
        except (OSError, ValueError, AttributeError):
            return ""

    def _save_cursor(self, cursor: str) -> None:
        atomic_write(self.state_path, json.dumps({"cursor": cursor}).encode("utf-8"))

    def _command(self) -> list[str]:
        command = ["journalctl", "--no-pager", "-o", "json", "-n", str(self.max_lines)]
        cursor = self._cursor()
        if cursor:
            command.append(f"--after-cursor={cursor}")
        else:
            command.extend(["--since", self.since])
        return command

    def poll(self) -> list[dict[str, Any]]:
        if not self.enabled:
            return []
        try:
            result = subprocess.run(
                self._command(), capture_output=True, timeout=20, text=True
            )
        except (OSError, subprocess.SubprocessError):
            return []
        if result.returncode != 0:
            return []
        events: list[dict[str, Any]] = []
        cursor = ""
        for line in result.stdout.splitlines():
            if not line.strip():
                continue
            try:
                entry = json.loads(line)
            except ValueError:
                continue
            cursor = entry.get("__CURSOR", cursor) or cursor
            event = self._entry(entry)
            if event is not None:
                events.append(event)
        if cursor:
            self._save_cursor(cursor)
        return events

    def _entry(self, entry: dict[str, Any]) -> dict[str, Any] | None:
        unit = str(entry.get("_SYSTEMD_UNIT", "") or entry.get("SYSLOG_IDENTIFIER", ""))
        ident = str(entry.get("SYSLOG_IDENTIFIER", ""))
        message = str(entry.get("MESSAGE", ""))
        priority = int(entry.get("PRIORITY", 6) or 6)
        timestamp = entry.get("__REALTIME_TIMESTAMP")
        ts = None
        if isinstance(timestamp, str) and timestamp.isdigit():
            from datetime import datetime, timezone

            ts = datetime.fromtimestamp(
                int(timestamp) / 1_000_000, tz=timezone.utc
            ).isoformat(timespec="milliseconds").replace("+00:00", "Z")
        base = {
            "unit": unit,
            "ident": ident,
            "priority": priority,
            "pid": entry.get("_PID"),
            "uid": entry.get("_UID"),
            "comm": entry.get("_COMM"),
        }
        if unit == "platform.service":
            return self._platform(entry, message, base, ts)
        if unit in self.units or ident in self.units:
            if AUTH_PATTERNS.search(message) or SERVICE_PATTERNS.search(message):
                kind = "auth" if AUTH_PATTERNS.search(message) else "service"
                return make_event(
                    kind,
                    "journald",
                    data={**base, "message": message},
                    ts=ts,
                    salt=self.salt,
                )
            if priority <= 3:
                return make_event(
                    "service",
                    "journald",
                    data={**base, "message": message, "priority": priority},
                    ts=ts,
                    salt=self.salt,
                )
        return None

    def _platform(
        self,
        entry: dict[str, Any],
        message: str,
        base: dict[str, Any],
        ts: str | None,
    ) -> dict[str, Any] | None:
        if not message.startswith("{"):
            if ADMIN_PATTERNS.search(message):
                return make_event(
                    "app",
                    "journald",
                    data={**base, "message": message},
                    ts=ts,
                    salt=self.salt,
                )
            return None
        try:
            record = json.loads(message)
        except ValueError:
            return None
        if not isinstance(record, dict):
            return None
        msg = str(record.get("msg", ""))
        if not msg:
            return None
        if not ADMIN_PATTERNS.search(msg) and not AUTH_PATTERNS.search(msg):
            return None
        fields = {
            key: value
            for key, value in record.items()
            if key
            not in {
                "time",
                "level",
                "msg",
                "source",
                "content",
                "prompt",
                "completion",
            }
        }
        actor: dict[str, Any] = {}
        for key in ("user", "user_id", "email", "actor", "operator", "reviewer"):
            value = fields.get(key)
            if value not in (None, ""):
                actor[key] = value
        subject: dict[str, Any] = {}
        for key in ("target", "target_user", "account", "appeal", "case", "wave"):
            value = fields.get(key)
            if value not in (None, ""):
                subject[key] = value
        return make_event(
            "app",
            "journald",
            data={
                **base,
                "action": msg,
                "level": record.get("level"),
                "fields": fields,
                "remote": fields.get("remote") or fields.get("ip"),
            },
            actor=actor,
            subject=subject,
            ts=ts,
            salt=self.salt,
        )

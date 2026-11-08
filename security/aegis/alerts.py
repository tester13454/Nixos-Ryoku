from __future__ import annotations

import json
import time
import urllib.parse
import urllib.request
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

from .config import Config
from .risk import Assessment
from .store import Store
from .util import atomic_append, now_iso

DEDUP_WINDOW_SECONDS = 900


@dataclass
class Alert:
    host: str
    severity: str
    title: str
    body: str
    rule: str
    entity: str
    detail: dict[str, Any] = field(default_factory=dict)

    @property
    def dedup_key(self) -> str:
        return f"{self.host}|{self.rule}|{self.entity}"

    @property
    def text(self) -> str:
        return f"[{self.severity.upper()}] {self.title}\n{self.body}"


def assessment_alert(assessment: Assessment) -> Alert:
    severity = "critical" if assessment.critical else (
        "high" if assessment.risk >= 75 else "medium" if assessment.risk >= 40 else "low"
    )
    body_lines = [f"risk={assessment.risk} tier={assessment.tier}"]
    body_lines.extend(f"- {reason}" for reason in assessment.reasons[:10])
    return Alert(
        host=assessment.host,
        severity=severity,
        title=f"Aegis {assessment.tier or 'signal'} on {assessment.host}",
        body="\n".join(body_lines),
        rule=assessment.signals[0].name if assessment.signals else "unknown",
        entity=f"host:{assessment.host}",
        detail={"risk": assessment.risk, "tier": assessment.tier},
    )


def secret_value(cfg: Config, key: str) -> str:
    value = cfg.get(key)
    if value:
        return str(value)
    path = cfg.path(f"{key}_file")
    if path and path.exists():
        try:
            return path.read_text(encoding="utf-8").strip()
        except OSError:
            return ""
    return ""


class MatrixNotifier:
    def __init__(self, cfg: Config) -> None:
        self.enabled = bool(cfg.get("enabled", False))
        self.homeserver = str(cfg.get("homeserver", "")).rstrip("/")
        self.room_id = str(cfg.get("room_id", ""))
        self.token = secret_value(cfg, "access_token")
        self.timeout = float(cfg.get("timeout", 15))

    def send(self, alert: Alert) -> bool:
        if not (self.enabled and self.homeserver and self.room_id and self.token):
            return False
        txn = f"aegis{int(time.time() * 1000)}"
        url = (
            f"{self.homeserver}/_matrix/client/v3/rooms/"
            f"{urllib.parse.quote(self.room_id)}/send/m.room.message/{txn}"
            f"?access_token={urllib.parse.quote(self.token)}"
        )
        payload = json.dumps({"msgtype": "m.text", "body": alert.text}).encode()
        request = urllib.request.Request(
            url, data=payload, method="PUT", headers={"Content-Type": "application/json"}
        )
        try:
            with urllib.request.urlopen(request, timeout=self.timeout) as response:
                response.read()
            return 200 <= response.status < 300
        except Exception:
            return False


class DiscordNotifier:
    def __init__(self, cfg: Config) -> None:
        self.enabled = bool(cfg.get("enabled", False))
        self.webhook = secret_value(cfg, "webhook")
        self.timeout = float(cfg.get("timeout", 15))

    def send(self, alert: Alert) -> bool:
        if not (self.enabled and self.webhook):
            return False
        payload = json.dumps({"content": alert.text[:1900]}).encode()
        request = urllib.request.Request(
            self.webhook, data=payload, method="POST",
            headers={"Content-Type": "application/json"},
        )
        try:
            with urllib.request.urlopen(request, timeout=self.timeout) as response:
                response.read()
            return 200 <= response.status < 300
        except Exception:
            return False


class Alerter:
    def __init__(self, cfg: Config, store: Store, log_path: Path | None = None) -> None:
        self.store = store
        self.matrix = MatrixNotifier(cfg.section("matrix"))
        self.discord = DiscordNotifier(cfg.section("discord"))
        self.log_path = log_path
        self.dedup_window = float(cfg.get("dedup_seconds", DEDUP_WINDOW_SECONDS))
        self._last_sent: dict[str, float] = {}

    def emit(self, alert: Alert) -> bool:
        from datetime import datetime, timedelta, timezone

        window_start = (
            datetime.now(timezone.utc) - timedelta(seconds=self.dedup_window)
        ).isoformat()
        if self.store.alert_seen(alert.dedup_key, window_start):
            return False
        self.store.append_alert(
            alert.host,
            alert.severity,
            alert.rule,
            alert.entity,
            alert.title,
            alert.detail,
            alert.dedup_key,
        )
        if self.log_path:
            atomic_append(
                self.log_path,
                json.dumps(
                    {
                        "ts": now_iso(),
                        "severity": alert.severity,
                        "host": alert.host,
                        "rule": alert.rule,
                        "entity": alert.entity,
                        "title": alert.title,
                        "body": alert.body,
                    },
                    sort_keys=True,
                ).encode()
                + b"\n",
            )
        delivered = self.matrix.send(alert)
        delivered = self.discord.send(alert) or delivered
        return delivered

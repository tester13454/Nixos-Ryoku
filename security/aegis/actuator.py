from __future__ import annotations

import json
import urllib.request
from dataclasses import dataclass, field
from typing import Any

from .config import Config
from .risk import Assessment, TIER_1, TIER_2
from .store import Store
from .util import now_iso


@dataclass
class ContainmentRequest:
    tier: str
    host: str
    device_id: str
    risk: int
    reasons: list[str] = field(default_factory=list)
    requested_at: str = field(default_factory=now_iso)

    def as_payload(self) -> dict[str, Any]:
        return {
            "tier": self.tier,
            "host": self.host,
            "device_id": self.device_id,
            "risk": self.risk,
            "reasons": self.reasons[:32],
            "requested_at": self.requested_at,
        }


class GithubDispatch:
    def __init__(self, cfg: Config) -> None:
        from .alerts import secret_value

        self.enabled = bool(cfg.get("enabled", False))
        self.token = secret_value(cfg, "token")
        self.repository = str(cfg.get("repository", ""))
        self.event_type = str(cfg.get("event_type", "aegis-contain"))
        self.timeout = float(cfg.get("timeout", 15))

    def send(self, request: ContainmentRequest) -> bool:
        if not (self.enabled and self.token and self.repository):
            return False
        url = f"https://api.github.com/repos/{self.repository}/dispatches"
        body = json.dumps(
            {"event_type": self.event_type, "client_payload": request.as_payload()}
        ).encode()
        headers = {
            "Authorization": f"Bearer {self.token}",
            "Accept": "application/vnd.github+json",
            "Content-Type": "application/json",
            "X-GitHub-Api-Version": "2022-11-28",
        }
        http = urllib.request.Request(url, data=body, method="POST", headers=headers)
        try:
            with urllib.request.urlopen(http, timeout=self.timeout) as response:
                response.read()
            return 200 <= response.status < 300
        except Exception:
            return False


class ContainmentRequester:
    def __init__(self, cfg: Config, store: Store) -> None:
        self.store = store
        self.github = GithubDispatch(cfg.section("github"))
        self.device_ids: dict[str, str] = {
            str(k): str(v) for k, v in (cfg.get("devices") or {}).items()
        }
        self.min_tier = str(cfg.get("min_tier", TIER_1))
        self.log_path = cfg.path("log")

    def _tier_allowed(self, tier: str) -> bool:
        if tier == TIER_2:
            return True
        if self.min_tier == TIER_2:
            return tier == TIER_2
        return tier in (TIER_1, TIER_2)

    def request(self, assessment: Assessment) -> ContainmentRequest | None:
        if assessment.tier == "none" or not self._tier_allowed(assessment.tier):
            return None
        device_id = self.device_ids.get(assessment.host, "")
        request = ContainmentRequest(
            tier=assessment.tier,
            host=assessment.host,
            device_id=device_id,
            risk=assessment.risk,
            reasons=assessment.reasons,
        )
        self.store.append_verdict(
            assessment.host, assessment.tier, assessment.risk, assessment.reasons
        )
        self.github.send(request)
        return request

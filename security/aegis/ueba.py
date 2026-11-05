from __future__ import annotations

import math
from dataclasses import dataclass, field
from typing import Any

from .anomaly import DecayingCounter, Reservoir


@dataclass
class EntityProfile:
    first_seen: float
    last_seen: float
    observations: int = 0
    sources: DecayingCounter = field(default_factory=lambda: DecayingCounter(604800.0))
    hours: dict[int, int] = field(default_factory=dict)
    actions: DecayingCounter = field(default_factory=lambda: DecayingCounter(604800.0))
    volumes: Reservoir = field(default_factory=lambda: Reservoir(400))
    privileged: int = 0


@dataclass
class UebaFinding:
    name: str
    score: float
    entity: str
    detail: dict[str, Any] = field(default_factory=dict)


PRIVILEGED_ACTIONS = {
    "role_change",
    "grant",
    "revoke",
    "ban_user",
    "unban_user",
    "ban_ip",
    "unban_ip",
    "delete_user",
    "impersonate",
    "reset_password",
    "api_key_create",
    "api_key_revoke",
    "feature_toggle",
    "quarantine",
    "release_hold",
    "export_data",
}

DORMANT_SECONDS = 30 * 86400.0


class UebaEngine:
    def __init__(self) -> None:
        self.profiles: dict[str, EntityProfile] = {}

    @staticmethod
    def _entity(event: dict[str, Any]) -> str | None:
        actor = event.get("actor") or {}
        for key in ("user", "email", "user_id"):
            value = actor.get(key)
            if value not in (None, "", "-"):
                return f"{key}:{value}"
        return None

    @staticmethod
    def _hour(event: dict[str, Any]) -> int | None:
        ts = str(event.get("ts", ""))
        if len(ts) >= 13 and ts[10] in ("T", " "):
            try:
                return int(ts[11:13])
            except ValueError:
                return None
        return None

    def observe(self, event: dict[str, Any], now: float) -> list[UebaFinding]:
        entity = self._entity(event)
        if entity is None:
            return []
        profile = self.profiles.get(entity)
        if profile is None:
            profile = EntityProfile(first_seen=now, last_seen=now)
            self.profiles[entity] = profile
            self._update(profile, event, now)
            return []
        findings = self._score(profile, event, now)
        self._update(profile, event, now)
        return findings

    def _score(
        self, profile: EntityProfile, event: dict[str, Any], now: float
    ) -> list[UebaFinding]:
        entity = self._entity(event) or "?"
        data = event.get("data") or {}
        actor = event.get("actor") or {}
        findings: list[UebaFinding] = []

        source = actor.get("ip") or data.get("source_ip") or actor.get("remote")
        if source:
            key = str(source)
            if profile.sources.count(key, now) < 0.5 and profile.observations > 20:
                findings.append(
                    UebaFinding(
                        "new_source",
                        0.7,
                        entity,
                        {"source": key, "known_sources": len(profile.sources)},
                    )
                )

        hour = self._hour(event)
        if hour is not None and profile.observations > 50:
            if hour not in profile.hours:
                findings.append(
                    UebaFinding("novel_hour", 0.4, entity, {"hour": hour})
                )

        action = str(data.get("action") or "")
        if action in PRIVILEGED_ACTIONS:
            profile.privileged += 1
            action_count = profile.actions.count(f"priv:{action}", now)
            if action_count < 0.5 and profile.observations > 40:
                findings.append(
                    UebaFinding(
                        "new_privileged_action",
                        0.75,
                        entity,
                        {"action": action},
                    )
                )
            if now - profile.first_seen < 3600:
                findings.append(
                    UebaFinding(
                        "privileged_fresh_account",
                        0.85,
                        entity,
                        {"action": action, "account_age_s": int(now - profile.first_seen)},
                    )
                )

        volume = data.get("volume") or data.get("count")
        try:
            volume_value = float(volume) if volume is not None else None
        except (TypeError, ValueError):
            volume_value = None
        if volume_value is not None:
            score = profile.volumes.score(volume_value)
            if score is not None and score >= 0.6:
                findings.append(
                    UebaFinding("volume_outlier", score, entity, {"volume": volume_value})
                )

        if now - profile.last_seen >= DORMANT_SECONDS and profile.observations > 10:
            findings.append(
                UebaFinding(
                    "dormant_reactivation",
                    0.6,
                    entity,
                    {"dormant_days": int((now - profile.last_seen) / 86400)},
                )
            )

        if actor.get("impossible_travel") or data.get("impossible_travel"):
            findings.append(UebaFinding("impossible_travel", 0.9, entity, {}))

        return findings

    def _update(self, profile: EntityProfile, event: dict[str, Any], now: float) -> None:
        profile.last_seen = now
        profile.observations += 1
        data = event.get("data") or {}
        actor = event.get("actor") or {}
        source = actor.get("ip") or data.get("source_ip") or actor.get("remote")
        if source:
            profile.sources.observe(str(source), now)
        hour = self._hour(event)
        if hour is not None:
            profile.hours[hour] = profile.hours.get(hour, 0) + 1
        action = str(data.get("action") or "")
        if action:
            profile.actions.observe(action, now)
        volume = data.get("volume") or data.get("count")
        try:
            if volume is not None:
                profile.volumes.add(float(volume))
        except (TypeError, ValueError):
            pass

    def export_state(self) -> dict[str, Any]:
        return {
            entity: {
                "first_seen": profile.first_seen,
                "last_seen": profile.last_seen,
                "observations": profile.observations,
                "sources": profile.sources.export(),
                "hours": profile.hours,
                "actions": profile.actions.export(),
                "volumes": list(profile.volumes._items),
                "privileged": profile.privileged,
            }
            for entity, profile in self.profiles.items()
        }

    def import_state(self, data: dict[str, Any], now: float) -> None:
        self.profiles = {}
        for entity, raw in data.items():
            profile = EntityProfile(first_seen=now, last_seen=now)
            profile.observations = int(raw.get("observations", 0))
            profile.sources.import_state(raw.get("sources") or {}, now)
            profile.hours = {int(k): int(v) for k, v in (raw.get("hours") or {}).items()}
            profile.actions.import_state(raw.get("actions") or {}, now)
            for value in raw.get("volumes") or []:
                profile.volumes.add(float(value))
            profile.privileged = int(raw.get("privileged", 0))
            self.profiles[entity] = profile

    def prune(self, now: float, max_entities: int = 20000) -> None:
        if len(self.profiles) <= max_entities:
            return
        ordered = sorted(self.profiles.items(), key=lambda kv: kv[1].last_seen)
        for entity, _ in ordered[: len(self.profiles) - max_entities]:
            self.profiles.pop(entity, None)

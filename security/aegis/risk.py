from __future__ import annotations

import math
from dataclasses import dataclass, field
from typing import Any

from .anomaly import Anomaly
from .rules import Rule
from .ueba import UebaFinding

SEVERITY_WEIGHT = {"low": 10, "medium": 30, "high": 60, "critical": 90}

TIER_NONE = "none"
TIER_1 = "tier1_edge"
TIER_2 = "tier2_node"

RISK_TIER1 = 40
RISK_TIER2 = 75


@dataclass
class Signal:
    source: str
    name: str
    weight: int
    severity: str
    entity: str
    detail: dict[str, Any] = field(default_factory=dict)


@dataclass
class Assessment:
    host: str
    risk: int
    tier: str
    reasons: list[str]
    signals: list[Signal]
    critical: bool = False

    @property
    def should_contain_edge(self) -> bool:
        return self.tier in (TIER_1, TIER_2)

    @property
    def should_expire_node(self) -> bool:
        return self.tier == TIER_2


def saturate(weights: list[float]) -> float:
    complement = 1.0
    for weight in weights:
        complement *= 1.0 - min(1.0, max(0.0, weight / 100.0))
    return 100.0 * (1.0 - complement)


class RiskEngine:
    def __init__(self, half_life: float = 1800.0) -> None:
        self.half_life = half_life
        self._state: dict[str, tuple[float, float]] = {}

    def _decayed(self, host: str, now: float) -> float:
        value = self._state.get(host)
        if value is None:
            return 0.0
        risk, updated = value
        factor = 0.5 ** (max(0.0, now - updated) / self.half_life)
        return risk * factor

    def score(
        self,
        host: str,
        now: float,
        rule_hits: list[tuple[Rule, str]],
        anomalies: list[Anomaly],
        ueba: list[UebaFinding],
        labels: dict[str, Any] | None = None,
    ) -> Assessment:
        signals: list[Signal] = []
        weights: list[float] = []

        for rule, entity in rule_hits:
            weight = rule.weight or SEVERITY_WEIGHT.get(rule.severity, 20)
            signals.append(
                Signal("rule", rule.id, weight, rule.severity, entity, {})
            )
            weights.append(weight)

        for anomaly in anomalies:
            weight = 20 + 60 * anomaly.score
            signals.append(
                Signal(
                    "anomaly",
                    anomaly.name,
                    int(weight),
                    "medium" if anomaly.score < 0.75 else "high",
                    f"host:{host}",
                    anomaly.detail,
                )
            )
            weights.append(weight)

        for finding in ueba:
            weight = 20 + 70 * finding.score
            signals.append(
                Signal(
                    "ueba",
                    finding.name,
                    int(weight),
                    "high" if finding.score >= 0.7 else "medium",
                    finding.entity,
                    finding.detail,
                )
            )
            weights.append(weight)

        labels = labels or {}
        if labels.get("honeytoken"):
            signals.append(
                Signal("honeytoken", "honeytoken_triggered", 100, "critical", f"host:{host}", {})
            )
            weights.append(100)

        immediate = saturate(weights)
        prior = self._decayed(host, now)
        risk = max(prior, immediate)
        risk = min(100.0, risk + prior * 0.15)
        self._state[host] = (risk, now)

        critical = any(
            signal.severity == "critical" or signal.source == "honeytoken"
            for signal in signals
        )
        tier = TIER_NONE
        if critical or risk >= RISK_TIER2:
            tier = TIER_2
        elif risk >= RISK_TIER1:
            tier = TIER_1

        reasons = [
            f"{signal.source}:{signal.name}({signal.weight})" for signal in signals[:12]
        ]
        return Assessment(
            host=host,
            risk=int(round(risk)),
            tier=tier,
            reasons=reasons,
            signals=signals,
            critical=critical,
        )

    def register_silence(self, host: str, now: float, weight: int = 70) -> Assessment:
        prior = self._decayed(host, now)
        risk = min(100.0, max(prior, weight))
        self._state[host] = (risk, now)
        tier = TIER_NONE
        if risk >= RISK_TIER2:
            tier = TIER_2
        elif risk >= RISK_TIER1:
            tier = TIER_1
        return Assessment(
            host=host,
            risk=int(risk),
            tier=tier,
            reasons=["silence:sensor_stopped"],
            signals=[Signal("silence", "sensor_stopped", weight, "high", f"host:{host}", {})],
            critical=False,
        )

from __future__ import annotations

import math
import random
from collections import defaultdict
from dataclasses import dataclass, field
from typing import Any


class DecayingCounter:
    def __init__(self, half_life: float = 86400.0) -> None:
        self.half_life = half_life
        self._data: dict[str, tuple[float, float]] = {}

    def _factor(self, dt: float) -> float:
        if dt <= 0:
            return 1.0
        return 0.5 ** (dt / self.half_life)

    def count(self, key: str, now: float) -> float:
        value = self._data.get(key)
        if value is None:
            return 0.0
        count, updated = value
        return count * self._factor(now - updated)

    def last_seen(self, key: str) -> float | None:
        value = self._data.get(key)
        return value[1] if value else None

    def observe(self, key: str, now: float, amount: float = 1.0) -> float:
        count, updated = self._data.get(key, (0.0, now))
        new = count * self._factor(now - updated) + amount
        self._data[key] = (new, now)
        return new

    def __len__(self) -> int:
        return len(self._data)

    def export(self) -> dict[str, list[float]]:
        return {key: [count, updated] for key, (count, updated) in self._data.items()}

    def import_state(self, data: dict[str, Any], now: float) -> None:
        self._data = {}
        for key, value in data.items():
            count = float(value[0])
            if count > 0:
                self._data[key] = (count, now)


class Markov:
    def __init__(self, half_life: float = 86400.0) -> None:
        self.half_life = half_life
        self.counts: dict[str, DecayingCounter] = defaultdict(
            lambda: DecayingCounter(half_life)
        )
        self.totals = DecayingCounter(half_life)

    def probability(self, context: str, symbol: str, now: float) -> float:
        total = self.totals.count(context, now)
        if total <= 0:
            return 0.0
        return self.counts[context].count(symbol, now) / total

    def observe(self, context: str, symbol: str, now: float) -> None:
        self.counts[context].observe(symbol, now)
        self.totals.observe(context, now)

    def export(self) -> dict[str, Any]:
        return {
            "counts": {ctx: counter.export() for ctx, counter in self.counts.items()},
            "totals": self.totals.export(),
        }

    def import_state(self, data: dict[str, Any], now: float) -> None:
        self.counts = defaultdict(lambda: DecayingCounter(self.half_life))
        self.totals = DecayingCounter(self.half_life)
        for ctx, counter in (data.get("counts") or {}).items():
            self.counts[ctx].import_state(counter, now)
        self.totals.import_state(data.get("totals") or {}, now)


@dataclass
class Reservoir:
    capacity: int = 500
    _items: list[float] = field(default_factory=list)
    _seen: int = 0

    def add(self, value: float) -> None:
        self._seen += 1
        if len(self._items) < self.capacity:
            self._items.append(value)
            return
        index = random.randint(0, self._seen - 1)
        if index < self.capacity:
            self._items[index] = value

    def __len__(self) -> int:
        return len(self._items)

    def median_mad(self) -> tuple[float, float] | None:
        if len(self._items) < 20:
            return None
        values = sorted(self._items)
        n = len(values)
        median = values[n // 2] if n % 2 else (values[n // 2 - 1] + values[n // 2]) / 2
        deviations = sorted(abs(v - median) for v in values)
        mad = deviations[n // 2] if n % 2 else (deviations[n // 2 - 1] + deviations[n // 2]) / 2
        return median, mad

    def score(self, value: float) -> float | None:
        stats = self.median_mad()
        if stats is None:
            return None
        median, mad = stats
        scale = mad if mad > 1e-9 else (abs(median) * 0.05 + 1e-9)
        z = abs(value - median) / (1.4826 * scale)
        return min(1.0, z / 8.0)


@dataclass
class Anomaly:
    name: str
    score: float
    detail: dict[str, Any] = field(default_factory=dict)


def shannon_entropy(text: str) -> float:
    if not text:
        return 0.0
    counts: dict[str, int] = {}
    for char in text:
        counts[char] = counts.get(char, 0) + 1
    total = len(text)
    entropy = 0.0
    for count in counts.values():
        p = count / total
        entropy -= p * math.log2(p)
    return entropy


class AnomalyEngine:
    def __init__(self, half_life: float = 86400.0) -> None:
        self.edges = DecayingCounter(half_life)
        self.destinations = DecayingCounter(half_life)
        self.actions = DecayingCounter(half_life)
        self.subjects = DecayingCounter(half_life)
        self.sequence = Markov(half_life)
        self.argv_len = Reservoir()
        self.arg_entropy = Reservoir()
        self.last_kind: dict[str, str] = {}

    def observe(self, event: dict[str, Any], now: float) -> list[Anomaly]:
        host = str(event.get("host", "?"))
        kind = str(event.get("kind", ""))
        data = event.get("data") or {}
        actor = event.get("actor") or {}
        found: list[Anomaly] = []

        previous = self.last_kind.get(host)
        if previous is not None:
            probability = self.sequence.probability(host, kind, now)
            if probability > 0:
                bits = -math.log2(probability)
                score = min(1.0, bits / 8.0)
                if score >= 0.5:
                    found.append(
                        Anomaly(
                            "sequence",
                            score,
                            {"from": previous, "to": kind, "bits": round(bits, 2)},
                        )
                    )
        self.sequence.observe(host, kind, now)
        self.last_kind[host] = kind

        if kind == "process_exec":
            parent = str(data.get("parent_binary", "?"))
            binary = str(data.get("binary", "?"))
            edge = f"{host}|{parent}>{binary}"
            count = self.edges.count(edge, now)
            if count < 0.5:
                found.append(
                    Anomaly(
                        "rare_exec",
                        1.0,
                        {"parent": parent, "binary": binary, "seen": round(count, 2)},
                    )
                )
            self.edges.observe(edge, now)
            argv = data.get("argv") or []
            if isinstance(argv, list) and argv:
                joined = " ".join(str(a) for a in argv)
                self.argv_len.add(float(len(joined)))
                score = self.argv_len.score(float(len(joined)))
                if score is not None and score >= 0.6:
                    found.append(
                        Anomaly("argv_length", score, {"length": len(joined)})
                    )
                entropy = shannon_entropy(joined)
                self.arg_entropy.add(entropy)
                score = self.arg_entropy.score(entropy)
                if score is not None and score >= 0.6:
                    found.append(
                        Anomaly(
                            "argv_entropy",
                            score,
                            {"entropy": round(entropy, 2)},
                        )
                    )
        elif kind == "net_connect":
            dest = f"{data.get('daddr', '?')}:{data.get('dport', '?')}"
            count = self.destinations.count(dest, now)
            if count < 0.5:
                found.append(
                    Anomaly("new_destination", 0.9, {"destination": dest})
                )
            self.destinations.observe(dest, now)
        elif kind in ("app", "auth", "account", "config", "syscall"):
            action = str(data.get("action") or data.get("syscall") or kind)
            key = f"{host}|{kind}:{action}"
            count = self.actions.count(key, now)
            if count < 0.5:
                found.append(
                    Anomaly("new_action", 0.55, {"action": action, "kind": kind})
                )
            self.actions.observe(key, now)
            user = str(actor.get("user") or actor.get("email") or "")
            if user:
                subject_key = f"{host}|{user}|{kind}:{action}"
                subject_count = self.subjects.count(subject_key, now)
                if subject_count < 0.5:
                    found.append(
                        Anomaly(
                            "actor_new_action",
                            0.65,
                            {"actor": user, "action": action},
                        )
                    )
                self.subjects.observe(subject_key, now)
        elif kind == "integrity":
            change = str(data.get("change", ""))
            if change in ("new", "changed", "removed"):
                found.append(
                    Anomaly(
                        "integrity_change",
                        0.7,
                        {"path": data.get("path"), "change": change},
                    )
                )
        return found

    def export_state(self) -> dict[str, Any]:
        return {
            "edges": self.edges.export(),
            "destinations": self.destinations.export(),
            "actions": self.actions.export(),
            "subjects": self.subjects.export(),
            "sequence": self.sequence.export(),
        }

    def import_state(self, data: dict[str, Any], now: float) -> None:
        self.edges.import_state(data.get("edges") or {}, now)
        self.destinations.import_state(data.get("destinations") or {}, now)
        self.actions.import_state(data.get("actions") or {}, now)
        self.subjects.import_state(data.get("subjects") or {}, now)
        self.sequence.import_state(data.get("sequence") or {}, now)

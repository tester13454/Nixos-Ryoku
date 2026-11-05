from __future__ import annotations

import json
import re
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

from .events import get_path

VALID_SEVERITIES = ("low", "medium", "high", "critical")


@dataclass
class Rule:
    id: str
    title: str
    severity: str
    weight: int
    match: dict[str, Any]
    attack: list[str] = field(default_factory=list)
    description: str = ""
    entity: str = "host"

    @classmethod
    def from_dict(cls, data: dict[str, Any]) -> "Rule":
        severity = str(data.get("severity", "medium")).lower()
        if severity not in VALID_SEVERITIES:
            severity = "medium"
        return cls(
            id=str(data["id"]),
            title=str(data.get("title", data["id"])),
            severity=severity,
            weight=int(data.get("weight", 0)),
            match=data.get("match", {}),
            attack=list(data.get("attack", []) or []),
            description=str(data.get("description", "")),
            entity=str(data.get("entity", "host")),
        )

    def evaluate(self, event: dict[str, Any]) -> bool:
        return match_node(self.match, event)


def match_node(node: Any, event: dict[str, Any]) -> bool:
    if not isinstance(node, dict):
        return False
    if "all" in node:
        return all(match_node(item, event) for item in node["all"])
    if "any" in node:
        return any(match_node(item, event) for item in node["any"])
    if "not" in node:
        return not match_node(node["not"], event)
    for path, expected in node.items():
        if not match_field(event, path, expected):
            return False
    return bool(node)


def match_field(event: dict[str, Any], path: str, expected: Any) -> bool:
    value = get_path(event, path)
    if isinstance(expected, dict):
        if "exists" in expected:
            return (value is not None) == bool(expected["exists"])
        if "missing" in expected:
            return (value is None) == bool(expected["missing"])
        if "regex" in expected:
            if value is None:
                return False
            flags = re.IGNORECASE if expected.get("ci", True) else 0
            return re.search(str(expected["regex"]), str(value), flags) is not None
        if "in" in expected:
            options = expected["in"]
            return value in options or str(value) in [str(o) for o in options]
        if "contains" in expected:
            return value is not None and str(expected["contains"]) in str(value)
        if "gte" in expected:
            try:
                return float(value) >= float(expected["gte"])
            except (TypeError, ValueError):
                return False
        if "lte" in expected:
            try:
                return float(value) <= float(expected["lte"])
            except (TypeError, ValueError):
                return False
        return False
    if value is None:
        return False
    if isinstance(expected, str) and expected.startswith("~"):
        return re.search(expected[1:], str(value), re.IGNORECASE) is not None
    if isinstance(expected, bool):
        return bool(value) is expected
    return str(value) == str(expected)


class RuleEngine:
    def __init__(self, rules: list[Rule]) -> None:
        self.rules = rules

    @classmethod
    def load(cls, directory: Path) -> "RuleEngine":
        rules: list[Rule] = []
        if directory.exists():
            for path in sorted(directory.glob("*.json")):
                try:
                    data = json.loads(path.read_text(encoding="utf-8"))
                except (OSError, ValueError):
                    continue
                entries = data if isinstance(data, list) else [data]
                for entry in entries:
                    if isinstance(entry, dict) and "id" in entry:
                        rules.append(Rule.from_dict(entry))
        rules.sort(key=lambda rule: rule.weight, reverse=True)
        return cls(rules)

    def evaluate(self, event: dict[str, Any]) -> list[Rule]:
        hits: list[Rule] = []
        for rule in self.rules:
            try:
                if rule.evaluate(event):
                    hits.append(rule)
            except Exception:
                continue
        return hits

    def entity(self, event: dict[str, Any], rule: Rule) -> str:
        if rule.entity == "actor":
            actor = event.get("actor") or {}
            for key in ("user", "email", "user_id", "uid"):
                if actor.get(key) not in (None, ""):
                    return f"{key}:{actor[key]}"
        return f"host:{event.get('host') or event.get('data', {}).get('host', '?')}"

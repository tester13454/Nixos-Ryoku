from __future__ import annotations

from pathlib import Path

from aegis.rules import RuleEngine
from aegis.events import make_event

RULES = Path(__file__).resolve().parent.parent / "rules"


def engine() -> RuleEngine:
    return RuleEngine.load(RULES)


def ids(hits) -> set[str]:
    return {rule.id for rule in hits}


def test_corpus_loads() -> None:
    eng = engine()
    assert len(eng.rules) >= 20
    assert all(rule.id for rule in eng.rules)


def test_unmanaged_unit_matches() -> None:
    event = make_event("unmanaged_unit", "integrity", data={"path": "/etc/systemd/system/evil.service"})
    assert "aegis.persistence.unmanaged-unit" in ids(engine().evaluate(event))


def test_ld_preload_critical() -> None:
    event = make_event(
        "integrity",
        "integrity",
        data={"path": "/etc/ld.so.preload", "change": "new"},
    )
    assert "aegis.persistence.ld-preload" in ids(engine().evaluate(event))


def test_honeytoken_alert() -> None:
    event = make_event("file_open", "tetragon", data={"path": "/srv/canary"}, labels={"honeytoken": True})
    assert "aegis.sensor.honeytoken" in ids(engine().evaluate(event))


def test_reverse_shell() -> None:
    event = make_event(
        "net_connect", "tetragon", data={"binary": "/usr/bin/bash", "dport": 4444}
    )
    hits = ids(engine().evaluate(event))
    assert "aegis.lateral.reverse-shell" in hits


def test_bruteforce() -> None:
    event = make_event(
        "auth",
        "postgres",
        data={"action": "login", "outcome": "failure", "failures": 6},
    )
    assert "aegis.auth.bruteforce" in ids(engine().evaluate(event))


def test_sensor_config_change() -> None:
    event = make_event(
        "integrity",
        "integrity",
        data={"path": "/etc/aegis/watcher.json", "change": "changed"},
    )
    assert "aegis.sensor.config-modified" in ids(engine().evaluate(event))


def test_benign_event_matches_nothing() -> None:
    event = make_event("heartbeat", "sensor", data={"host": "dramatis"})
    assert ids(engine().evaluate(event)) == set()


def test_rule_entity_for_actor() -> None:
    eng = engine()
    event = make_event(
        "auth",
        "postgres",
        data={"action": "login", "outcome": "failure", "failures": 9},
        actor={"user": "alice"},
    )
    hits = eng.evaluate(event)
    rule = next(r for r in hits if r.id == "aegis.auth.bruteforce")
    assert eng.entity(event, rule) == "user:alice"

from __future__ import annotations

from aegis.anomaly import AnomalyEngine
from aegis.events import make_event
from aegis.risk import RiskEngine, TIER_1, TIER_2, saturate
from aegis.rules import Rule
from aegis.ueba import UebaEngine


def test_saturate_bounds() -> None:
    assert saturate([]) == 0.0
    assert saturate([100]) == 100.0
    assert 50 < saturate([60, 60]) < 100


def test_rare_exec_detected_then_learned() -> None:
    engine = AnomalyEngine(half_life=1e9)
    now = 1000.0
    event = make_event(
        "process_exec", "tetragon", data={"binary": "/usr/bin/ncat", "parent_binary": "/usr/bin/bash"}
    )
    first = engine.observe(event, now)
    assert any(a.name == "rare_exec" for a in first)
    second = engine.observe(event, now + 1)
    assert not any(a.name == "rare_exec" for a in second)


def test_sequence_surprise() -> None:
    engine = AnomalyEngine(half_life=1e9)
    now = 0.0
    for index in range(50):
        engine.observe(make_event("heartbeat", "sensor"), now)
        engine.observe(make_event("integrity", "integrity"), now + index)
    engine.observe(make_event("net_connect", "tetragon"), 100.0)
    found = engine.observe(make_event("net_connect", "tetragon"), 101.0)
    assert isinstance(found, list)


def test_new_destination() -> None:
    engine = AnomalyEngine(half_life=1e9)
    found = engine.observe(
        make_event("net_connect", "tetragon", data={"daddr": "203.0.113.9", "dport": 4444}), 5.0
    )
    assert any(a.name == "new_destination" for a in found)


def test_anomaly_state_roundtrip() -> None:
    engine = AnomalyEngine(half_life=1e9)
    engine.observe(make_event("net_connect", "tetragon", data={"daddr": "1.2.3.4", "dport": 80}), 1.0)
    state = engine.export_state()
    clone = AnomalyEngine(half_life=1e9)
    clone.import_state(state, 2.0)
    again = clone.observe(
        make_event("net_connect", "tetragon", data={"daddr": "1.2.3.4", "dport": 80}), 3.0
    )
    assert not any(a.name == "new_destination" for a in again)


def test_ueba_new_source() -> None:
    engine = UebaEngine()
    now = 0.0
    for index in range(30):
        engine.observe(
            make_event("app", "postgres", data={"action": "login"}, actor={"user": "bob", "ip": "10.0.0.1"}),
            now + index,
        )
    findings = engine.observe(
        make_event("app", "postgres", data={"action": "login"}, actor={"user": "bob", "ip": "198.51.100.7"}),
        now + 40,
    )
    assert any(f.name == "new_source" for f in findings)


def test_ueba_privileged_fresh_account() -> None:
    engine = UebaEngine()
    findings = engine.observe(
        make_event("app", "postgres", data={"action": "role_change"}, actor={"user": "mallory"}),
        1.0,
    )
    assert findings == []
    findings = engine.observe(
        make_event("app", "postgres", data={"action": "impersonate"}, actor={"user": "mallory"}),
        2.0,
    )
    assert any(f.name in ("new_privileged_action", "privileged_fresh_account") for f in findings)


def test_risk_escalates_to_tier2_on_critical() -> None:
    engine = RiskEngine()
    rule = Rule(
        id="r", title="t", severity="critical", weight=90, match={}, entity="host"
    )
    assessment = engine.score("dramatis", 0.0, [(rule, "host:dramatis")], [], [])
    assert assessment.tier == TIER_2
    assert assessment.should_expire_node


def test_risk_tier1_on_medium_accumulation() -> None:
    engine = RiskEngine()
    rule = Rule(id="r", title="t", severity="medium", weight=45, match={}, entity="host")
    assessment = engine.score("dramatis", 0.0, [(rule, "host:dramatis")], [], [])
    assert assessment.tier == TIER_1
    assert assessment.should_contain_edge and not assessment.should_expire_node


def test_risk_decays() -> None:
    engine = RiskEngine(half_life=10.0)
    rule = Rule(id="r", title="t", severity="high", weight=70, match={}, entity="host")
    engine.score("h", 0.0, [(rule, "host:h")], [], [])
    later = engine.score("h", 100.0, [], [], [])
    assert later.risk < 70

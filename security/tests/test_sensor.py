from __future__ import annotations

import json
from pathlib import Path

from aegis.chain import verify_batch
from aegis.config import Config
from aegis.events import make_event
from aegis.sensor import Sensor


class FakeTransport:
    def __init__(self) -> None:
        self.sent: list[bytes] = []
        self.status = 202

    def send(self, payload: bytes) -> int:
        self.sent.append(payload)
        return self.status


def make_sensor(tmp_path: Path) -> Sensor:
    cfg = Config(
        {
            "host": "dramatis",
            "state_dir": str(tmp_path),
            "key_file": str(tmp_path / "sensor.key"),
            "salt_file": str(tmp_path / "salt"),
            "batch": {"max_events": 100, "flush_seconds": 5},
            "watcher": {"url": ""},
            "sources": {},
        }
    )
    return Sensor(cfg)


def test_flush_signs_and_drains(tmp_path: Path) -> None:
    sensor = make_sensor(tmp_path)
    transport = FakeTransport()
    sensor.transport = transport
    sensor.buffer.append(make_event("heartbeat", "sensor", data={"host": "dramatis"}))
    sensor.flush(force=True)
    assert len(transport.sent) == 1
    batch = json.loads(transport.sent[0])
    verify_batch(batch)
    assert batch["seq"] == 1
    assert batch["host"] == "dramatis"
    assert batch["events"][0]["kind"] == "heartbeat"
    assert list(sensor.spool.glob("batch-*.json")) == []


def test_spool_retains_on_failure(tmp_path: Path) -> None:
    sensor = make_sensor(tmp_path)
    transport = FakeTransport()
    transport.status = 503
    sensor.transport = transport
    sensor.buffer.append(make_event("heartbeat", "sensor"))
    sensor.flush(force=True)
    assert len(list(sensor.spool.glob("batch-*.json"))) == 1


def test_chain_continues_across_flushes(tmp_path: Path) -> None:
    sensor = make_sensor(tmp_path)
    transport = FakeTransport()
    sensor.transport = transport
    sensor.buffer.append(make_event("a", "x"))
    sensor.flush(force=True)
    sensor.buffer.append(make_event("b", "x"))
    sensor.flush(force=True)
    first = json.loads(transport.sent[0])
    second = json.loads(transport.sent[1])
    assert second["prev_hash"] == first["hash"]
    assert second["seq"] == 2

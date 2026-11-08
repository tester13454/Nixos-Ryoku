from __future__ import annotations

from pathlib import Path

from aegis.alerts import secret_value
from aegis.config import Config, relay_template, sensor_template, watcher_template


def test_config_get_and_section() -> None:
    cfg = Config({"a": {"b": {"c": 1}}, "top": "x"})
    assert cfg.get("a.b.c") == 1
    assert cfg.get("a.b") == {"c": 1}
    assert cfg.get("missing", "d") == "d"
    assert cfg.get("top") == "x"
    assert cfg.section("a.b").get("c") == 1
    assert cfg.section("nope").data == {}


def test_templates_are_consistent_shapes() -> None:
    sensor = sensor_template()
    assert "sources" in sensor and "watcher" in sensor and "batch" in sensor
    watcher = watcher_template()
    assert {"bind", "allowed_pubkeys", "rules_dir", "alerts", "containment", "relay"} <= set(watcher)
    relay = relay_template()
    assert {"node_id", "key_file", "routes", "bind"} <= set(relay)


def test_secret_value_prefers_inline(tmp_path: Path) -> None:
    cfg = Config({"token": "inline", "token_file": str(tmp_path / "missing")})
    assert secret_value(cfg, "token") == "inline"


def test_secret_value_reads_file(tmp_path: Path) -> None:
    path = tmp_path / "token"
    path.write_text("file-secret\n", encoding="utf-8")
    cfg = Config({"token_file": str(path)})
    assert secret_value(cfg, "token") == "file-secret"


def test_secret_value_missing_returns_empty() -> None:
    assert secret_value(Config({}), "token") == ""

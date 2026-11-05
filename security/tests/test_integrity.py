from __future__ import annotations

from pathlib import Path

from aegis.collectors.integrity import IntegrityCollector
from aegis.config import Config


def make_collector(tmp_path: Path, targets: list[str]) -> IntegrityCollector:
    state = tmp_path / "state"
    state.mkdir()
    cfg = Config({"enabled": True, "interval": 0, "paths": targets, "max_files": 100})
    return IntegrityCollector(cfg, state, b"salt")


def test_baseline_then_change(tmp_path: Path) -> None:
    target = tmp_path / "watch"
    target.mkdir()
    file = target / "a.conf"
    file.write_text("v1", encoding="utf-8")
    collector = make_collector(tmp_path, [str(target)])

    assert collector.poll() == []

    file.write_text("v2", encoding="utf-8")
    events = collector.poll()
    assert any(
        e["data"]["change"] == "changed" and e["data"]["path"] == str(file)
        for e in events
    )
    changed = next(e for e in events if e["data"]["path"] == str(file))
    assert changed["source"] == "integrity"


def test_new_and_removed(tmp_path: Path) -> None:
    target = tmp_path / "watch"
    target.mkdir()
    collector = make_collector(tmp_path, [str(target)])
    collector.poll()

    added = target / "b.conf"
    added.write_text("x", encoding="utf-8")
    events = collector.poll()
    assert any(e["data"]["change"] == "new" for e in events)

    added.unlink()
    events = collector.poll()
    assert any(
        e["data"]["change"] == "removed" and e["data"]["path"] == str(added)
        for e in events
    )


def test_regular_file_hashed_with_sha256(tmp_path: Path) -> None:
    file = tmp_path / "etc" / "app.conf"
    file.parent.mkdir()
    file.write_text("value", encoding="utf-8")
    collector = make_collector(tmp_path, [str(file)])
    scan = collector._scan()
    assert scan[str(file)]["hash"].startswith("sha256:")


def test_is_sensitive_paths(tmp_path: Path) -> None:
    collector = make_collector(tmp_path, [])
    assert collector._is_sensitive(Path("/etc/shadow"))
    assert collector._is_sensitive(Path("/etc/aegis/watcher.json"))
    assert collector._is_sensitive(Path("/root/.ssh/id_ed25519"))
    assert not collector._is_sensitive(Path("/tmp/x.conf"))

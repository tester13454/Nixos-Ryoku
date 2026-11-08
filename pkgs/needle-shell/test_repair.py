"""Comprehensive test suite for the repair/revert system.

Tests snapshot management, test runner, revert tool, config editor,
and orchestrator -- all with real filesystem operations using tmp_path.
"""
from __future__ import annotations

import json
import sys
from pathlib import Path
from typing import Any

import pytest

sys.path.insert(0, "/home/mst")

import yaml


# ═══════════════════════════════════════════════════════════════════════
# FIXTURES
# ═══════════════════════════════════════════════════════════════════════

@pytest.fixture
def isolated_env(tmp_path, monkeypatch):
    config_dir = tmp_path / ".config" / "needle_shell"
    config_dir.mkdir(parents=True)
    tests_dir = config_dir / "tests"
    tests_dir.mkdir()

    monkeypatch.setattr("needle_shell.core.snapshot.CONFIG_DIR", config_dir)
    monkeypatch.setattr("needle_shell.core.snapshot.SNAPSHOTS_DIR", config_dir / "snapshots")
    monkeypatch.setattr("needle_shell.core.snapshot.TRACKED_FILES", [
        config_dir / "keywords.yaml",
        config_dir / "tests" / "custom_tests.yaml",
    ])
    monkeypatch.setattr("needle_shell.core.config.CONFIG_DIR", config_dir)
    monkeypatch.setattr("needle_shell.core.config.CONFIG_FILE", config_dir / "keywords.yaml")
    monkeypatch.setattr("needle_shell.tools.test_runner.CONFIG_DIR", config_dir)
    monkeypatch.setattr("needle_shell.tools.test_runner.TESTS_DIR", tests_dir)
    monkeypatch.setattr("needle_shell.tools.test_runner.DEFAULT_TEST_FILE", tests_dir / "custom_tests.yaml")
    monkeypatch.setattr("needle_shell.tools.config_editor.CONFIG_DIR", config_dir)
    monkeypatch.setattr("needle_shell.tools.config_editor.CONFIG_FILE", config_dir / "keywords.yaml")

    return config_dir


@pytest.fixture
def mgr(isolated_env):
    from needle_shell.core.snapshot import SnapshotManager
    return SnapshotManager()


@pytest.fixture
def sample_config(isolated_env):
    config = {
        "tools": {
            "locate": {
                "signals": ["find", "files", "locate"],
                "patterns": [r"\b(find|locate)\b"],
                "weight": 1.0,
            },
            "search": {
                "signals": ["grep", "search", "text"],
                "patterns": [r"\b(grep|search)\s+for\b"],
                "weight": 1.0,
            },
        }
    }
    path = isolated_env / "keywords.yaml"
    with open(path, "w") as f:
        yaml.dump(config, f)
    return config


@pytest.fixture
def sample_tests(isolated_env):
    tests = {
        "tests": [
            {"query": "find py files", "expected_tool": "locate", "description": "basic"},
            {"query": "grep for TODO", "expected_tool": "search", "description": "basic"},
        ]
    }
    path = isolated_env / "tests" / "custom_tests.yaml"
    with open(path, "w") as f:
        yaml.dump(tests, f)
    return tests


def _exists(base: Path, rel: str) -> bool:
    return (base / rel).exists()


# ═══════════════════════════════════════════════════════════════════════
# SNAPSHOT MANAGER TESTS
# ═══════════════════════════════════════════════════════════════════════

class TestSnapshotManager:
    def test_create_snapshot(self, mgr, sample_config, sample_tests):
        snap_id = mgr.create(label="test")
        assert snap_id.startswith("snap_")

    def test_create_snapshot_content(self, mgr, sample_config, sample_tests):
        snap_id = mgr.create()
        data = mgr._load_snapshot(snap_id)
        assert "files" in data
        assert "keywords.yaml" in data["files"]
        assert "tests/custom_tests.yaml" in data["files"]

    def test_create_snapshot_stores_yaml(self, mgr, sample_config, sample_tests):
        snap_id = mgr.create()
        data = mgr._load_snapshot(snap_id)
        assert "find" in data["files"]["keywords.yaml"]

    def test_restore_snapshot(self, mgr, sample_config, sample_tests, isolated_env):
        snap_id = mgr.create()
        (isolated_env / "keywords.yaml").write_text("tools: {}\n")
        mgr.restore(snap_id)
        assert "find" in (isolated_env / "keywords.yaml").read_text()

    def test_restore_tests_alongside_config(self, mgr, sample_config, sample_tests, isolated_env):
        snap_id = mgr.create()
        (isolated_env / "tests" / "custom_tests.yaml").unlink()
        mgr.restore(snap_id)
        assert _exists(isolated_env, "keywords.yaml")
        assert (isolated_env / "tests" / "custom_tests.yaml").exists()

    def test_update_good(self, mgr, sample_config, sample_tests):
        snap_id = mgr.create()
        mgr.update_good(snap_id)
        assert mgr.get_good() == snap_id

    def test_get_good_none(self, mgr):
        assert mgr.get_good() is None

    def test_get_current(self, mgr, sample_config, sample_tests):
        snap_id = mgr.create()
        assert mgr.get_current() == snap_id

    def test_get_current_none(self, mgr):
        assert mgr.get_current() is None

    def test_has_changed_no_good(self, mgr, sample_config, sample_tests):
        mgr.create()
        assert mgr.has_changed() is True

    def test_has_changed_same(self, mgr, sample_config, sample_tests):
        snap_id = mgr.create()
        mgr.update_good(snap_id)
        assert mgr.has_changed() is False

    def test_has_changed_different(self, mgr, sample_config, sample_tests, isolated_env):
        snap1 = mgr.create()
        mgr.update_good(snap1)
        (isolated_env / "keywords.yaml").write_text("tools: {locate: {signals: [new]}}\n")
        snap2 = mgr.create()
        assert mgr.has_changed() is True

    def test_list_snapshots(self, mgr, sample_config, sample_tests, isolated_env):
        mgr.create(label="first")
        (isolated_env / "keywords.yaml").write_text("tools: {locate: {signals: [a]}}\n")
        mgr.create(label="second")
        snaps = mgr.list_snapshots()
        assert len(snaps) == 2
        assert snaps[0]["label"] == "second"

    def test_delete_snapshot(self, mgr, sample_config, sample_tests, isolated_env):
        snap1 = mgr.create(label="keep")
        (isolated_env / "keywords.yaml").write_text("tools: {locate: {signals: [b]}}\n")
        snap2 = mgr.create(label="delete")
        assert mgr.delete(snap2) is True
        assert len(mgr.list_snapshots()) == 1

    def test_delete_good_snapshot_fails(self, mgr, sample_config, sample_tests):
        snap_id = mgr.create()
        mgr.update_good(snap_id)
        with pytest.raises(ValueError, match="cannot delete"):
            mgr.delete(snap_id)

    def test_delete_nonexistent(self, mgr):
        assert mgr.delete("snap_nonexistent") is False

    def test_garbage_collect(self, mgr, sample_config, sample_tests):
        mgr.update_good(mgr.create())
        for i in range(25):
            mgr.create(label=f"snap_{i}")
        mgr.garbage_collect(keep=5)
        assert len(mgr.list_snapshots()) <= 6

    def test_hash_deterministic(self, mgr, sample_config, sample_tests):
        id1 = mgr.create()
        id2 = mgr.create()
        assert id1 == id2

    def test_hash_changes_on_content(self, mgr, sample_config, sample_tests, isolated_env):
        id1 = mgr.create()
        (isolated_env / "keywords.yaml").write_text("changed: true\n")
        id2 = mgr.create()
        assert id1 != id2

    def test_snapshot_format(self, mgr, sample_config, sample_tests):
        snap_id = mgr.create(label="format test")
        data = mgr._load_snapshot(snap_id)
        assert "id" in data
        assert "hash" in data
        assert "timestamp" in data
        assert "files" in data
        assert data["label"] == "format test"


# ═══════════════════════════════════════════════════════════════════════
# TEST RUNNER TESTS
# ═══════════════════════════════════════════════════════════════════════

class TestTestRunner:
    def test_run_empty_suite(self, isolated_env):
        from needle_shell.tools.test_runner import run_suite
        result = run_suite(test_cases=[], config={})
        assert result["total"] == 0

    def test_run_passing_test(self, isolated_env):
        from needle_shell.tools.test_runner import run_suite
        cases = [{"query": "find py files", "expected_tool": "locate"}]
        result = run_suite(test_cases=cases)
        assert result["passed"] == 1
        assert result["failed"] == 0

    def test_run_failing_test(self, isolated_env):
        from needle_shell.tools.test_runner import run_suite
        cases = [{"query": "find py files", "expected_tool": "search"}]
        result = run_suite(test_cases=cases)
        assert result["failed"] == 1

    def test_run_multiple_tests(self, isolated_env):
        from needle_shell.tools.test_runner import run_suite
        cases = [
            {"query": "find py files", "expected_tool": "locate"},
            {"query": "grep for TODO", "expected_tool": "search"},
            {"query": "cat utils.py", "expected_tool": "view"},
        ]
        result = run_suite(test_cases=cases)
        assert result["total"] == 3

    def test_validate_missing_query(self):
        from needle_shell.tools.test_runner import _validate_test_case
        assert _validate_test_case({"expected_tool": "locate"}) is not None

    def test_validate_missing_tool(self):
        from needle_shell.tools.test_runner import _validate_test_case
        assert _validate_test_case({"query": "find"}) is not None

    def test_validate_valid(self):
        from needle_shell.tools.test_runner import _validate_test_case
        assert _validate_test_case({"query": "find", "expected_tool": "locate"}) is None

    def test_validate_not_dict(self):
        from needle_shell.tools.test_runner import _validate_test_case
        assert _validate_test_case("bad") is not None

    def test_format_report_passing(self):
        from needle_shell.tools.test_runner import format_report
        result = {"passed": 5, "failed": 0, "total": 5, "errors": 0, "results": []}
        assert "PASS" in format_report(result)

    def test_format_report_failing(self):
        from needle_shell.tools.test_runner import format_report
        result = {"passed": 3, "failed": 2, "total": 5, "errors": 0,
                  "results": [{"query": "x", "expected": "a", "actual": "b", "pass": False}]}
        assert "FAIL" in format_report(result)

    def test_format_report_empty(self):
        from needle_shell.tools.test_runner import format_report
        result = {"passed": 0, "failed": 0, "total": 0, "errors": 0, "results": []}
        assert "No test cases" in format_report(result)

    def test_add_test_case(self, isolated_env):
        from needle_shell.tools.test_runner import add_test_case, list_test_cases
        add_test_case("find py files", "locate", "basic test")
        cases = list_test_cases()
        assert len(cases) == 1
        assert cases[0]["query"] == "find py files"

    def test_add_no_duplicate(self, isolated_env):
        from needle_shell.tools.test_runner import add_test_case, list_test_cases
        add_test_case("find py files", "locate")
        add_test_case("find py files", "locate")
        assert len(list_test_cases()) == 1

    def test_remove_test_case(self, isolated_env):
        from needle_shell.tools.test_runner import add_test_case, remove_test_case, list_test_cases
        add_test_case("find py files", "locate")
        add_test_case("grep for TODO", "search")
        remove_test_case("find py files")
        cases = list_test_cases()
        assert len(cases) == 1
        assert cases[0]["query"] == "grep for TODO"

    def test_remove_by_tool(self, isolated_env):
        from needle_shell.tools.test_runner import add_test_case, remove_test_case, list_test_cases
        add_test_case("find files", "locate")
        add_test_case("find files", "search")
        remove_test_case("find files", expected_tool="locate")
        cases = list_test_cases()
        assert len(cases) == 1
        assert cases[0]["expected_tool"] == "search"

    def test_load_from_yaml(self, isolated_env, sample_tests):
        from needle_shell.tools.test_runner import _load_test_cases
        assert len(_load_test_cases()) == 2

    def test_load_missing_file(self, isolated_env):
        from needle_shell.tools.test_runner import _load_test_cases
        assert _load_test_cases(Path("/nonexistent")) == []

    def test_error_handling_invalid(self, isolated_env):
        from needle_shell.tools.test_runner import run_suite
        result = run_suite(test_cases=[{"query": 123, "expected_tool": 456}])
        assert result["errors"] == 1

    def test_exception_in_pick(self, isolated_env, monkeypatch):
        from needle_shell.tools.test_runner import run_suite
        monkeypatch.setattr("needle_shell.tools.test_runner.pick_tool",
                            lambda q, c: (_ for _ in ()).throw(RuntimeError("boom")))
        # Actually we need a real function
        def bad_pick(q, c):
            raise RuntimeError("boom")
        monkeypatch.setattr("needle_shell.tools.test_runner.pick_tool", bad_pick)
        result = run_suite(test_cases=[{"query": "find", "expected_tool": "locate"}])
        assert result["errors"] == 1


# ═══════════════════════════════════════════════════════════════════════
# REVERT TOOL TESTS
# ═══════════════════════════════════════════════════════════════════════

class TestRevertTool:
    def test_status_no_state(self, mgr):
        from needle_shell.tools.revert import status
        result = status(mgr)
        assert result["current"] is None
        assert result["good"] is None
        assert result["changed"] is True

    def test_status_with_state(self, mgr, sample_config, sample_tests):
        from needle_shell.tools.revert import status
        snap_id = mgr.create()
        mgr.update_good(snap_id)
        result = status(mgr)
        assert result["current"] == snap_id
        assert result["good"] == snap_id
        assert result["changed"] is False

    def test_create_safety_snapshot(self, mgr, sample_config, sample_tests):
        from needle_shell.tools.revert import create_safety_snapshot
        snap_id = create_safety_snapshot("test", mgr)
        assert snap_id.startswith("snap_")

    def test_revert_no_good_state(self, mgr):
        from needle_shell.tools.revert import revert
        result = revert(mgr)
        assert result["success"] is False
        assert "no last known good" in result["error"]

    def test_revert_success(self, mgr, sample_config, sample_tests, isolated_env):
        from needle_shell.tools.revert import revert
        snap_id = mgr.create()
        mgr.update_good(snap_id)
        (isolated_env / "keywords.yaml").write_text("changed: true\n")
        result = revert(mgr)
        assert result["success"] is True
        assert "find" in (isolated_env / "keywords.yaml").read_text()

    def test_snapshot_and_test_pass(self, mgr, sample_config, sample_tests):
        from needle_shell.tools.revert import snapshot_and_test
        result = snapshot_and_test(
            change_fn=None,
            test_fn=lambda: {"passed": 2, "failed": 0, "total": 2, "errors": 0, "results": []},
            mgr=mgr,
        )
        assert result["success"] is True
        assert result["action"] == "passed"

    def test_snapshot_and_test_fail(self, mgr, sample_config, sample_tests, isolated_env):
        from needle_shell.tools.revert import snapshot_and_test
        original = (isolated_env / "keywords.yaml").read_text()
        result = snapshot_and_test(
            change_fn=lambda: (isolated_env / "keywords.yaml").write_text("bad: true\n"),
            test_fn=lambda: {"passed": 0, "failed": 1, "total": 1, "errors": 0, "results": []},
            mgr=mgr,
        )
        assert result["success"] is False
        assert result["action"] == "reverted"
        assert "find" in (isolated_env / "keywords.yaml").read_text()

    def test_snapshot_and_test_change_fn_raises(self, mgr, sample_config, sample_tests):
        from needle_shell.tools.revert import snapshot_and_test
        result = snapshot_and_test(
            change_fn=lambda: (_ for _ in ()).throw(RuntimeError("change failed")),
            test_fn=lambda: {"passed": 1, "failed": 0, "total": 1, "errors": 0, "results": []},
            mgr=mgr,
        )
        assert result["success"] is False
        assert "change function failed" in result["error"]

    def test_snapshot_and_test_test_fn_raises(self, mgr, sample_config, sample_tests):
        from needle_shell.tools.revert import snapshot_and_test
        result = snapshot_and_test(
            change_fn=None,
            test_fn=lambda: (_ for _ in ()).throw(RuntimeError("test crashed")),
            mgr=mgr,
        )
        assert result["success"] is False
        assert "test function failed" in result["error"]

    def test_list_snapshots(self, mgr, sample_config, sample_tests, isolated_env):
        from needle_shell.tools.revert import list_snapshots
        mgr.create(label="a")
        (isolated_env / "keywords.yaml").write_text("tools: {locate: {signals: [c]}}\n")
        mgr.create(label="b")
        snaps = list_snapshots(mgr)
        assert len(snaps) == 2

    def test_delete_snapshot_ok(self, mgr, sample_config, sample_tests):
        from needle_shell.tools.revert import delete_snapshot
        snap_id = mgr.create()
        result = delete_snapshot(snap_id, mgr)
        assert result["success"] is True

    def test_delete_good_fails(self, mgr, sample_config, sample_tests):
        from needle_shell.tools.revert import delete_snapshot
        snap_id = mgr.create()
        mgr.update_good(snap_id)
        result = delete_snapshot(snap_id, mgr)
        assert result["success"] is False
        assert "cannot delete" in result["error"]

    def test_format_status(self):
        from needle_shell.tools.revert import format_status
        result = {"current": "snap_a", "good": "snap_b", "changed": True, "snapshot_count": 5}
        output = format_status(result)
        assert "snap_a" in output
        assert "YES" in output


# ═══════════════════════════════════════════════════════════════════════
# CONFIG EDITOR TESTS
# ═══════════════════════════════════════════════════════════════════════

class TestConfigEditor:
    def test_add_signal(self, isolated_env):
        from needle_shell.tools.config_editor import add_signal, get_user_overrides
        result = add_signal("locate", "rust files", snapshot=False)
        assert result["success"] is True
        cfg = get_user_overrides()
        assert "rust files" in cfg["tools"]["locate"]["signals"]

    def test_add_signal_duplicate(self, isolated_env):
        from needle_shell.tools.config_editor import add_signal
        add_signal("locate", "find", snapshot=False)
        result = add_signal("locate", "find", snapshot=False)
        assert result["action"] == "already_exists"

    def test_remove_signal(self, isolated_env):
        from needle_shell.tools.config_editor import add_signal, remove_signal, get_user_overrides
        add_signal("locate", "test_signal", snapshot=False)
        result = remove_signal("locate", "test_signal", snapshot=False)
        assert result["success"] is True
        assert "test_signal" not in get_user_overrides().get("tools", {}).get("locate", {}).get("signals", [])

    def test_remove_signal_not_found(self, isolated_env):
        from needle_shell.tools.config_editor import remove_signal
        result = remove_signal("locate", "nonexistent", snapshot=False)
        assert result["success"] is False

    def test_add_pattern(self, isolated_env):
        from needle_shell.tools.config_editor import add_pattern, get_user_overrides
        result = add_pattern("locate", r"\brust\b", snapshot=False)
        assert result["success"] is True
        assert r"\brust\b" in get_user_overrides()["tools"]["locate"]["patterns"]

    def test_add_pattern_invalid_regex(self, isolated_env):
        from needle_shell.tools.config_editor import add_pattern
        result = add_pattern("locate", r"[invalid", snapshot=False)
        assert result["success"] is False
        assert "invalid regex" in result["error"]

    def test_remove_pattern(self, isolated_env):
        from needle_shell.tools.config_editor import add_pattern, remove_pattern
        add_pattern("locate", r"\btest\b", snapshot=False)
        result = remove_pattern("locate", r"\btest\b", snapshot=False)
        assert result["success"] is True

    def test_set_weight(self, isolated_env):
        from needle_shell.tools.config_editor import set_weight, get_user_overrides
        result = set_weight("locate", 2.5, snapshot=False)
        assert result["success"] is True
        assert get_user_overrides()["tools"]["locate"]["weight"] == 2.5

    def test_set_weight_out_of_range(self, isolated_env):
        from needle_shell.tools.config_editor import set_weight
        result = set_weight("locate", 15.0, snapshot=False)
        assert result["success"] is False

    def test_add_non_cli_pattern(self, isolated_env):
        from needle_shell.tools.config_editor import add_non_cli_pattern, get_user_overrides
        result = add_non_cli_pattern(r"\btestpattern\b", snapshot=False)
        assert result["success"] is True
        assert r"\btestpattern\b" in get_user_overrides()["non_cli"]["patterns"]

    def test_add_non_cli_keyword(self, isolated_env):
        from needle_shell.tools.config_editor import add_non_cli_keyword, get_user_overrides
        result = add_non_cli_keyword("testword", snapshot=False)
        assert result["success"] is True
        assert "testword" in get_user_overrides()["non_cli"]["keywords"]

    def test_reset_to_defaults(self, isolated_env):
        from needle_shell.tools.config_editor import add_signal, reset_to_defaults, get_user_overrides
        add_signal("locate", "custom_signal", snapshot=False)
        assert "custom_signal" in get_user_overrides()["tools"]["locate"]["signals"]
        reset_to_defaults(snapshot=False)
        assert get_user_overrides() == {}

    def test_get_current_config(self, isolated_env):
        from needle_shell.tools.config_editor import get_current_config
        cfg = get_current_config()
        assert "tools" in cfg
        assert "locate" in cfg["tools"]

    def test_get_defaults(self, isolated_env):
        from needle_shell.tools.config_editor import get_defaults
        defaults = get_defaults()
        assert "locate" in defaults["tools"]

    def test_snapshot_created_on_edit(self, isolated_env):
        from needle_shell.tools.config_editor import add_signal
        from needle_shell.core.snapshot import SnapshotManager
        add_signal("locate", "snap_test", snapshot=True)
        mgr = SnapshotManager()
        snaps = mgr.list_snapshots()
        assert len(snaps) >= 1
        assert any("snap_test" in s.get("label", "") for s in snaps)


# ═══════════════════════════════════════════════════════════════════════
# ORCHESTRATOR TESTS
# ═══════════════════════════════════════════════════════════════════════

class TestOrchestrator:
    def test_safe_config_change_pass(self, isolated_env, sample_config, sample_tests):
        from needle_shell.agents.orchestrator import safe_config_change
        from needle_shell.tools.config_editor import add_signal
        result = safe_config_change(
            change_fn=lambda: add_signal("locate", "safe_test", snapshot=False),
            test_fn=lambda: {"passed": 2, "failed": 0, "total": 2, "errors": 0, "results": []},
        )
        assert result["success"] is True
        assert result["action"] == "passed"

    def test_safe_config_change_fail_reverts(self, isolated_env, sample_config, sample_tests):
        from needle_shell.agents.orchestrator import safe_config_change
        original = (isolated_env / "keywords.yaml").read_text()
        result = safe_config_change(
            change_fn=lambda: (isolated_env / "keywords.yaml").write_text("bad: true\n"),
            test_fn=lambda: {"passed": 0, "failed": 1, "total": 1, "errors": 0, "results": []},
        )
        assert result["success"] is False
        assert result["action"] == "reverted"
        assert "find" in (isolated_env / "keywords.yaml").read_text()

    def test_parse_nl_add_signal(self):
        from needle_shell.agents.orchestrator import _parse_nl_instruction
        result = _parse_nl_instruction("add rust files to locate")
        assert result["action"] == "add_signal"
        assert result["tool"] == "locate"
        assert result["signal"] == "rust files"

    def test_parse_nl_remove_signal(self):
        from needle_shell.agents.orchestrator import _parse_nl_instruction
        result = _parse_nl_instruction("remove grep from search")
        assert result["action"] == "remove_signal"
        assert result["tool"] == "search"

    def test_parse_nl_add_pattern(self):
        from needle_shell.agents.orchestrator import _parse_nl_instruction
        result = _parse_nl_instruction(r"add \brust\b to locate")
        assert result["action"] == "add_pattern"

    def test_parse_nl_set_weight(self):
        from needle_shell.agents.orchestrator import _parse_nl_instruction
        result = _parse_nl_instruction("set weight of locate to 2.5")
        assert result["action"] == "set_weight"
        assert result["weight"] == 2.5

    def test_parse_nl_non_cli_pattern(self):
        from needle_shell.agents.orchestrator import _parse_nl_instruction
        result = _parse_nl_instruction(r"add non-cli pattern \btest\b")
        assert result["action"] == "add_non_cli_pattern"

    def test_parse_nl_non_cli_keyword(self):
        from needle_shell.agents.orchestrator import _parse_nl_instruction
        result = _parse_nl_instruction("add non-cli keyword testword")
        assert result["action"] == "add_non_cli_keyword"

    def test_parse_nl_reset(self):
        from needle_shell.agents.orchestrator import _parse_nl_instruction
        result = _parse_nl_instruction("reset to defaults")
        assert result["action"] == "reset"

    def test_parse_nl_unrecognized(self):
        from needle_shell.agents.orchestrator import _parse_nl_instruction
        result = _parse_nl_instruction("do something random")
        assert result.get("success") is False

    def test_nl_config_change_pass(self, isolated_env, sample_config, sample_tests):
        from needle_shell.agents.orchestrator import nl_config_change
        result = nl_config_change(
            "add safe_nl_test to locate",
            test_fn=lambda: {"passed": 2, "failed": 0, "total": 2, "errors": 0, "results": []},
        )
        assert result["success"] is True

    def test_nl_config_change_bad_instruction(self, isolated_env, sample_config, sample_tests):
        from needle_shell.agents.orchestrator import nl_config_change
        result = nl_config_change("do something random")
        assert result["success"] is False
        assert "could not parse" in result["error"]

    def test_test_query(self, isolated_env, sample_config):
        from needle_shell.agents.orchestrator import test_query
        result = test_query("find py files", "locate")
        assert result["actual_tool"] == "locate"
        assert result["match"] is True

    def test_test_query_no_expected(self, isolated_env, sample_config):
        from needle_shell.agents.orchestrator import test_query
        result = test_query("find py files")
        assert "actual_tool" in result
        assert "match" not in result

    def test_full_status(self, isolated_env, sample_config, sample_tests):
        from needle_shell.agents.orchestrator import full_status
        result = full_status()
        assert "snapshot_status" in result
        assert "test_result" in result
        assert "config_path" in result

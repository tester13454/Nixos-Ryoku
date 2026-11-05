"""Orchestrator for needle_shell -- coordinates config changes, testing, and reverts.

This is the main entry point for safe config modifications. It coordinates:
  1. Config change: applies keyword/pattern changes
  2. Test runner: runs the user test suite
  3. Repair: reverts if tests fail

The orchestrator is a regular Python script. It calls the revert/test
tools (direct imports) for safety operations.

Usage:
    python -m needle_shell.agents.orchestrator change "add rust files to locate"
    python -m needle_shell.agents.orchestrator status
    python -m needle_shell.agents.orchestrator test "find py files"
"""
from __future__ import annotations

import json
import re
import subprocess
import sys
from pathlib import Path
from typing import Any, Callable

from needle_shell.core.config import load_config
from needle_shell.core.snapshot import SnapshotManager
from needle_shell.tools import test_runner, revert, config_editor


def safe_config_change(
    change_fn: Callable[[], None] | None = None,
    test_fn: Callable[[], dict[str, Any]] | None = None,
    label: str = "",
) -> dict[str, Any]:
    """Apply a config change safely with automatic test + revert.

    If tests fail, all changes are reverted to the last known good state.
    """
    return revert.snapshot_and_test(
        change_fn=change_fn,
        test_fn=test_fn,
        mgr=SnapshotManager(),
    )


def nl_config_change(
    instruction: str,
    test_fn: Callable[[], dict[str, Any]] | None = None,
) -> dict[str, Any]:
    """Apply a natural language config change safely."""
    mgr = SnapshotManager()
    snap_id = mgr.create(label=f"NL change: {instruction}")

    edit_result = _parse_nl_instruction(instruction)

    if not edit_result.get("success", True):
        return {
            "success": False,
            "action": "error",
            "snapshot_id": snap_id,
            "test_result": None,
            "error": f"could not parse: {edit_result.get('error', 'unknown')}",
            "changes_applied": False,
        }

    try:
        _apply_edit(edit_result)
    except Exception as exc:
        mgr.restore(snap_id)
        return {
            "success": False,
            "action": "reverted",
            "snapshot_id": snap_id,
            "test_result": None,
            "error": f"failed to apply edit: {exc}",
            "changes_applied": False,
        }

    if test_fn is not None:
        try:
            test_result = test_fn()
        except Exception as exc:
            mgr.restore(snap_id)
            return {
                "success": False,
                "action": "reverted",
                "snapshot_id": snap_id,
                "test_result": None,
                "error": f"test function failed: {exc}",
                "changes_applied": True,
            }
    else:
        test_result = test_runner.run_suite()

    if test_result.get("failed", 0) == 0 and test_result.get("errors", 0) == 0:
        mgr.update_good(snap_id)
        return {
            "success": True,
            "action": "passed",
            "snapshot_id": snap_id,
            "test_result": test_result,
            "error": None,
            "changes_applied": True,
        }
    else:
        mgr.restore(snap_id)
        return {
            "success": False,
            "action": "reverted",
            "snapshot_id": snap_id,
            "test_result": test_result,
            "error": f"{test_result.get('failed', 0)} test(s) failed",
            "changes_applied": True,
        }


def _parse_nl_instruction(instruction: str) -> dict[str, Any]:
    """Parse NL instruction into a structured edit (rule-based, no LLM)."""
    q = instruction.lower().strip()

    m = re.match(r"add\s+(.+?)\s+to\s+(\w+)", q)
    if m:
        what, tool = m.group(1).strip(), m.group(2).strip()
        if any(c in what for c in r"\.*+?[]{}|^$"):
            return {"action": "add_pattern", "tool": tool, "pattern": what}
        else:
            return {"action": "add_signal", "tool": tool, "signal": what}

    m = re.match(r"remove\s+(.+?)\s+from\s+(\w+)", q)
    if m:
        what, tool = m.group(1).strip(), m.group(2).strip()
        if any(c in what for c in r"\.*+?[]{}|^$"):
            return {"action": "remove_pattern", "tool": tool, "pattern": what}
        else:
            return {"action": "remove_signal", "tool": tool, "signal": what}

    m = re.match(r"set\s+weight\s+(?:of\s+)?(\w+)\s+to\s+([\d.]+)", q)
    if m:
        return {"action": "set_weight", "tool": m.group(1), "weight": float(m.group(2))}

    m = re.match(r"add\s+non[- ]?cli\s+(?:pattern|keyword)\s+(.+)", q)
    if m:
        what = m.group(1).strip()
        if any(c in what for c in r"\.*+?[]{}|^$"):
            return {"action": "add_non_cli_pattern", "pattern": what}
        else:
            return {"action": "add_non_cli_keyword", "keyword": what}

    if "reset" in q and "default" in q:
        return {"action": "reset"}

    return {"success": False, "error": f"unrecognized instruction: {instruction}"}


def _apply_edit(edit: dict[str, Any]) -> dict[str, Any]:
    """Apply a structured edit to the config."""
    action = edit["action"]
    dispatch = {
        "add_signal": lambda: config_editor.add_signal(edit["tool"], edit["signal"]),
        "remove_signal": lambda: config_editor.remove_signal(edit["tool"], edit["signal"]),
        "add_pattern": lambda: config_editor.add_pattern(edit["tool"], edit["pattern"]),
        "remove_pattern": lambda: config_editor.remove_pattern(edit["tool"], edit["pattern"]),
        "set_weight": lambda: config_editor.set_weight(edit["tool"], edit["weight"]),
        "add_non_cli_pattern": lambda: config_editor.add_non_cli_pattern(edit["pattern"]),
        "add_non_cli_keyword": lambda: config_editor.add_non_cli_keyword(edit["keyword"]),
        "reset": lambda: config_editor.reset_to_defaults(),
    }
    fn = dispatch.get(action)
    if fn is None:
        raise ValueError(f"unknown action: {action}")
    return fn()


def test_query(query: str, expected_tool: str | None = None) -> dict[str, Any]:
    """Test a single query against the current config."""
    from needle_shell.core.intent_engine import score_tools
    config = load_config()
    scores = score_tools(query, config)
    actual = scores[0][0] if scores else "locate"

    result = {
        "query": query,
        "actual_tool": actual,
        "expected_tool": expected_tool,
        "scores": scores[:3],
    }
    if expected_tool is not None:
        result["match"] = actual == expected_tool
    return result


def full_status() -> dict[str, Any]:
    """Get full system status."""
    mgr = SnapshotManager()
    status_result = revert.status(mgr)
    test_result = test_runner.run_suite()
    return {
        "snapshot_status": status_result,
        "test_result": test_result,
        "config_path": str(Path.home() / ".config" / "needle_shell" / "keywords.yaml"),
        "tests_path": str(Path.home() / ".config" / "needle_shell" / "tests" / "custom_tests.yaml"),
    }


def format_full_status(status: dict) -> str:
    """Format full status as human-readable string."""
    lines = ["=== needle_shell status ===", ""]

    ss = status["snapshot_status"]
    lines.append(f"Snapshots: {ss['snapshot_count']}")
    lines.append(f"Current:   {ss['current'] or '(none)'}")
    lines.append(f"Good:      {ss['good'] or '(none)'}")
    lines.append(f"Changed:   {'YES' if ss['changed'] else 'no'}")
    lines.append("")

    tr = status["test_result"]
    total = tr["total"]
    passed = tr["passed"]
    pct = (passed / total * 100) if total > 0 else 0
    lines.append(f"Tests: {passed}/{total} passed ({pct:.0f}%)")
    if tr["failed"]:
        lines.append(f"  {tr['failed']} failed")
    if tr["errors"]:
        lines.append(f"  {tr['errors']} errors")
    lines.append("")
    lines.append(f"Config: {status['config_path']}")
    lines.append(f"Tests:  {status['tests_path']}")
    return "\n".join(lines)


def main() -> None:
    import argparse
    parser = argparse.ArgumentParser(description="needle_shell orchestrator")
    sub = parser.add_subparsers(dest="cmd")

    chg = sub.add_parser("change", help="Apply a config change safely (NL)")
    chg.add_argument("instruction", help="Natural language instruction")

    test_p = sub.add_parser("test", help="Test a query")
    test_p.add_argument("query", help="Query to test")
    test_p.add_argument("--expected", "-e", help="Expected tool name")

    sub.add_parser("status", help="Show full system status")
    sub.add_parser("test-suite", help="Run the full test suite")
    args = parser.parse_args()

    if args.cmd == "change":
        result = nl_config_change(args.instruction)
        if result["success"]:
            print(f"OK: {result['action']}")
        else:
            print(f"FAILED: {result['error']}", file=sys.stderr)
            sys.exit(1)

    elif args.cmd == "test":
        result = test_query(args.query, args.expected)
        print(json.dumps(result, indent=2))

    elif args.cmd == "status":
        print(format_full_status(full_status()))

    elif args.cmd == "test-suite":
        result = test_runner.run_suite()
        print(test_runner.format_report(result))
        sys.exit(0 if result["failed"] == 0 and result["errors"] == 0 else 1)

    else:
        parser.print_help()


if __name__ == "__main__":
    main()

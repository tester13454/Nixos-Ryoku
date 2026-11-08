"""Revert tool for needle_shell — restores config + test suite to last known good state.

This is a REGULAR Python script (not a needle tool) that can be:
  1. Run standalone:   python -m needle_shell.tools.revert status
  2. Called via subprocess by needle agents
  3. Auto-invoked by the orchestrator after failed tests

The revert tool tracks changes via snapshots and can:
  - Check if state has changed from last known good
  - Create a safety snapshot before changes
  - Revert to last known good state
  - Update the "good state" marker after successful tests
"""
from __future__ import annotations

import json
import sys
from datetime import datetime, timezone
from pathlib import Path
from typing import Any

from needle_shell.core.snapshot import SnapshotManager


def status(mgr: SnapshotManager | None = None) -> dict[str, Any]:
    """Check current state vs last known good."""
    mgr = mgr or SnapshotManager()
    good_id = mgr.get_good()
    current_id = mgr.get_current()
    changed = mgr.has_changed()

    return {
        "current": current_id,
        "good": good_id,
        "changed": changed,
        "snapshot_count": len(mgr.list_snapshots()),
    }


def create_safety_snapshot(
    label: str = "",
    mgr: SnapshotManager | None = None,
) -> str:
    """Create a safety snapshot before making changes. Returns snap_id."""
    mgr = mgr or SnapshotManager()
    return mgr.create(label=label or "pre-change safety snapshot")


def revert(mgr: SnapshotManager | None = None) -> dict[str, Any]:
    """Revert to last known good state. Returns result dict."""
    mgr = mgr or SnapshotManager()
    good_id = mgr.get_good()

    if good_id is None:
        return {
            "success": False,
            "error": "no last known good state found — cannot revert",
            "action": "none",
        }

    try:
        mgr.restore(good_id)
        return {
            "success": True,
            "restored": good_id,
            "action": "reverted",
        }
    except Exception as exc:
        return {
            "success": False,
            "error": str(exc),
            "action": "revert_failed",
        }


def snapshot_and_test(
    change_fn: Any = None,
    test_fn: Any = None,
    mgr: SnapshotManager | None = None,
) -> dict[str, Any]:
    """The full safe-change workflow:
    1. Create safety snapshot
    2. Apply change (if provided)
    3. Run tests (if provided)
    4. If pass → update good state, return success
    5. If fail → revert, return failure

    Args:
        change_fn: Callable that applies config changes. None = skip (test only).
        test_fn: Callable that returns dict with "passed", "failed", "total" keys.
                 None = runs default test suite via run_suite().
        mgr: SnapshotManager instance.

    Returns:
        {
            "success": bool,
            "action": "passed" | "reverted" | "error",
            "snapshot_id": str,
            "test_result": {...} | None,
            "error": str | None,
        }
    """
    mgr = mgr or SnapshotManager()

    # Step 1: Create safety snapshot
    try:
        snap_id = mgr.create(label="pre-change snapshot")
    except Exception as exc:
        return {
            "success": False,
            "action": "error",
            "snapshot_id": None,
            "test_result": None,
            "error": f"failed to create snapshot: {exc}",
        }

    # Step 2: Apply change (if provided)
    if change_fn is not None:
        try:
            change_fn()
        except Exception as exc:
            # Change failed — revert to pre-change state
            mgr.restore(snap_id)
            return {
                "success": False,
                "action": "reverted",
                "snapshot_id": snap_id,
                "test_result": None,
                "error": f"change function failed: {exc}",
            }

    # Step 3: Run tests
    if test_fn is not None:
        try:
            test_result = test_fn()
        except Exception as exc:
            # Test runner crashed — revert
            mgr.restore(snap_id)
            return {
                "success": False,
                "action": "reverted",
                "snapshot_id": snap_id,
                "test_result": None,
                "error": f"test function failed: {exc}",
            }
    else:
        # Run the default test suite
        try:
            from needle_shell.tools.test_runner import run_suite
            test_result = run_suite()
        except Exception as exc:
            mgr.restore(snap_id)
            return {
                "success": False,
                "action": "reverted",
                "snapshot_id": snap_id,
                "test_result": None,
                "error": f"default test suite failed: {exc}",
            }

    # Step 4: Check results
    if test_result.get("failed", 0) == 0 and test_result.get("errors", 0) == 0:
        # Tests passed — update good state
        mgr.update_good(snap_id)
        return {
            "success": True,
            "action": "passed",
            "snapshot_id": snap_id,
            "test_result": test_result,
            "error": None,
        }
    else:
        # Tests failed — revert
        mgr.restore(snap_id)
        return {
            "success": False,
            "action": "reverted",
            "snapshot_id": snap_id,
            "test_result": test_result,
            "error": f"{test_result.get('failed', 0)} test(s) failed, "
                     f"{test_result.get('errors', 0)} error(s)",
        }


def list_snapshots(mgr: SnapshotManager | None = None) -> list[dict]:
    """List all available snapshots."""
    mgr = mgr or SnapshotManager()
    return mgr.list_snapshots()


def delete_snapshot(snap_id: str, mgr: SnapshotManager | None = None) -> dict:
    """Delete a specific snapshot."""
    mgr = mgr or SnapshotManager()
    try:
        mgr.delete(snap_id)
        return {"success": True, "deleted": snap_id}
    except ValueError as exc:
        return {"success": False, "error": str(exc)}
    except FileNotFoundError:
        return {"success": False, "error": f"snapshot {snap_id} not found"}


def format_status(result: dict) -> str:
    """Format status result as human-readable string."""
    lines = []
    lines.append(f"Current:  {result['current'] or '(none)'}")
    lines.append(f"Good:     {result['good'] or '(none)'}")
    lines.append(f"Changed:  {'YES' if result['changed'] else 'no'}")
    lines.append(f"Snapshots: {result['snapshot_count']}")
    return "\n".join(lines)


# ── CLI entry point ───────────────────────────────────────────────────

def main() -> None:
    import argparse

    parser = argparse.ArgumentParser(description="needle_shell revert tool")
    sub = parser.add_subparsers(dest="cmd")

    sub.add_parser("status", help="Check current state")
    sub.add_parser("revert", help="Revert to last known good state")
    sub.add_parser("snapshot", help="Create a safety snapshot")

    snap_p = sub.add_parser("delete", help="Delete a snapshot")
    snap_p.add_argument("snap_id", help="Snapshot ID to delete")

    sub.add_parser("list", help="List all snapshots")

    args = parser.parse_args()

    if args.cmd == "status":
        print(format_status(status()))

    elif args.cmd == "revert":
        result = revert()
        if result["success"]:
            print(f"Reverted to {result['restored']}")
        else:
            print(f"Revert failed: {result['error']}", file=sys.stderr)
            sys.exit(1)

    elif args.cmd == "snapshot":
        snap_id = create_safety_snapshot()
        print(f"Created snapshot: {snap_id}")

    elif args.cmd == "delete":
        result = delete_snapshot(args.snap_id)
        if result["success"]:
            print(f"Deleted {args.snap_id}")
        else:
            print(f"Error: {result['error']}", file=sys.stderr)
            sys.exit(1)

    elif args.cmd == "list":
        snaps = list_snapshots()
        if not snaps:
            print("No snapshots found.")
        for s in snaps:
            label = f" ({s['label']})" if s.get("label") else ""
            print(f"  {s['id']}  {s['timestamp']}{label}")

    else:
        parser.print_help()


if __name__ == "__main__":
    main()

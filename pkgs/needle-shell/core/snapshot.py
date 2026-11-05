"""Snapshot manager for needle_shell — tracks config + test suite state.

Snapshots are JSON archives stored in ~/.config/needle_shell/snapshots/.
Each snapshot captures the full content of keywords.yaml and custom_tests.yaml
at a point in time, plus a content hash for integrity.

Usage:
    from needle_shell.core.snapshot import SnapshotManager
    mgr = SnapshotManager()
    snap_id = mgr.create()           # snapshot current state
    mgr.update_good(snap_id)         # mark as last known good
    mgr.restore(snap_id)             # revert to snapshot
    good = mgr.get_good()            # get last known good snapshot
"""
from __future__ import annotations

import hashlib
import json
import shutil
from datetime import datetime, timezone
from pathlib import Path
from typing import Any

CONFIG_DIR = Path.home() / ".config" / "needle_shell"
SNAPSHOTS_DIR = CONFIG_DIR / "snapshots"
GOOD_STATE_FILE = SNAPSHOTS_DIR / "_good_state.json"
CURRENT_STATE_FILE = SNAPSHOTS_DIR / "_current.json"

# Files tracked by snapshots
TRACKED_FILES = [
    CONFIG_DIR / "keywords.yaml",
    CONFIG_DIR / "tests" / "custom_tests.yaml",
]


def _content_hash(data: dict[str, str]) -> str:
    """SHA-256 of sorted concatenation of all file contents."""
    combined = "|".join(
        f"{k}:{v}" for k, v in sorted(data.items())
    )
    return hashlib.sha256(combined.encode()).hexdigest()[:16]


class SnapshotManager:
    """Manages snapshots of config + test suite for revert/restore."""

    def __init__(self, base_dir: Path | None = None):
        self.base = base_dir or SNAPSHOTS_DIR
        self.base.mkdir(parents=True, exist_ok=True)
        self._good_file = self.base / "_good_state.json"
        self._current_file = self.base / "_current.json"

    # ── File I/O ──────────────────────────────────────────────────────

    def _read_tracked(self) -> dict[str, str]:
        """Read all tracked files, returning {relative_path: content}."""
        contents = {}
        for path in TRACKED_FILES:
            rel = str(path.relative_to(CONFIG_DIR))
            if path.exists():
                contents[rel] = path.read_text(encoding="utf-8")
            else:
                contents[rel] = ""
        return contents

    def _write_tracked(self, contents: dict[str, str]) -> None:
        """Write tracked files from {relative_path: content}."""
        for rel, content in contents.items():
            path = CONFIG_DIR / rel
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(content, encoding="utf-8")

    def _snapshot_path(self, snap_id: str) -> Path:
        return self.base / f"{snap_id}.json"

    def _load_snapshot(self, snap_id: str) -> dict[str, Any]:
        path = self._snapshot_path(snap_id)
        if not path.exists():
            raise FileNotFoundError(f"snapshot {snap_id} not found")
        return json.loads(path.read_text(encoding="utf-8"))

    def _save_snapshot(self, snap_id: str, data: dict[str, Any]) -> None:
        path = self._snapshot_path(snap_id)
        path.write_text(json.dumps(data, indent=2, default=str), encoding="utf-8")

    # ── Public API ────────────────────────────────────────────────────

    def create(self, label: str = "") -> str:
        """Create a snapshot of current config + test suite. Returns snap_id."""
        contents = self._read_tracked()
        h = _content_hash(contents)
        snap_id = f"snap_{h}"

        data = {
            "id": snap_id,
            "hash": h,
            "label": label,
            "timestamp": datetime.now(timezone.utc).isoformat(),
            "files": contents,
        }
        self._save_snapshot(snap_id, data)

        # Update current state pointer
        self._current_file.write_text(
            json.dumps({"id": snap_id, "hash": h}, indent=2),
            encoding="utf-8",
        )

        return snap_id

    def restore(self, snap_id: str) -> dict[str, str]:
        """Restore config + test suite from a snapshot. Returns restored files."""
        data = self._load_snapshot(snap_id)
        contents = data["files"]
        self._write_tracked(contents)

        # Update current state pointer
        self._current_file.write_text(
            json.dumps({"id": snap_id, "hash": data["hash"]}, indent=2),
            encoding="utf-8",
        )

        return contents

    def update_good(self, snap_id: str) -> None:
        """Mark a snapshot as the last known good state."""
        data = self._load_snapshot(snap_id)
        good_data = {
            "id": snap_id,
            "hash": data["hash"],
            "timestamp": data["timestamp"],
            "marked_good_at": datetime.now(timezone.utc).isoformat(),
        }
        self._good_file.write_text(
            json.dumps(good_data, indent=2), encoding="utf-8"
        )

    def get_good(self) -> str | None:
        """Return the snap_id of the last known good state, or None."""
        if not self._good_file.exists():
            return None
        try:
            data = json.loads(self._good_file.read_text(encoding="utf-8"))
            return data.get("id")
        except (json.JSONDecodeError, KeyError):
            return None

    def get_current(self) -> str | None:
        """Return the snap_id of the current state, or None."""
        if not self._current_file.exists():
            return None
        try:
            data = json.loads(self._current_file.read_text(encoding="utf-8"))
            return data.get("id")
        except (json.JSONDecodeError, KeyError):
            return None

    def has_changed(self) -> bool:
        """Check if current state differs from last known good state."""
        good_id = self.get_good()
        current_id = self.get_current()
        if good_id is None or current_id is None:
            return True
        if good_id == current_id:
            return False
        good_data = self._load_snapshot(good_id)
        current_data = self._load_snapshot(current_id)
        return good_data["hash"] != current_data["hash"]

    def list_snapshots(self) -> list[dict[str, str]]:
        """List all snapshots sorted by timestamp (newest first)."""
        snaps = []
        for path in sorted(self.base.glob("snap_*.json")):
            try:
                data = json.loads(path.read_text(encoding="utf-8"))
                snaps.append({
                    "id": data["id"],
                    "hash": data["hash"],
                    "label": data.get("label", ""),
                    "timestamp": data["timestamp"],
                })
            except (json.JSONDecodeError, KeyError):
                continue
        return sorted(snaps, key=lambda s: s["timestamp"], reverse=True)

    def delete(self, snap_id: str) -> bool:
        """Delete a snapshot. Cannot delete the good state snapshot."""
        good_id = self.get_good()
        if snap_id == good_id:
            raise ValueError("cannot delete the last known good snapshot")
        path = self._snapshot_path(snap_id)
        if path.exists():
            path.unlink()
            return True
        return False

    def garbage_collect(self, keep: int = 20) -> int:
        """Remove old snapshots, keeping at least `keep` plus the good state."""
        good_id = self.get_good()
        snaps = self.list_snapshots()
        if len(snaps) <= keep:
            return 0

        to_remove = snaps[keep:]
        removed = 0
        for snap in to_remove:
            if snap["id"] == good_id:
                continue
            path = self._snapshot_path(snap["id"])
            if path.exists():
                path.unlink()
                removed += 1
        return removed

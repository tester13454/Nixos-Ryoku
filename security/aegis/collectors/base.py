from __future__ import annotations

import json
from pathlib import Path
from typing import Any

from ..util import read_json, atomic_write


class Collector:
    name = "collector"

    def poll(self) -> list[dict[str, Any]]:
        raise NotImplementedError


class Tailer:
    """Reads appended lines from a file, persisting the byte offset."""

    def __init__(self, path: Path, state_path: Path) -> None:
        self.path = path
        self.state_path = state_path
        self.offset = self._load()
        self._partial = b""

    def _load(self) -> int:
        try:
            return int(read_json(self.state_path).get("offset", 0))
        except (OSError, ValueError, AttributeError):
            return 0

    def _save(self) -> None:
        atomic_write(
            self.state_path,
            json.dumps({"offset": self.offset, "path": str(self.path)}).encode("utf-8"),
        )

    def read_lines(self, limit: int = 5000) -> list[str]:
        if not self.path.exists():
            return []
        with self.path.open("rb") as handle:
            handle.seek(0, 2)
            size = handle.tell()
            if size < self.offset:
                self.offset = 0
            handle.seek(self.offset)
            data = handle.read(min(1 << 22, max(0, size - self.offset)))
            self.offset = handle.tell()
        self._save()
        data = self._partial + data
        self._partial = b""
        lines = data.split(b"\n")
        if lines and not data.endswith(b"\n"):
            self._partial = lines.pop()
        return [line.decode("utf-8", "replace") for line in lines[-limit:] if line]

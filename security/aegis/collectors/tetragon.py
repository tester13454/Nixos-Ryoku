from __future__ import annotations

import json
from pathlib import Path
from typing import Any

from ..config import Config
from ..events import make_event
from .base import Collector, Tailer


class TetragonCollector(Collector):
    name = "tetragon"

    def __init__(self, cfg: Config, state_dir: Path, salt: bytes | None) -> None:
        self.enabled = bool(cfg.get("enabled", False))
        path = Path(str(cfg.get("path", "/var/log/aegis/tetragon.json")))
        self.tailer = Tailer(path, state_dir / "tetragon-offset.json")
        self.salt = salt

    def poll(self) -> list[dict[str, Any]]:
        if not self.enabled:
            return []
        events: list[dict[str, Any]] = []
        for line in self.tailer.read_lines():
            try:
                obj = json.loads(line)
            except ValueError:
                continue
            event = self._parse(obj)
            if event is not None:
                events.append(event)
        return events

    def _parse(self, obj: dict[str, Any]) -> dict[str, Any] | None:
        if not isinstance(obj, dict):
            return None
        ts = obj.get("time") or None
        if "process_exec" in obj:
            body = obj["process_exec"] or {}
            process = body.get("process") or {}
            parent = process.get("parent") or {}
            return make_event(
                "process_exec",
                "tetragon",
                data={
                    "binary": process.get("binary"),
                    "arguments": process.get("arguments"),
                    "cwd": process.get("cwd"),
                    "parent_binary": parent.get("binary"),
                    "parent_pid": parent.get("pid"),
                    "pid": process.get("pid"),
                    "exec_id": process.get("exec_id"),
                    "policy": body.get("policy_name"),
                },
                actor={"uid": process.get("uid"), "user": process.get("auid")},
                subject={"pid": process.get("pid")},
                ts=ts,
                salt=self.salt,
            )
        if "process_exit" in obj:
            body = obj["process_exit"] or {}
            process = body.get("process") or {}
            return make_event(
                "process_exit",
                "tetragon",
                data={
                    "binary": process.get("binary"),
                    "pid": process.get("pid"),
                    "status": body.get("status"),
                },
                actor={"uid": process.get("uid")},
                ts=ts,
                salt=self.salt,
            )
        if "process_kprobe" in obj:
            body = obj["process_kprobe"] or {}
            process = body.get("process") or {}
            args = body.get("args") or []
            summary = []
            for arg in args[:8]:
                if isinstance(arg, dict):
                    for key in ("string_arg", "int_arg", "sock_arg", "file_arg"):
                        if key in arg:
                            summary.append({key: arg[key]})
                            break
            return make_event(
                "syscall",
                "tetragon",
                data={
                    "function": body.get("function_name"),
                    "policy": body.get("policy_name"),
                    "action": body.get("action"),
                    "args": summary,
                    "binary": process.get("binary"),
                    "pid": process.get("pid"),
                },
                actor={"uid": process.get("uid")},
                ts=ts,
                salt=self.salt,
            )
        if "process_connect" in obj or "process_socket" in obj:
            body = obj.get("process_connect") or obj.get("process_socket") or {}
            process = body.get("process") or {}
            return make_event(
                "net_connect",
                "tetragon",
                data={
                    "binary": process.get("binary"),
                    "pid": process.get("pid"),
                    "saddr": body.get("saddr"),
                    "daddr": body.get("daddr"),
                    "dport": body.get("dport"),
                    "protocol": body.get("protocol"),
                },
                actor={"uid": process.get("uid")},
                ts=ts,
                salt=self.salt,
            )
        return None

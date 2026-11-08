from __future__ import annotations

import re
from pathlib import Path
from typing import Any

from ..config import Config
from ..events import make_event
from ..util import atomic_write, read_json
from .base import Collector, Tailer

FIELD = re.compile(r'(\w+)=("([^"]*)"|\'([^\']*)\'|(\S+))')
EXEC_SYSCALLS = {"59", "322"}
WATCHED_TYPES = {
    "EXECVE",
    "SYSCALL",
    "USER_AUTH",
    "USER_ACCT",
    "USER_LOGIN",
    "USER_CMD",
    "USER_START",
    "USER_END",
    "USER_AVC",
    "AVC",
    "CONFIG_CHANGE",
    "MAC_POLICY_LOAD",
    "SERVICE_START",
    "SERVICE_STOP",
    "NETFILTER_CFG",
    "KERN_MODULE",
    "BPF",
    "LOGIN",
    "CRED_ACQ",
    "CRED_DISP",
    "ADD_USER",
    "DEL_USER",
    "GRP_MGMT",
    "CHGRP_ID",
    "CHUSER_ID",
}


MAX_PENDING = 4096


class AuditdCollector(Collector):
    name = "auditd"

    def __init__(self, cfg: Config, state_dir: Path, salt: bytes | None) -> None:
        self.enabled = bool(cfg.get("enabled", True))
        self.max_pending = int(cfg.get("max_pending", MAX_PENDING))
        path = Path(str(cfg.get("path", "/var/log/audit/audit.log")))
        self.tailer = Tailer(path, state_dir / "auditd-offset.json")
        self.salt = salt
        self._seen: dict[str, dict[str, Any]] = {}

    def _pending(self, audit_id: str) -> dict[str, Any]:
        existing = self._seen.get(audit_id)
        if existing is not None:
            return existing
        if len(self._seen) >= self.max_pending:
            for stale in list(self._seen)[: len(self._seen) - self.max_pending + 1]:
                self._seen.pop(stale, None)
        created: dict[str, Any] = {}
        self._seen[audit_id] = created
        return created

    def poll(self) -> list[dict[str, Any]]:
        if not self.enabled:
            return []
        events: list[dict[str, Any]] = []
        for line in self.tailer.read_lines():
            event = self._parse(line)
            if event is not None:
                events.append(event)
        return events

    def _parse(self, line: str) -> dict[str, Any] | None:
        match = re.search(r"type=(\w+)", line)
        if not match:
            return None
        record_type = match.group(1)
        if record_type not in WATCHED_TYPES:
            return None
        fields: dict[str, str] = {}
        for key, _raw, quoted, single, bare in FIELD.findall(line):
            fields[key] = quoted or single or bare
        audit_id = fields.get("msg", "")
        if not audit_id:
            return None
        merged = self._pending(audit_id)
        merged.update(fields)
        if record_type == "SYSCALL":
            return None
        kind = self._kind(record_type, merged)
        if kind is None:
            return None
        self._seen.pop(audit_id, None)
        actor: dict[str, Any] = {}
        for key in ("auid", "uid", "euid", "suid", "fsuid"):
            value = merged.get(key)
            if value not in (None, "", "unset", "4294967295"):
                actor[key] = value
        if merged.get("acct"):
            actor["user"] = merged["acct"]
        data = {
            "audit_type": record_type,
            "audit_id": audit_id,
            "success": merged.get("success"),
            "key": merged.get("key"),
            "exe": merged.get("exe"),
            "comm": merged.get("comm"),
            "path": merged.get("path") or merged.get("name"),
            "addr": merged.get("addr"),
            "terminal": merged.get("terminal"),
            "tty": merged.get("tty"),
            "syscall": merged.get("syscall"),
        }
        if record_type == "EXECVE":
            args = [
                merged[key]
                for key in sorted(merged)
                if re.fullmatch(r"a[0-9]+", key)
            ]
            data["argv"] = args
        for key in ("old", "new", "op", "res", "family", "saddr"):
            if key in merged:
                data[key] = merged[key]
        return make_event(
            kind,
            "auditd",
            data=data,
            actor=actor,
            labels={"key": merged.get("key", "")},
            salt=self.salt,
        )

    def _kind(self, record_type: str, fields: dict[str, str]) -> str | None:
        key = fields.get("key", "")
        if record_type == "EXECVE":
            return "process_exec"
        if record_type == "SYSCALL":
            if key:
                return "syscall"
            return None
        if record_type in {"USER_AUTH", "USER_LOGIN", "USER_ACCT", "LOGIN", "CRED_ACQ"}:
            return "auth"
        if record_type in {"ADD_USER", "DEL_USER", "GRP_MGMT", "CHGRP_ID", "CHUSER_ID"}:
            return "account"
        if record_type in {"CONFIG_CHANGE", "MAC_POLICY_LOAD", "SERVICE_START", "SERVICE_STOP", "NETFILTER_CFG", "KERN_MODULE", "BPF"}:
            return "config"
        if record_type in {"AVC", "USER_AVC"}:
            return "avc"
        if key:
            return "syscall"
        return None

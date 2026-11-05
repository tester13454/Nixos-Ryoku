from __future__ import annotations

import hashlib
import hmac
import json
import os
import stat
import subprocess
from pathlib import Path
from typing import Any

from ..config import Config
from ..events import make_event
from ..util import atomic_write, read_json
from .base import Collector

DEFAULT_PATHS = [
    "/etc/passwd",
    "/etc/group",
    "/etc/shadow",
    "/etc/sudoers",
    "/etc/ld.so.preload",
    "/etc/ssh/sshd_config",
    "/etc/nix/nix.conf",
    "/etc/aegis",
    "/etc/systemd/system",
    "/etc/cron.d",
    "/etc/crontab",
    "/var/spool/cron",
    "/root/.ssh/authorized_keys",
    "/etc/firefox/policies/policies.json",
    "/etc/chromium/policies/managed",
]

SECRET_PATHS = ("/etc/shadow", "/etc/secrets", "/etc/aegis", "/root/.ssh")


class IntegrityCollector(Collector):
    name = "integrity"

    def __init__(self, cfg: Config, state_dir: Path, salt: bytes | None) -> None:
        self.enabled = bool(cfg.get("enabled", True))
        self.interval = float(cfg.get("interval", 300))
        self.paths = [Path(p) for p in (cfg.get("paths") or DEFAULT_PATHS)]
        self.state_path = state_dir / "integrity-manifest.json"
        self.salt = salt
        self._last_run = 0.0
        self._max_files = int(cfg.get("max_files", 5000))
        self._max_bytes = int(cfg.get("max_bytes", 8 << 20))

    def poll(self) -> list[dict[str, Any]]:
        if not self.enabled:
            return []
        import time

        now = time.monotonic()
        if now - self._last_run < self.interval:
            return []
        self._last_run = now
        current = self._scan()
        previous = self._load()
        first_run = not previous
        events = self._diff(previous, current, first_run)
        atomic_write(self.state_path, json.dumps(current, sort_keys=True).encode("utf-8"))
        return events

    def _load(self) -> dict[str, dict[str, Any]]:
        try:
            data = read_json(self.state_path)
            return data if isinstance(data, dict) else {}
        except (OSError, ValueError):
            return {}

    def _hash(self, path: Path, digest_sensitive: bool) -> str | None:
        try:
            info = path.lstat()
        except OSError:
            return None
        if stat.S_ISLNK(info.st_mode):
            target = os.readlink(path)
            return "link:" + hashlib.sha256(target.encode()).hexdigest()
        if not stat.S_ISREG(info.st_mode):
            return None
        if info.st_size > self._max_bytes:
            return "size-mtime:%d:%d" % (info.st_size, int(info.st_mtime))
        try:
            data = path.read_bytes()
        except OSError:
            return None
        if digest_sensitive and self.salt:
            return "hmac:" + hmac.new(self.salt, data, hashlib.sha256).hexdigest()
        return "sha256:" + hashlib.sha256(data).hexdigest()

    def _is_sensitive(self, path: Path) -> bool:
        text = str(path)
        return any(text == p or text.startswith(p + "/") for p in SECRET_PATHS)

    def _scan(self) -> dict[str, dict[str, Any]]:
        result: dict[str, dict[str, Any]] = {}
        count = 0
        for root in self.paths:
            if not root.exists():
                continue
            candidates = [root]
            if root.is_dir():
                try:
                    candidates = sorted(root.rglob("*"))
                except OSError:
                    continue
            for path in candidates:
                if count >= self._max_files:
                    break
                if path.is_dir():
                    continue
                count += 1
                digest = self._hash(path, self._is_sensitive(path))
                if digest is None:
                    continue
                try:
                    info = path.lstat()
                except OSError:
                    continue
                result[str(path)] = {
                    "hash": digest,
                    "mode": oct(stat.S_IMODE(info.st_mode)),
                    "uid": info.st_uid,
                    "gid": info.st_gid,
                }
        result["__kernel_modules"] = {"hash": self._kernel_modules()}
        result["__bpf_programs"] = {"hash": self._bpf_programs()}
        return result

    def _diff(
        self,
        previous: dict[str, dict[str, Any]],
        current: dict[str, dict[str, Any]],
        first_run: bool,
    ) -> list[dict[str, Any]]:
        if first_run:
            return []
        events: list[dict[str, Any]] = []
        for path, meta in current.items():
            old = previous.get(path)
            if old is None:
                events.append(self._event(path, "new", meta))
            elif old.get("hash") != meta.get("hash") or old.get("mode") != meta.get("mode"):
                events.append(self._event(path, "changed", meta, old))
        for path in previous:
            if path not in current:
                events.append(self._event(path, "removed", {}))
        for path, meta in current.items():
            if path.startswith("/etc/systemd/system/") and meta.get("hash"):
                try:
                    info = Path(path).lstat()
                except OSError:
                    continue
                if not stat.S_ISLNK(info.st_mode):
                    events.append(
                        make_event(
                            "unmanaged_unit",
                            "integrity",
                            data={"path": path, "mode": meta.get("mode")},
                            labels={"severity": "critical"},
                            salt=self.salt,
                        )
                    )
        return events

    def _event(
        self,
        path: str,
        change: str,
        meta: dict[str, Any],
        old: dict[str, Any] | None = None,
    ) -> dict[str, Any]:
        data: dict[str, Any] = {
            "path": path,
            "change": change,
            "hash": meta.get("hash"),
            "mode": meta.get("mode"),
            "uid": meta.get("uid"),
            "gid": meta.get("gid"),
        }
        if old:
            data["old_hash"] = old.get("hash")
            data["old_mode"] = old.get("mode")
        labels = {"severity": "high"} if path in {
            "/etc/ld.so.preload",
            "/etc/shadow",
            "/etc/passwd",
            "/etc/sudoers",
        } else {}
        if path == "/etc/ld.so.preload" and change in {"new", "changed"}:
            labels["severity"] = "critical"
        return make_event(
            "integrity", "integrity", data=data, labels=labels, salt=self.salt
        )

    def _kernel_modules(self) -> str:
        try:
            data = Path("/proc/modules").read_text()
        except OSError:
            return ""
        names = sorted(line.split()[0] for line in data.splitlines() if line.strip())
        return hashlib.sha256("\n".join(names).encode()).hexdigest()

    def _bpf_programs(self) -> str:
        try:
            result = subprocess.run(
                ["bpftool", "prog", "list"],
                capture_output=True,
                text=True,
                timeout=10,
            )
        except (OSError, subprocess.SubprocessError):
            return ""
        if result.returncode != 0:
            return ""
        return hashlib.sha256(result.stdout.encode()).hexdigest()

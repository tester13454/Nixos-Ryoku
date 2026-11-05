from __future__ import annotations

import json
import os
import signal
import sys
import time
from pathlib import Path
from typing import Any

from .chain import ChainState, batch_body, sign_batch
from .collectors import (
    AppAuditCollector,
    AuditdCollector,
    IntegrityCollector,
    JournalCollector,
    PostgresAuditCollector,
    TetragonCollector,
)
from .config import Config
from .events import make_event
from .shipper import TransportError, build_transport
from .signing import Signer
from .util import atomic_write, backoff_seconds, boot_id, host_label


class Sensor:
    def __init__(self, cfg: Config) -> None:
        self.cfg = cfg
        self.state_dir = cfg.path("state_dir", "/var/lib/aegis")
        assert self.state_dir is not None
        self.state_dir.mkdir(parents=True, exist_ok=True)
        self.host = str(cfg.get("host") or host_label())
        self.boot = boot_id()
        self.batch_max = int(cfg.get("batch.max_events", 500))
        self.flush_seconds = float(cfg.get("batch.flush_seconds", 10))
        self.heartbeat_seconds = float(cfg.get("heartbeat_seconds", 30))
        self.spool_max = int(cfg.get("spool_max_files", 50000))
        self.salt = self._load_salt()
        self.signer = Signer.load(Path(str(cfg.get("key_file", self.state_dir / "sensor-ed25519.key"))))
        self.chain = ChainState.load(self.state_dir / "chain.json", self.boot)
        self.transport = build_transport(cfg.section("watcher"))
        self.spool = self.state_dir / "spool"
        self.spool.mkdir(parents=True, exist_ok=True)
        self.collectors = self._collectors()
        self.buffer: list[dict[str, Any]] = []
        self.last_flush = time.monotonic()
        self.last_send = 0.0
        self.failures = 0
        self.running = True

    def _load_salt(self) -> bytes | None:
        path = self.cfg.path("salt_file", self.state_dir / "redaction-salt")
        if path is None:
            return None
        if not path.exists():
            import secrets

            atomic_write(path, secrets.token_bytes(32), 0o600)
        return path.read_bytes()

    def _collectors(self) -> list:
        sources = self.cfg.section("sources")
        return [
            JournalCollector(sources.section("journald"), self.state_dir, self.salt),
            AuditdCollector(sources.section("auditd"), self.state_dir, self.salt),
            TetragonCollector(sources.section("tetragon"), self.state_dir, self.salt),
            IntegrityCollector(sources.section("integrity"), self.state_dir, self.salt),
            AppAuditCollector(sources.section("appaudit"), self.state_dir, self.salt),
            PostgresAuditCollector(sources.section("postgres"), self.state_dir, self.salt),
        ]

    def _boot_event(self, kind: str) -> dict[str, Any]:
        return make_event(
            kind,
            "sensor",
            data={
                "host": self.host,
                "boot_id": self.boot,
                "pid": os.getpid(),
                "version": _version(),
            },
            salt=self.salt,
        )

    def run(self) -> int:
        for signum in (signal.SIGTERM, signal.SIGINT):
            signal.signal(signum, self._stop)
        self.buffer.append(self._boot_event("sensor_start"))
        self.flush(force=True)
        while self.running:
            try:
                self._cycle()
            except Exception as error:  # never die on a collector bug
                print(f"aegis-sensor: cycle error: {error}", file=sys.stderr)
                time.sleep(2)
        self.buffer.append(self._boot_event("sensor_shutdown"))
        try:
            self.flush(force=True)
        except Exception:
            pass
        return 0

    def _stop(self, *_args: Any) -> None:
        self.running = False

    def _cycle(self) -> None:
        for collector in self.collectors:
            try:
                self.buffer.extend(collector.poll())
            except Exception as error:
                print(
                    f"aegis-sensor: {collector.name} collector failed: {error}",
                    file=sys.stderr,
                )
        now = time.monotonic()
        if self.buffer and (
            len(self.buffer) >= self.batch_max
            or now - self.last_flush >= self.flush_seconds
        ):
            self.flush()
        elif now - self.last_send >= self.heartbeat_seconds:
            self.buffer.append(self._boot_event("heartbeat"))
            self.flush(force=True)
        self.drain_spool()
        time.sleep(1.0)

    def flush(self, *, force: bool = False) -> None:
        if not self.buffer and not force:
            return
        events = self.buffer
        self.buffer = []
        self.chain.seq += 1
        body = batch_body(
            self.host, self.boot, self.chain.seq, self.chain.prev_hash, events
        )
        batch = sign_batch(body, self.signer)
        digest = str(batch["hash"])
        payload = json.dumps(batch, sort_keys=True).encode("utf-8")
        name = f"batch-{self.chain.seq:020d}.json"
        atomic_write(self.spool / name, payload, 0o600)
        self.chain.prev_hash = digest
        self.chain.save(self.state_dir / "chain.json")
        self.last_flush = time.monotonic()
        self.drain_spool()

    def _spool_files(self) -> list[Path]:
        return sorted(self.spool.glob("batch-*.json"))

    def drain_spool(self) -> None:
        files = self._spool_files()
        if len(files) > self.spool_max:
            print(
                f"aegis-sensor: spool full ({len(files)} batches); watcher unreachable",
                file=sys.stderr,
            )
            return
        for path in files:
            try:
                payload = path.read_bytes()
                status = self.transport.send(payload)
            except TransportError as error:
                self.failures += 1
                print(f"aegis-sensor: delivery failed: {error}", file=sys.stderr)
                time.sleep(backoff_seconds(self.failures))
                return
            if 200 <= status < 300:
                self.failures = 0
                self.last_send = time.monotonic()
                try:
                    path.unlink()
                except OSError:
                    pass
            else:
                self.failures += 1
                time.sleep(backoff_seconds(self.failures))
                return


def _version() -> str:
    from . import __version__

    return __version__


def main(argv: list[str] | None = None) -> int:
    argv = list(sys.argv[1:] if argv is None else argv)
    config_path = Path(argv[0]) if argv else Path("/etc/aegis/sensor.json")
    if not config_path.exists():
        print(f"aegis-sensor: config not found: {config_path}", file=sys.stderr)
        return 2
    cfg = Config.load(config_path)
    if "--print-pubkey" in argv:
        state_dir = cfg.path("state_dir", "/var/lib/aegis")
        assert state_dir is not None
        signer = Signer.load(
            Path(str(cfg.get("key_file", state_dir / "sensor-ed25519.key")))
        )
        print(signer.public_key_b64())
        return 0
    return Sensor(cfg).run()


if __name__ == "__main__":
    raise SystemExit(main())

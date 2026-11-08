from __future__ import annotations

import json
import os
import signal
import sys
import threading
import time
from pathlib import Path
from typing import Any

from .actuator import ContainmentRequester
from .alerts import Alerter, Alert, assessment_alert
from .anomaly import AnomalyEngine
from .checkpoint import CheckpointManager
from .config import Config
from .ingest import IngestServer
from .relaynode import RelayForwarder
from .risk import Assessment, RiskEngine
from .rules import RuleEngine
from .signing import FileMultiVerifier, Signer
from .store import ChainViolation, Store
from .ueba import UebaEngine


class Watcher:
    def __init__(self, cfg: Config) -> None:
        self.cfg = cfg
        self.state_dir = cfg.path("state_dir", "/var/lib/aegis")
        assert self.state_dir is not None
        self.state_dir.mkdir(parents=True, exist_ok=True)
        self.host = str(cfg.get("watcher_id") or os.uname().nodename)
        self.store = Store(self.state_dir / "aegis.db")
        self.signer = Signer.load(
            Path(str(cfg.get("key_file", self.state_dir / "watcher-ed25519.key")))
        )
        rules_dir = cfg.path("rules_dir", Path("/etc/aegis/rules"))
        self.rules = RuleEngine.load(rules_dir) if rules_dir else RuleEngine([])
        self.anomaly = AnomalyEngine()
        self.ueba = UebaEngine()
        self._load_baseline()
        self.risk = RiskEngine()
        self.alerter = Alerter(cfg.section("alerts"), self.store, self.state_dir / "alerts.jsonl")
        self.containment = ContainmentRequester(cfg.section("containment"), self.store)
        self.checkpoints = CheckpointManager(
            self.signer, self.state_dir, self.host, float(cfg.get("checkpoint_seconds", 900))
        )
        self.error_alerts = float(cfg.get("error_window_seconds", 3600))
        self.silence_seconds = float(cfg.get("silence_seconds", 120))
        self.hosts = set(cfg.get("hosts", []) or [])
        keys = [str(k) for k in (cfg.get("allowed_pubkeys", []) or [])]
        # Fail closed: with no allow-listed keys the watcher rejects every
        # batch rather than trusting a self-signed one. A file lets a local
        # sensor bootstrap without a rebuild.
        self.verifier = FileMultiVerifier(keys, cfg.path("allowed_pubkeys_file"))
        if not keys and cfg.path("allowed_pubkeys_file") is None:
            sys.stderr.write("aegis-watcher: no allowed_pubkeys configured; rejecting all batches\n")
        forwarder = None
        relay_cfg = cfg.section("relay")
        if relay_cfg.get("enabled"):
            forwarder = RelayForwarder(relay_cfg)
        bind = cfg.section("bind")
        self.server = IngestServer(
            str(bind.get("host", "127.0.0.1")),
            int(bind.get("port", 8787)),
            self.on_batch,
            self.verifier,
            forwarder,
            bind.get("tls"),
        )
        self.running = True
        self._lock = threading.Lock()
        self._last_seen: dict[str, float] = {}

    def _load_baseline(self) -> None:
        path = self.state_dir / "baseline.json"
        if not path.exists():
            return
        try:
            data = json.loads(path.read_text(encoding="utf-8"))
        except (OSError, ValueError):
            return
        now = time.monotonic()
        try:
            self.anomaly.import_state(data.get("anomaly") or {}, now)
            self.ueba.import_state(data.get("ueba") or {}, now)
        except Exception as error:
            sys.stderr.write(f"aegis-watcher: baseline import failed: {error}\n")

    def on_batch(self, batch: dict[str, Any]) -> None:
        host = str(batch.get("host", "?"))
        self.hosts.add(host)
        events = batch.get("events") or []
        try:
            self.store.append_batch(batch, events)
        except ChainViolation as violation:
            self._emit(
                Alert(
                    host=host,
                    severity="critical",
                    title=f"Aegis chain violation on {host}",
                    body=str(violation),
                    rule="chain_violation",
                    entity=f"host:{host}",
                    detail={"violation": str(violation)},
                )
            )
            return
        self._last_seen[host] = time.monotonic()
        for event in events:
            self._process_event(event)

    def _process_event(self, event: dict[str, Any]) -> None:
        host = str(event.get("host") or "?")
        now = time.monotonic()
        labels = event.get("labels") or {}
        try:
            hits = self.rules.evaluate(event)
        except Exception:
            hits = []
        rule_hits = [(rule, self.rules.entity(event, rule)) for rule in hits]
        anomalies = self.anomaly.observe(event, now)
        findings = self.ueba.observe(event, now)
        self.ueba.prune(now)
        if not (rule_hits or anomalies or findings or labels.get("honeytoken")):
            return
        with self._lock:
            assessment = self.risk.score(
                host, now, rule_hits, anomalies, findings, labels
            )
        self._dispatch(assessment, event)

    def _dispatch(self, assessment: Assessment, event: dict[str, Any]) -> None:
        alert = assessment_alert(assessment)
        alert.detail["kind"] = event.get("kind")
        self._emit(alert)
        self.containment.request(assessment)

    def _emit(self, alert: Alert) -> None:
        try:
            self.alerter.emit(alert)
        except Exception as error:
            sys.stderr.write(f"aegis-watcher: alert dispatch failed: {error}\n")

    def _silence_monitor(self) -> None:
        while self.running:
            time.sleep(5)
            now = time.monotonic()
            for host in list(self.hosts):
                last = self._last_seen.get(host)
                if last is None:
                    continue
                if now - last >= self.silence_seconds:
                    with self._lock:
                        assessment = self.risk.register_silence(host, now)
                    self._emit(assessment_alert(assessment))
                    self._last_seen[host] = now

    def _checkpoint_loop(self) -> None:
        while self.running:
            time.sleep(30)
            if not self.checkpoints.due():
                continue
            for host in list(self.hosts):
                tip = self.store.chain_tip(host)
                last_batch = {
                    "hash": tip["hash"] if tip else "",
                    "seq": tip["seq"] if tip else 0,
                }
                risk_now = self.risk._decayed(host, time.monotonic())
                assessment = Assessment(
                    host=host,
                    risk=int(risk_now),
                    tier="none",
                    reasons=[],
                    signals=[],
                )
                try:
                    self.checkpoints.checkpoint(
                        host,
                        str(tip["boot_id"]) if tip else "",
                        last_batch,
                        self.store.last_event_ts(host),
                        assessment,
                    )
                except Exception as error:
                    sys.stderr.write(f"aegis-watcher: checkpoint failed: {error}\n")

    def run(self) -> int:
        for signum in (signal.SIGTERM, signal.SIGINT):
            signal.signal(signum, self._stop)
        sys.stderr.write(f"aegis-watcher: starting on {self.host}\n")
        threading.Thread(target=self._silence_monitor, daemon=True).start()
        threading.Thread(target=self._checkpoint_loop, daemon=True).start()
        self.server.start()
        while self.running:
            time.sleep(1)
        self.server.stop()
        self.store.close()
        return 0

    def _stop(self, *_args: Any) -> None:
        self.running = False


def main(argv: list[str] | None = None) -> int:
    argv = list(sys.argv[1:] if argv is None else argv)
    config_path = Path(argv[0]) if argv else Path("/etc/aegis/watcher.json")
    if not config_path.exists():
        print(f"aegis-watcher: config not found: {config_path}", file=sys.stderr)
        return 2
    return Watcher(Config.load(config_path)).run()


if __name__ == "__main__":
    raise SystemExit(main())

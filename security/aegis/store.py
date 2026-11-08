from __future__ import annotations

import json
import sqlite3
import threading
from pathlib import Path
from typing import Any

from .util import now_iso

SCHEMA = """
PRAGMA journal_mode=WAL;
PRAGMA synchronous=NORMAL;

CREATE TABLE IF NOT EXISTS batches (
    id          INTEGER PRIMARY KEY,
    host        TEXT NOT NULL,
    boot_id     TEXT NOT NULL,
    seq         INTEGER NOT NULL,
    hash        TEXT NOT NULL UNIQUE,
    prev_hash   TEXT NOT NULL,
    ts          TEXT NOT NULL,
    sig         TEXT NOT NULL,
    pubkey      TEXT NOT NULL,
    event_count INTEGER NOT NULL,
    received_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS events (
    id           INTEGER PRIMARY KEY,
    batch_id     INTEGER NOT NULL REFERENCES batches(id),
    host         TEXT NOT NULL,
    ts           TEXT NOT NULL,
    kind         TEXT NOT NULL,
    source       TEXT NOT NULL,
    actor_json   TEXT NOT NULL,
    subject_json TEXT NOT NULL,
    data_json    TEXT NOT NULL,
    labels_json  TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS alerts (
    id         INTEGER PRIMARY KEY,
    ts         TEXT NOT NULL,
    host       TEXT NOT NULL,
    severity   TEXT NOT NULL,
    rule       TEXT NOT NULL,
    entity     TEXT NOT NULL,
    title      TEXT NOT NULL,
    detail_json TEXT NOT NULL,
    dedup_key  TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS verdicts (
    id          INTEGER PRIMARY KEY,
    ts          TEXT NOT NULL,
    host        TEXT NOT NULL,
    verdict     TEXT NOT NULL,
    risk        INTEGER NOT NULL,
    reasons_json TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS chain_state (
    host      TEXT PRIMARY KEY,
    boot_id   TEXT NOT NULL,
    seq       INTEGER NOT NULL,
    hash      TEXT NOT NULL,
    updated   TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS events_host_kind ON events(host, kind, ts);
CREATE INDEX IF NOT EXISTS events_ts ON events(ts);
CREATE INDEX IF NOT EXISTS alerts_dedup ON alerts(dedup_key, ts);

CREATE TRIGGER IF NOT EXISTS batches_immutable
BEFORE UPDATE ON batches BEGIN SELECT RAISE(ABORT, 'append-only'); END;
CREATE TRIGGER IF NOT EXISTS batches_immutable_del
BEFORE DELETE ON batches BEGIN SELECT RAISE(ABORT, 'append-only'); END;
CREATE TRIGGER IF NOT EXISTS events_immutable
BEFORE UPDATE ON events BEGIN SELECT RAISE(ABORT, 'append-only'); END;
CREATE TRIGGER IF NOT EXISTS events_immutable_del
BEFORE DELETE ON events BEGIN SELECT RAISE(ABORT, 'append-only'); END;
CREATE TRIGGER IF NOT EXISTS alerts_immutable_del
BEFORE DELETE ON alerts BEGIN SELECT RAISE(ABORT, 'append-only'); END;
"""


class ChainViolation(Exception):
    pass


class Store:
    def __init__(self, path: Path) -> None:
        path.parent.mkdir(parents=True, exist_ok=True)
        self.path = path
        self._lock = threading.Lock()
        self._conn = sqlite3.connect(str(path), check_same_thread=False)
        self._conn.row_factory = sqlite3.Row
        self._conn.executescript(SCHEMA)
        self._conn.commit()

    def close(self) -> None:
        with self._lock:
            self._conn.close()

    def chain_tip(self, host: str) -> sqlite3.Row | None:
        with self._lock:
            return self._conn.execute(
                "SELECT * FROM chain_state WHERE host = ?", (host,)
            ).fetchone()

    def append_batch(
        self, batch: dict[str, Any], events: list[dict[str, Any]]
    ) -> int:
        host = str(batch["host"])
        boot = str(batch["boot_id"])
        seq = int(batch["seq"])
        digest = str(batch["hash"])
        prev = str(batch["prev_hash"])
        with self._lock:
            tip = self._conn.execute(
                "SELECT * FROM chain_state WHERE host = ?", (host,)
            ).fetchone()
            if tip is not None:
                same_boot = tip["boot_id"] == boot
                if same_boot:
                    if seq != int(tip["seq"]) + 1:
                        raise ChainViolation(
                            f"sequence gap: expected {int(tip['seq']) + 1}, got {seq}"
                        )
                    if prev != tip["hash"]:
                        raise ChainViolation("prev_hash does not match the chain tip")
                else:
                    if seq != 1 or prev != "":
                        raise ChainViolation("a new boot must restart the chain at seq 1")
            else:
                if seq != 1:
                    raise ChainViolation("the first batch must have seq 1")
            cursor = self._conn.execute(
                "INSERT INTO batches (host, boot_id, seq, hash, prev_hash, ts, sig, "
                "pubkey, event_count, received_at) VALUES (?,?,?,?,?,?,?,?,?,?)",
                (
                    host,
                    boot,
                    seq,
                    digest,
                    prev,
                    str(batch["ts"]),
                    str(batch["sig"]),
                    str(batch.get("pubkey", "")),
                    len(events),
                    now_iso(),
                ),
            )
            batch_id = int(cursor.lastrowid)
            for event in events:
                self._conn.execute(
                    "INSERT INTO events (batch_id, host, ts, kind, source, actor_json, "
                    "subject_json, data_json, labels_json) VALUES (?,?,?,?,?,?,?,?,?)",
                    (
                        batch_id,
                        host,
                        str(event.get("ts", "")),
                        str(event.get("kind", "")),
                        str(event.get("source", "")),
                        json.dumps(event.get("actor", {}), sort_keys=True),
                        json.dumps(event.get("subject", {}), sort_keys=True),
                        json.dumps(event.get("data", {}), sort_keys=True),
                        json.dumps(event.get("labels", {}), sort_keys=True),
                    ),
                )
            self._conn.execute(
                "INSERT INTO chain_state (host, boot_id, seq, hash, updated) "
                "VALUES (?,?,?,?,?) ON CONFLICT(host) DO UPDATE SET "
                "boot_id=excluded.boot_id, seq=excluded.seq, hash=excluded.hash, "
                "updated=excluded.updated",
                (host, boot, seq, digest, now_iso()),
            )
            self._conn.commit()
        return batch_id

    def last_event_ts(self, host: str) -> str | None:
        with self._lock:
            row = self._conn.execute(
                "SELECT max(ts) AS ts FROM events WHERE host = ?", (host,)
            ).fetchone()
        return row["ts"] if row and row["ts"] else None

    def recent_events(self, host: str, limit: int = 5000) -> list[dict[str, Any]]:
        with self._lock:
            rows = self._conn.execute(
                "SELECT * FROM events WHERE host = ? ORDER BY id DESC LIMIT ?",
                (host, limit),
            ).fetchall()
        out = []
        for row in reversed(rows):
            out.append(
                {
                    "id": row["id"],
                    "batch_id": row["batch_id"],
                    "host": row["host"],
                    "ts": row["ts"],
                    "kind": row["kind"],
                    "source": row["source"],
                    "actor": json.loads(row["actor_json"]),
                    "subject": json.loads(row["subject_json"]),
                    "data": json.loads(row["data_json"]),
                    "labels": json.loads(row["labels_json"]),
                }
            )
        return out

    def recent_alerts(self, limit: int = 200) -> list[dict[str, Any]]:
        with self._lock:
            rows = self._conn.execute(
                "SELECT * FROM alerts ORDER BY id DESC LIMIT ?", (limit,)
            ).fetchall()
        return [dict(row) for row in rows]

    def append_alert(
        self,
        host: str,
        severity: str,
        rule: str,
        entity: str,
        title: str,
        detail: dict[str, Any],
        dedup_key: str,
    ) -> int:
        with self._lock:
            cursor = self._conn.execute(
                "INSERT INTO alerts (ts, host, severity, rule, entity, title, "
                "detail_json, dedup_key) VALUES (?,?,?,?,?,?,?,?)",
                (
                    now_iso(),
                    host,
                    severity,
                    rule,
                    entity,
                    title,
                    json.dumps(detail, sort_keys=True),
                    dedup_key,
                ),
            )
            self._conn.commit()
            return int(cursor.lastrowid)

    def alert_seen(self, dedup_key: str, since_iso: str) -> bool:
        with self._lock:
            row = self._conn.execute(
                "SELECT 1 FROM alerts WHERE dedup_key = ? AND ts >= ? LIMIT 1",
                (dedup_key, since_iso),
            ).fetchone()
        return row is not None

    def append_verdict(self, host: str, verdict: str, risk: int, reasons: list[str]) -> None:
        with self._lock:
            self._conn.execute(
                "INSERT INTO verdicts (ts, host, verdict, risk, reasons_json) "
                "VALUES (?,?,?,?,?)",
                (now_iso(), host, verdict, risk, json.dumps(reasons)),
            )
            self._conn.commit()

from __future__ import annotations

import json
import sqlite3
import sys
from pathlib import Path
from typing import Any

from .anomaly import AnomalyEngine
from .ueba import UebaEngine
from .util import atomic_write, parse_iso


def load_events(db_path: Path, limit: int = 200000) -> list[dict[str, Any]]:
    connection = sqlite3.connect(f"file:{db_path}?mode=ro", uri=True)
    connection.row_factory = sqlite3.Row
    try:
        rows = connection.execute(
            "SELECT * FROM events ORDER BY id ASC LIMIT ?", (limit,)
        ).fetchall()
    finally:
        connection.close()
    events: list[dict[str, Any]] = []
    for row in rows:
        events.append(
            {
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
    return events


def _clock(event: dict[str, Any], fallback: float) -> float:
    ts = str(event.get("ts", ""))
    if not ts:
        return fallback
    try:
        return parse_iso(ts).timestamp()
    except ValueError:
        return fallback


def train(
    db_path: Path, out_path: Path, limit: int = 200000
) -> dict[str, Any]:
    events = load_events(db_path, limit)
    anomaly = AnomalyEngine()
    ueba = UebaEngine()
    tick = 0.0
    last_real: float | None = None
    for event in events:
        clock = _clock(event, tick)
        if last_real is not None and clock < last_real:
            clock = last_real
        last_real = clock
        tick += 1.0
        anomaly.observe(event, clock)
        ueba.observe(event, clock)
    state = {
        "version": 1,
        "events": len(events),
        "anomaly": anomaly.export_state(),
        "ueba": ueba.export_state(),
    }
    atomic_write(out_path, json.dumps(state, sort_keys=True).encode())
    return {
        "events": len(events),
        "entities": len(ueba.profiles),
        "exec_edges": len(anomaly.edges),
        "destinations": len(anomaly.destinations),
    }


def main(argv: list[str] | None = None) -> int:
    argv = list(sys.argv[1:] if argv is None else argv)
    db_path = Path(argv[0]) if argv else Path("/var/lib/aegis/aegis.db")
    out_path = Path(argv[1]) if len(argv) > 1 else Path("/var/lib/aegis/baseline.json")
    if not db_path.exists():
        print(f"aegis-train: database not found: {db_path}", file=sys.stderr)
        return 2
    summary = train(db_path, out_path)
    print(json.dumps(summary, sort_keys=True))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

from __future__ import annotations

import json
import time
from dataclasses import dataclass
from pathlib import Path
from typing import Any

from .chain import checkpoint_body, sign_checkpoint
from .risk import Assessment
from .signing import Signer
from .util import atomic_append, atomic_write

CHECKPOINT_INTERVAL = 900.0


@dataclass
class CheckpointState:
    seq: int = 0
    last_ts: float = 0.0

    @classmethod
    def load(cls, path: Path) -> "CheckpointState":
        try:
            data = json.loads(path.read_text(encoding="utf-8"))
            return cls(seq=int(data.get("seq", 0)), last_ts=float(data.get("last_ts", 0.0)))
        except (OSError, ValueError):
            return cls()

    def save(self, path: Path) -> None:
        atomic_write(
            path,
            json.dumps({"seq": self.seq, "last_ts": self.last_ts}, sort_keys=True).encode(),
        )


class CheckpointManager:
    def __init__(
        self,
        signer: Signer,
        state_dir: Path,
        watcher_id: str,
        interval: float = CHECKPOINT_INTERVAL,
    ) -> None:
        self.signer = signer
        self.watcher_id = watcher_id
        self.interval = interval
        self.state_path = state_dir / "checkpoint.json"
        self.log_path = state_dir / "checkpoints.jsonl"
        self.state = CheckpointState.load(self.state_path)
        self.last: dict[str, Any] | None = None

    def due(self) -> bool:
        if self.state.last_ts == 0.0:
            return True
        return (time.monotonic() - self.state.last_ts) >= self.interval

    def checkpoint(
        self,
        host: str,
        boot: str,
        last_batch: dict[str, Any] | None,
        sensor_last_seen: str | None,
        assessment: Assessment,
    ) -> dict[str, Any]:
        self.state.seq += 1
        body = checkpoint_body(
            host=host,
            boot=boot,
            watcher_id=self.watcher_id,
            seq=self.state.seq,
            last_batch_hash=str((last_batch or {}).get("hash", "")),
            last_batch_seq=int((last_batch or {}).get("seq", 0)),
            sensor_last_seen=sensor_last_seen,
            verdict=assessment.tier,
            risk=assessment.risk,
            reasons=assessment.reasons,
        )
        checkpoint = sign_checkpoint(body, self.signer)
        atomic_append(self.log_path, json.dumps(checkpoint, sort_keys=True).encode() + b"\n")
        self.state.last_ts = time.monotonic()
        self.state.save(self.state_path)
        self.last = checkpoint
        return checkpoint

    def verify_chain(self, batches: list[dict[str, Any]]) -> list[str]:
        problems: list[str] = []
        expected_prev = ""
        expected_seq = 0
        boot = None
        for batch in batches:
            if batch.get("boot_id") != boot:
                boot = batch.get("boot_id")
                expected_seq = 0
                expected_prev = ""
            if int(batch.get("seq", 0)) != expected_seq + 1:
                problems.append(
                    f"seq jump at {batch.get('host')}: got {batch.get('seq')} "
                    f"expected {expected_seq + 1}"
                )
            if str(batch.get("prev_hash", "")) != expected_prev:
                problems.append(
                    f"prev_hash mismatch at {batch.get('host')} seq {batch.get('seq')}"
                )
            expected_prev = str(batch.get("hash", ""))
            expected_seq = int(batch.get("seq", 0))
        return problems

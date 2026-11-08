from __future__ import annotations

from dataclasses import dataclass
from pathlib import Path
from typing import Any

from . import SCHEMA_BATCH, SCHEMA_CHECKPOINT
from .signing import Signer, Verifier
from .util import atomic_write, canonical, now_iso, read_json, sha256_hex


class ChainError(Exception):
    pass


@dataclass
class ChainState:
    seq: int
    prev_hash: str
    boot_id: str

    @classmethod
    def load(cls, path: Path, boot: str) -> "ChainState":
        if not path.exists():
            return cls(seq=0, prev_hash="", boot_id=boot)
        try:
            raw = read_json(path)
        except (OSError, ValueError) as error:
            raise ChainError(f"unreadable chain state {path}: {error}") from error
        if raw.get("boot_id") != boot:
            return cls(seq=0, prev_hash="", boot_id=boot)
        return cls(
            seq=int(raw.get("seq", 0)),
            prev_hash=str(raw.get("prev_hash", "")),
            boot_id=boot,
        )

    def save(self, path: Path) -> None:
        import json

        atomic_write(
            path,
            json.dumps(
                {"seq": self.seq, "prev_hash": self.prev_hash, "boot_id": self.boot_id},
                sort_keys=True,
            ).encode("utf-8"),
        )


def batch_body(
    host: str,
    boot: str,
    seq: int,
    prev_hash: str,
    events: list[dict[str, Any]],
    ts: str | None = None,
) -> dict[str, Any]:
    return {
        "schema": SCHEMA_BATCH,
        "host": host,
        "boot_id": boot,
        "seq": seq,
        "ts": ts or now_iso(),
        "prev_hash": prev_hash,
        "events": events,
    }


def sign_batch(body: dict[str, Any], signer: Signer) -> dict[str, Any]:
    digest = sha256_hex(canonical(body))
    batch = dict(body)
    batch["hash"] = digest
    batch["sig"] = signer.sign(bytes.fromhex(digest))
    batch["pubkey"] = signer.public_key_b64()
    return batch


def verify_batch(batch: dict[str, Any], verifier: Verifier | None = None) -> str:
    if batch.get("schema") != SCHEMA_BATCH:
        raise ChainError("unexpected batch schema")
    digest = batch.get("hash")
    sig = batch.get("sig")
    if not isinstance(digest, str) or not isinstance(sig, str):
        raise ChainError("batch is unsigned")
    body = {
        key: batch[key]
        for key in ("schema", "host", "boot_id", "seq", "ts", "prev_hash", "events")
    }
    actual = sha256_hex(canonical(body))
    if actual != digest:
        raise ChainError("batch hash mismatch")
    if verifier is not None and not verifier.verify(bytes.fromhex(digest), sig):
        raise ChainError("batch signature rejected")
    if verifier is None and isinstance(batch.get("pubkey"), str):
        if not Verifier(batch["pubkey"]).verify(bytes.fromhex(digest), sig):
            raise ChainError("batch signature rejected")
    return digest


def checkpoint_body(
    host: str,
    boot: str,
    watcher_id: str,
    seq: int,
    last_batch_hash: str,
    last_batch_seq: int,
    sensor_last_seen: str | None,
    verdict: str,
    risk: int,
    reasons: list[str],
) -> dict[str, Any]:
    return {
        "schema": SCHEMA_CHECKPOINT,
        "host": host,
        "boot_id": boot,
        "watcher_id": watcher_id,
        "seq": seq,
        "ts": now_iso(),
        "last_batch_hash": last_batch_hash,
        "last_batch_seq": last_batch_seq,
        "sensor_last_seen": sensor_last_seen,
        "verdict": verdict,
        "risk": risk,
        "reasons": reasons[:32],
    }


def sign_checkpoint(body: dict[str, Any], signer: Signer) -> dict[str, Any]:
    digest = sha256_hex(canonical(body))
    signed = dict(body)
    signed["hash"] = digest
    signed["sig"] = signer.sign(bytes.fromhex(digest))
    signed["pubkey"] = signer.public_key_b64()
    return signed

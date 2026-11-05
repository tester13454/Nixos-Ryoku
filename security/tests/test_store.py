from __future__ import annotations

from pathlib import Path

import pytest

from aegis.chain import batch_body, sign_batch
from aegis.signing import Signer
from aegis.store import ChainViolation, Store


@pytest.fixture()
def store(tmp_path: Path) -> Store:
    return Store(tmp_path / "aegis.db")


@pytest.fixture()
def signer(tmp_path: Path) -> Signer:
    return Signer.load(tmp_path / "key")


def _batch(signer: Signer, seq: int, prev: str, events: list[dict]) -> dict:
    return sign_batch(batch_body("dramatis", "boot-1", seq, prev, events), signer)


def test_append_and_tip(store: Store, signer: Signer) -> None:
    first = _batch(signer, 1, "", [{"kind": "a"}])
    store.append_batch(first, first["events"])
    tip = store.chain_tip("dramatis")
    assert tip["seq"] == 1 and tip["hash"] == first["hash"]

    second = _batch(signer, 2, first["hash"], [{"kind": "b"}])
    store.append_batch(second, second["events"])
    assert store.chain_tip("dramatis")["seq"] == 2


def test_sequence_gap_rejected(store: Store, signer: Signer) -> None:
    store.append_batch(*_pair(_batch(signer, 1, "", [])))
    with pytest.raises(ChainViolation):
        store.append_batch(*_pair(_batch(signer, 3, "x", [])))


def test_prev_hash_mismatch_rejected(store: Store, signer: Signer) -> None:
    store.append_batch(*_pair(_batch(signer, 1, "", [])))
    with pytest.raises(ChainViolation):
        store.append_batch(*_pair(_batch(signer, 2, "deadbeef", [])))


def test_first_batch_must_be_seq_one(store: Store, signer: Signer) -> None:
    with pytest.raises(ChainViolation):
        store.append_batch(*_pair(_batch(signer, 4, "", [])))


def test_reboot_resets_chain(store: Store, signer: Signer) -> None:
    store.append_batch(*_pair(_batch(signer, 1, "", [])))
    reboot = sign_batch(batch_body("dramatis", "boot-2", 1, "", []), signer)
    store.append_batch(reboot, reboot["events"])
    assert store.chain_tip("dramatis")["boot_id"] == "boot-2"


def test_events_are_immutable(store: Store, signer: Signer) -> None:
    store.append_batch(*_pair(_batch(signer, 1, "", [{"kind": "a"}])))
    with pytest.raises(Exception):
        store._conn.execute("UPDATE events SET kind = 'x'")  # type: ignore[attr-defined]


def _pair(batch: dict) -> tuple[dict, list]:
    return batch, batch["events"]

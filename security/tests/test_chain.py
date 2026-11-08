from __future__ import annotations

import json
from pathlib import Path

import pytest

from aegis.chain import (
    ChainError,
    ChainState,
    batch_body,
    sign_batch,
    verify_batch,
)
from aegis.signing import FileMultiVerifier, MultiVerifier, Signer, Verifier


@pytest.fixture()
def signer(tmp_path: Path) -> Signer:
    return Signer.load(tmp_path / "key")


def test_batch_sign_and_verify(signer: Signer) -> None:
    body = batch_body("dramatis", "boot-1", 1, "", [{"kind": "x"}])
    batch = sign_batch(body, signer)
    assert verify_batch(batch, Verifier(signer.public_key_b64())) == batch["hash"]


def test_batch_tamper_detected(signer: Signer) -> None:
    batch = sign_batch(batch_body("h", "b", 1, "", []), signer)
    batch["events"] = [{"kind": "injected"}]
    with pytest.raises(ChainError):
        verify_batch(batch)


def test_batch_unsigned_rejected(signer: Signer) -> None:
    body = batch_body("h", "b", 1, "", [])
    with pytest.raises(ChainError):
        verify_batch(body)


def test_unknown_signer_rejected(tmp_path: Path, signer: Signer) -> None:
    other = Signer.load(tmp_path / "other")
    batch = sign_batch(batch_body("h", "b", 1, "", []), other)
    with pytest.raises(ChainError):
        verify_batch(batch, Verifier(signer.public_key_b64()))


def test_multi_verifier_allowlist(tmp_path: Path, signer: Signer) -> None:
    other = Signer.load(tmp_path / "other")
    verifier = MultiVerifier([signer.public_key_b64()])
    good = sign_batch(batch_body("h", "b", 1, "", []), signer)
    bad = sign_batch(batch_body("h", "b", 1, "", []), other)
    assert verifier.verify(bytes.fromhex(good["hash"]), good["sig"])
    assert not verifier.verify(bytes.fromhex(bad["hash"]), bad["sig"])
    assert verify_batch(good, verifier)
    with pytest.raises(ChainError):
        verify_batch(bad, verifier)


def test_chain_state_boot_rollover(tmp_path: Path) -> None:
    path = tmp_path / "chain.json"
    state = ChainState.load(path, "boot-a")
    state.seq = 5
    state.prev_hash = "abc"
    state.save(path)
    reloaded = ChainState.load(path, "boot-a")
    assert reloaded.seq == 5 and reloaded.prev_hash == "abc"
    rebooted = ChainState.load(path, "boot-b")
    assert rebooted.seq == 0 and rebooted.prev_hash == ""


def test_file_verifier_picks_up_new_key(tmp_path: Path, signer: Signer) -> None:
    pub = tmp_path / "allowed.pub"
    verifier = FileMultiVerifier([], pub)
    batch = sign_batch(batch_body("h", "b", 1, "", []), signer)
    assert not verifier.verify(bytes.fromhex(batch["hash"]), batch["sig"])
    pub.write_text(signer.public_key_b64() + "\n", encoding="utf-8")
    assert verifier.verify(bytes.fromhex(batch["hash"]), batch["sig"])


def test_file_verifier_static_keys_survive_missing_file(tmp_path: Path, signer: Signer) -> None:
    verifier = FileMultiVerifier([signer.public_key_b64()], tmp_path / "missing.pub")
    batch = sign_batch(batch_body("h", "b", 1, "", []), signer)
    assert verifier.verify(bytes.fromhex(batch["hash"]), batch["sig"])

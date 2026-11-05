from __future__ import annotations

import json
import urllib.error
import urllib.request
from pathlib import Path

import pytest

from aegis.chain import batch_body, sign_batch
from aegis.ingest import IngestServer
from aegis.signing import MultiVerifier, Signer


@pytest.fixture()
def signer(tmp_path: Path) -> Signer:
    return Signer.load(tmp_path / "key")


def _post(url: str, payload: bytes) -> int:
    request = urllib.request.Request(
        url, data=payload, method="POST", headers={"Content-Type": "application/json"}
    )
    try:
        with urllib.request.urlopen(request, timeout=5) as response:
            response.read()
            return int(response.status)
    except urllib.error.HTTPError as error:
        return int(error.code)


def test_ingest_accepts_signed_batch(tmp_path: Path, signer: Signer) -> None:
    received: list[dict] = []
    verifier = MultiVerifier([signer.public_key_b64()])
    server = IngestServer("127.0.0.1", 0, received.append, verifier)
    server.start()
    try:
        port = server.server.server_address[1]
        batch = sign_batch(batch_body("dramatis", "boot-1", 1, "", [{"kind": "x"}]), signer)
        status = _post(f"http://127.0.0.1:{port}/ingest", json.dumps(batch).encode())
    finally:
        server.stop()
    assert status == 202
    assert len(received) == 1
    assert received[0]["host"] == "dramatis"


def test_ingest_rejects_tampered_batch(tmp_path: Path, signer: Signer) -> None:
    received: list[dict] = []
    verifier = MultiVerifier([signer.public_key_b64()])
    server = IngestServer("127.0.0.1", 0, received.append, verifier)
    server.start()
    try:
        port = server.server.server_address[1]
        batch = sign_batch(batch_body("dramatis", "boot-1", 1, "", []), signer)
        batch["events"] = [{"kind": "injected"}]
        status = _post(f"http://127.0.0.1:{port}/ingest", json.dumps(batch).encode())
    finally:
        server.stop()
    assert status == 400
    assert received == []


def test_ingest_health(tmp_path: Path, signer: Signer) -> None:
    verifier = MultiVerifier([signer.public_key_b64()])
    server = IngestServer("127.0.0.1", 0, lambda _b: None, verifier)
    server.start()
    try:
        port = server.server.server_address[1]
        with urllib.request.urlopen(f"http://127.0.0.1:{port}/healthz", timeout=5) as r:
            assert r.status == 200
    finally:
        server.stop()

from __future__ import annotations

import base64
import json

from aegis.chain import batch_body, sign_batch
from aegis.relay import (
    RelayConfig,
    RelayPeer,
    RelayRouteSender,
    RelayNode,
    iter_records,
)
from aegis.signing import Signer
from cryptography.hazmat.primitives.asymmetric.x25519 import X25519PrivateKey
from cryptography.hazmat.primitives import serialization


def _peer() -> tuple[str, X25519PrivateKey]:
    private = X25519PrivateKey.generate()
    raw = private.public_key().public_bytes(
        serialization.Encoding.Raw, serialization.PublicFormat.Raw
    )
    return base64.b64encode(raw).decode(), private


def test_single_hop_relay_roundtrip() -> None:
    node_id = "watcher-1"
    public_b64, private = _peer()
    config = RelayConfig()
    route = RelayRouteSender([RelayPeer(node_id, public_b64)], config)
    payload = json.dumps({"hello": "world"}).encode() * 5000
    body = b"".join(route.records(payload, final=True))
    node = RelayNode(node_id, private, config=config)
    chunks: list[bytes] = []
    for record in iter_records(body, config):
        node.observe(record)
        chunks.append(node.unwrap(record))
    assert b"".join(chunks) == payload


def test_relay_chunk_sequence_enforced() -> None:
    node_id = "w"
    public_b64, private = _peer()
    config = RelayConfig(max_chunk_size=1024)
    route = RelayRouteSender([RelayPeer(node_id, public_b64)], config)
    records = route.records(b"x" * 4096, final=True)
    node = RelayNode(node_id, private, config=config)
    node.observe(next(iter(iter_records(records[0], config))))
    tampered = records[2] + records[1]
    try:
        for record in iter_records(tampered, config):
            node.observe(record)
    except Exception:
        return
    raise AssertionError("out-of-order relay chunk was accepted")


def test_batch_survives_relay() -> None:
    import tempfile
    from pathlib import Path

    public_b64, private = _peer()
    config = RelayConfig()
    route = RelayRouteSender([RelayPeer("w", public_b64)], config)
    with tempfile.TemporaryDirectory() as tmp:
        signer = Signer.load(Path(tmp) / "k")
        payload = json.dumps(
            sign_batch(batch_body("h", "b", 1, "", [{"kind": "x"}]), signer)
        ).encode()
    body = b"".join(route.records(payload, final=True))
    node = RelayNode("w", private, config=config)
    out = b"".join(node.unwrap(r) for r in iter_records(body, config))
    assert json.loads(out)["host"] == "h"


def test_main_prints_relay_pubkey(tmp_path, capsys) -> None:
    from aegis import relaynode

    config = tmp_path / "relay.json"
    config.write_text(
        json.dumps(
            {
                "node_id": "relay-1",
                "state_dir": str(tmp_path),
                "key_file": str(tmp_path / "relay.key"),
                "routes": {},
                "bind": {"host": "127.0.0.1", "port": 8788},
            }
        ),
        encoding="utf-8",
    )
    assert relaynode.main([str(config), "--print-pubkey"]) == 0
    out = capsys.readouterr().out.strip()
    assert len(base64.b64decode(out)) == 32
    assert (tmp_path / "relay.key").exists()

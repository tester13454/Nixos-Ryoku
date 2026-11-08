"""Wire-compatible implementation of the PyProtect multi-hop relay (PYRL v1).

The sensor uses RelayRouteSender to wrap a batch for a pinned route; each
relay runs RelayNode to remove one HPKE layer and forward the remainder.
The framing, HPKE suite (X25519 / HKDF-SHA256 / AES-256-GCM), flow ids,
sequence numbers and final flag match pyprotect.transport.relay.
"""

from __future__ import annotations

import os
import struct
import time
import urllib.request
from dataclasses import dataclass, field
from urllib.parse import urlsplit

from cryptography.exceptions import InvalidTag
from cryptography.hazmat.primitives.asymmetric.x25519 import (
    X25519PrivateKey,
    X25519PublicKey,
)

RELAY_MAGIC = b"PYRL"
RELAY_VERSION = 1
RELAY_FLOW_ID_SIZE = 16
RELAY_HEADER = struct.Struct("!4sBBBHHQIIH")
RELAY_HEADER_SIZE = RELAY_HEADER.size + RELAY_FLOW_ID_SIZE
RELAY_INFO_CONTEXT = b"pyprotect/relay/hpke/v1"
AEAD_TAG_SIZE = 16
FINAL_FLAG = 1
MAX_RECORD_PAYLOAD = 1 << 20
MAX_NODE_ID_LENGTH = 128


class RelayError(Exception):
    pass


class RelayConfigurationError(RelayError):
    pass


class RelayProtocolError(RelayError):
    pass


class RelayLimitError(RelayError):
    pass


class RelayRoutingError(RelayError):
    pass


class RelayTruncatedError(RelayError):
    pass


@dataclass(frozen=True)
class RelayConfig:
    max_hops: int = 8
    max_chunk_size: int = 32 * 1024
    max_record_size: int = 256 * 1024
    max_flows: int = 1024
    flow_ttl_seconds: float = 300.0
    max_records_per_flow: int = 1 << 20


@dataclass(frozen=True)
class RelayPeer:
    node_id: str
    public_key_b64: str

    def public_key(self) -> X25519PublicKey:
        import base64

        raw = base64.b64decode(self.public_key_b64, validate=True)
        if len(raw) != 32:
            raise RelayConfigurationError("relay peer key must be 32 bytes")
        return X25519PublicKey.from_public_bytes(raw)


@dataclass
class RelayRecord:
    direction: int
    hop: int
    sequence: int
    final: bool
    flow_id: bytes
    next_node_id: str
    plaintext_length: int
    blob: bytes
    raw: bytes


def _hpke_suite():
    from cryptography.hazmat.primitives import hpke

    return hpke.Suite(hpke.KEM.X25519, hpke.KDF.HKDF_SHA256, hpke.AEAD.AES_256_GCM)


def _enc_length() -> int:
    from cryptography.hazmat.primitives import hpke

    return int(hpke.KEM.X25519.enc_length())


def relay_info(
    flow_id: bytes, direction: int, hop: int, sequence: int, final: bool, next_node_id: str
) -> bytes:
    return b"".join(
        (
            RELAY_INFO_CONTEXT,
            b"|",
            bytes(flow_id),
            b"|",
            bytes((direction,)),
            b"|",
            hop.to_bytes(2, "big"),
            b"|",
            sequence.to_bytes(8, "big"),
            b"|",
            bytes((1 if final else 0,)),
            b"|",
            next_node_id.encode("utf-8"),
        )
    )


def encode_record(
    *,
    direction: int,
    hop: int,
    sequence: int,
    final: bool,
    flow_id: bytes,
    next_node_id: str,
    plaintext_length: int,
    blob: bytes,
) -> bytes:
    node = next_node_id.encode("utf-8")
    header = RELAY_HEADER.pack(
        RELAY_MAGIC,
        RELAY_VERSION,
        direction,
        len(node),
        0,
        hop,
        sequence,
        plaintext_length,
        len(blob),
        FINAL_FLAG if final else 0,
    )
    return header + flow_id + node + blob


def parse_record(data: bytes, *, max_record_size: int, max_hop: int) -> RelayRecord:
    raw = bytes(data)
    if len(raw) > max_record_size:
        raise RelayLimitError("relay record exceeds the configured size limit")
    if len(raw) < RELAY_HEADER_SIZE:
        raise RelayProtocolError("relay record is truncated")
    (
        magic,
        version,
        direction,
        next_node_length,
        reserved,
        hop,
        sequence,
        plaintext_length,
        blob_length,
        flags,
    ) = RELAY_HEADER.unpack_from(raw)
    if magic != RELAY_MAGIC:
        raise RelayProtocolError("invalid relay record magic")
    if version != RELAY_VERSION:
        raise RelayProtocolError(f"unsupported relay record version: {version}")
    if reserved != 0:
        raise RelayProtocolError("relay record reserved bits are not zero")
    if flags & ~FINAL_FLAG:
        raise RelayProtocolError("relay record contains unsupported flags")
    if direction not in (1, 2):
        raise RelayProtocolError(f"invalid relay direction: {direction}")
    if hop > max_hop:
        raise RelayLimitError("relay record hop is outside the configured limit")
    expected = RELAY_HEADER_SIZE + next_node_length + blob_length
    if expected != len(raw):
        raise RelayProtocolError("relay record length does not match its header")
    node_start = RELAY_HEADER.size + RELAY_FLOW_ID_SIZE
    try:
        next_node_id = raw[node_start : node_start + next_node_length].decode("utf-8")
    except UnicodeDecodeError as error:
        raise RelayProtocolError("relay next node id is not valid utf-8") from error
    flow_id = raw[RELAY_HEADER.size : RELAY_HEADER.size + RELAY_FLOW_ID_SIZE]
    return RelayRecord(
        direction=direction,
        hop=hop,
        sequence=sequence,
        final=bool(flags & FINAL_FLAG),
        flow_id=flow_id,
        next_node_id=next_node_id,
        plaintext_length=plaintext_length,
        blob=raw[node_start + next_node_length :],
        raw=raw,
    )


class RelayLayerSender:
    def __init__(
        self,
        public_key: X25519PublicKey,
        config: RelayConfig,
        *,
        direction: int,
        next_node_id: str,
        hop: int,
        flow_id: bytes | None = None,
    ) -> None:
        self.public_key = public_key
        self.config = config
        self.direction = direction
        self.next_node_id = next_node_id
        self.hop = hop
        self.flow_id = os.urandom(RELAY_FLOW_ID_SIZE) if flow_id is None else flow_id
        self._sequence = 0

    def wrap(self, plaintext: bytes, *, final: bool) -> bytes:
        data = bytes(plaintext)
        if len(data) > self.config.max_chunk_size:
            raise RelayLimitError("relay chunk exceeds the configured size limit")
        sequence = self._sequence
        self._sequence += 1
        info = relay_info(
            self.flow_id, self.direction, self.hop, sequence, final, self.next_node_id
        )
        blob = _hpke_suite().encrypt(data, self.public_key, info)
        return encode_record(
            direction=self.direction,
            hop=self.hop,
            sequence=sequence,
            final=final,
            flow_id=self.flow_id,
            next_node_id=self.next_node_id,
            plaintext_length=len(data),
            blob=blob,
        )

    def records(self, data: bytes, *, final: bool) -> tuple[bytes, ...]:
        payload = bytes(data)
        size = self.config.max_chunk_size
        if not payload:
            return (self.wrap(b"", final=True),)
        out = []
        offset = 0
        while offset < len(payload):
            piece = payload[offset : offset + size]
            offset += size
            out.append(self.wrap(piece, final=final and offset >= len(payload)))
        return tuple(out)


class RelayRouteSender:
    def __init__(
        self,
        peers: list[RelayPeer],
        config: RelayConfig,
        *,
        flow_id: bytes | None = None,
    ) -> None:
        if not peers:
            raise RelayConfigurationError("a relay route requires at least one node")
        if len(peers) > config.max_hops:
            raise RelayLimitError("relay route exceeds the hop limit")
        shared = os.urandom(RELAY_FLOW_ID_SIZE) if flow_id is None else flow_id
        self.config = config
        self.flow_id = shared
        self.node_ids = tuple(p.node_id for p in peers)
        self._layers = []
        for index, peer in enumerate(peers):
            next_node = self.node_ids[index + 1] if index + 1 < len(peers) else ""
            self._layers.append(
                RelayLayerSender(
                    peer.public_key(),
                    config,
                    direction=1,
                    next_node_id=next_node,
                    hop=index,
                    flow_id=shared,
                )
            )

    @property
    def outermost_peer(self) -> RelayPeer:
        return RelayPeer(self.node_ids[0], "")

    def wrap(self, plaintext: bytes, *, final: bool) -> bytes:
        data = bytes(plaintext)
        for layer in reversed(self._layers):
            data = layer.wrap(data, final=final)
        return data

    def records(self, data: bytes, *, final: bool) -> tuple[bytes, ...]:
        payload = bytes(data)
        size = self.config.max_chunk_size
        if not payload:
            return (self.wrap(b"", final=True),)
        out = []
        offset = 0
        while offset < len(payload):
            piece = payload[offset : offset + size]
            offset += size
            out.append(self.wrap(piece, final=final and offset >= len(payload)))
        return tuple(out)


@dataclass
class _FlowState:
    direction: int
    last_sequence: int
    next_node_id: str
    final_seen: bool
    records: int
    updated: float


class RelayNode:
    def __init__(
        self,
        node_id: str,
        private_key: X25519PrivateKey,
        *,
        hop: int | None = None,
        config: RelayConfig | None = None,
        clock=time.monotonic,
    ) -> None:
        self.node_id = node_id
        self.private_key = private_key
        self.hop = hop
        self.config = config or RelayConfig()
        self._clock = clock
        self._flows: dict[bytes, _FlowState] = {}
        self._swept_at = self._clock()

    def observe(self, record: RelayRecord) -> None:
        now = self._clock()
        if now - self._swept_at >= self.config.flow_ttl_seconds:
            self._sweep(now)
        flow = self._flows.get(record.flow_id)
        if flow is None:
            if len(self._flows) >= self.config.max_flows:
                self._evict(now)
            flow = _FlowState(
                direction=record.direction,
                last_sequence=-1,
                next_node_id=record.next_node_id,
                final_seen=False,
                records=0,
                updated=now,
            )
            self._flows[record.flow_id] = flow
        if flow.direction != record.direction:
            raise RelayProtocolError("the relay direction changed inside a flow")
        if record.next_node_id != flow.next_node_id:
            raise RelayProtocolError("the relay route changed inside a flow")
        if flow.final_seen:
            raise RelayProtocolError("relay records continued after the final record")
        if record.sequence != flow.last_sequence + 1:
            raise RelayProtocolError("relay chunk sequence is not monotonic")
        flow.last_sequence = record.sequence
        flow.records += 1
        flow.final_seen = record.final
        flow.updated = now
        if flow.records > self.config.max_records_per_flow:
            raise RelayLimitError("relay flow exceeds the configured record limit")

    def finish(self, flow_id: bytes) -> None:
        flow = self._flows.get(flow_id)
        if flow is None:
            return
        if not flow.final_seen:
            raise RelayTruncatedError("relay stream ended before its final record")
        del self._flows[flow_id]

    def unwrap(self, record: RelayRecord) -> bytes:
        if self.hop is not None and record.hop != self.hop:
            raise RelayProtocolError("relay record is addressed to a different hop")
        expected = _enc_length() + record.plaintext_length + AEAD_TAG_SIZE
        if len(record.blob) != expected:
            raise RelayProtocolError("relay layer length does not match its header")
        if record.plaintext_length > self.config.max_chunk_size:
            raise RelayLimitError("relay chunk exceeds the configured size limit")
        info = relay_info(
            record.flow_id,
            record.direction,
            record.hop,
            record.sequence,
            record.final,
            record.next_node_id,
        )
        try:
            plaintext = _hpke_suite().decrypt(record.blob, self.private_key, info)
        except InvalidTag as error:
            raise RelayProtocolError("relay layer authentication failed") from error
        if len(plaintext) != record.plaintext_length:
            raise RelayProtocolError("relay layer length does not match its header")
        return plaintext


def iter_records(data: bytes, config: RelayConfig):
    offset = 0
    while offset < len(data):
        size = _pending_size(data[offset:], config)
        if size is None or offset + size > len(data):
            raise RelayTruncatedError("relay stream ended inside a record boundary")
        raw = data[offset : offset + size]
        offset += size
        yield parse_record(raw, max_record_size=config.max_record_size, max_hop=config.max_hops)
    if offset != len(data):
        raise RelayTruncatedError("relay stream has trailing bytes")


def _pending_size(data: bytes, config: RelayConfig) -> int | None:
    if len(data) < RELAY_HEADER_SIZE:
        return None
    unpacked = RELAY_HEADER.unpack_from(data)
    node_len = int(unpacked[3])
    blob_len = int(unpacked[8])
    return RELAY_HEADER_SIZE + node_len + blob_len


def post_bytes(url: str, data: bytes, *, timeout: float = 20.0, headers=None) -> int:
    parts = urlsplit(url)
    if parts.scheme not in ("http", "https"):
        raise RelayConfigurationError("relay url must be http or https")
    request = urllib.request.Request(url, data=data, method="POST")
    request.add_header("Content-Type", "application/octet-stream")
    for key, value in (headers or {}).items():
        request.add_header(key, value)
    with urllib.request.urlopen(request, timeout=timeout) as response:
        response.read()
        return int(response.status)

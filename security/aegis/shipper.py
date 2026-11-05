from __future__ import annotations

import json
import ssl
import urllib.request
from dataclasses import dataclass
from typing import Any

from . import relay as relay_mod
from .config import Config
from .util import canonical


class TransportError(Exception):
    pass


@dataclass
class RelayPeer:
    node_id: str
    url: str
    public_key_b64: str


class DirectTransport:
    def __init__(self, cfg: Config) -> None:
        self.url = str(cfg.get("url", ""))
        self.timeout = float(cfg.get("timeout", 20))
        ca = cfg.get("ca")
        cert = cfg.get("cert")
        key = cfg.get("key")
        self.context: ssl.SSLContext | None = None
        if ca or cert or key:
            context = ssl.create_default_context(cafile=ca or None)
            if cert and key:
                context.load_cert_chain(certfile=str(cert), keyfile=str(key))
            self.context = context

    def send(self, payload: bytes) -> int:
        if not self.url:
            raise TransportError("watcher url is not configured")
        request = urllib.request.Request(self.url, data=payload, method="POST")
        request.add_header("Content-Type", "application/json")
        try:
            with urllib.request.urlopen(
                request, timeout=self.timeout, context=self.context
            ) as response:
                response.read()
                return int(response.status)
        except Exception as error:  # urllib raises many subclasses
            raise TransportError(str(error)) from error


class RelayTransport:
    def __init__(self, cfg: Config, relay_cfg: Config) -> None:
        peers = cfg.get("relay", []) or []
        if not peers:
            raise TransportError("no relay peers configured")
        self.timeout = float(cfg.get("timeout", 20))
        self.peers: list[RelayPeer] = []
        for item in peers:
            self.peers.append(
                RelayPeer(
                    node_id=str(item["node_id"]),
                    url=str(item["url"]),
                    public_key_b64=str(item["public_key"]),
                )
            )
        self.limits = relay_mod.RelayConfig(
            max_chunk_size=int(relay_cfg.get("max_chunk_size", 32 * 1024)),
            max_hops=int(relay_cfg.get("max_hops", 8)),
        )

    def send(self, payload: bytes) -> int:
        route = relay_mod.RelayRouteSender(
            [
                relay_mod.RelayPeer(node_id=p.node_id, public_key_b64=p.public_key_b64)
                for p in self.peers
            ],
            self.limits,
        )
        records = route.records(payload, final=True)
        body = b"".join(records)
        return relay_mod.post_bytes(self.peers[0].url, body, timeout=self.timeout)


def build_transport(cfg: Config) -> DirectTransport | RelayTransport:
    relay_peers = cfg.get("relay", []) or []
    if relay_peers:
        return RelayTransport(cfg, Config({}))
    return DirectTransport(cfg)

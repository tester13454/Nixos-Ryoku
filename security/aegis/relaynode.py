from __future__ import annotations

from dataclasses import dataclass
from pathlib import Path
from typing import Callable

from cryptography.hazmat.primitives.asymmetric.x25519 import X25519PrivateKey

from .config import Config
from .relay import (
    RelayConfig,
    RelayNode,
    RelayProtocolError,
    iter_records,
    post_bytes,
)


@dataclass
class RelayOutcome:
    forwarded: bool
    next_url: str = ""
    payload: bytes = b""


class RelayForwarder:
    def __init__(self, cfg: Config) -> None:
        self.node_id = str(cfg.get("node_id", ""))
        key_path = cfg.path("key_file")
        if key_path is None:
            raise RelayProtocolError("relay node requires a key_file setting")
        self.private_key = self._load_or_create(key_path)
        self.config = RelayConfig(
            max_hops=int(cfg.get("max_hops", 8)),
            max_chunk_size=int(cfg.get("max_chunk_size", 32 * 1024)),
            max_record_size=int(cfg.get("max_record_size", 256 * 1024)),
            max_flows=int(cfg.get("max_flows", 1024)),
        )
        self.node = RelayNode(self.node_id, self.private_key, config=self.config)
        self.routes: dict[str, str] = {
            str(k): str(v) for k, v in (cfg.get("routes") or {}).items()
        }
        self.timeout = float(cfg.get("timeout", 20))

    @staticmethod
    def _load_or_create(path: Path) -> X25519PrivateKey:
        from cryptography.hazmat.primitives import serialization

        if path.exists():
            raw = path.read_bytes()
            if len(raw) != 32:
                raise RelayProtocolError(f"{path} is not a 32-byte X25519 key")
            return X25519PrivateKey.from_private_bytes(raw)
        key = X25519PrivateKey.generate()
        raw = key.private_bytes(
            serialization.Encoding.Raw,
            serialization.PrivateFormat.Raw,
            serialization.NoEncryption(),
        )
        from .util import atomic_write

        atomic_write(path, raw, 0o600)
        return key

    def public_key_b64(self) -> str:
        from cryptography.hazmat.primitives import serialization

        from .util import b64e

        raw = self.private_key.public_key().public_bytes(
            serialization.Encoding.Raw, serialization.PublicFormat.Raw
        )
        return b64e(raw)

    def handle(self, body: bytes) -> RelayOutcome:
        final_flow: bytes | None = None
        final_chunks: list[bytes] = []
        forward_chunks: list[bytes] = []
        next_node = ""
        for record in iter_records(body, self.config):
            self.node.observe(record)
            inner = self.node.unwrap(record)
            if record.next_node_id:
                next_node = record.next_node_id
                forward_chunks.append(inner)
            else:
                final_chunks.append(inner)
            if record.final:
                final_flow = record.flow_id
        if final_flow is not None:
            try:
                self.node.finish(final_flow)
            except RelayProtocolError:
                pass
        if next_node:
            url = self.routes.get(next_node)
            if not url:
                raise RelayProtocolError(f"no route configured for relay node {next_node}")
            post_bytes(url, b"".join(forward_chunks), timeout=self.timeout)
            return RelayOutcome(forwarded=True, next_url=url)
        return RelayOutcome(forwarded=False, payload=b"".join(final_chunks))


def make_handler(forwarder: RelayForwarder, on_payload: Callable[[bytes], None]):
    def handle(body: bytes) -> bytes:
        outcome = forwarder.handle(body)
        if not outcome.forwarded:
            on_payload(outcome.payload)
        return b"ok"

    return handle


def main(argv: list[str] | None = None) -> int:
    import sys
    from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

    from .config import Config

    argv = list(sys.argv[1:] if argv is None else argv)
    config_path = Path(argv[0]) if argv else Path("/etc/aegis/relay.json")
    if not config_path.exists():
        sys.stderr.write(f"aegis-relay: config not found: {config_path}\n")
        return 2
    cfg = Config.load(config_path)
    forwarder = RelayForwarder(cfg)
    if "--print-pubkey" in argv:
        print(forwarder.public_key_b64())
        return 0
    bind = cfg.section("bind")

    class Handler(BaseHTTPRequestHandler):
        def do_POST(self) -> None:  # noqa: N802
            length = int(self.headers.get("Content-Length", "0"))
            body = self.rfile.read(length) if 0 < length <= (8 << 20) else b""
            try:
                forwarder.handle(body)
            except Exception as error:
                sys.stderr.write(f"aegis-relay: rejected: {error}\n")
                self.send_response(400)
                self.send_header("Content-Length", "0")
                self.end_headers()
                return
            self.send_response(202)
            self.send_header("Content-Length", "0")
            self.end_headers()

        def log_message(self, fmt: str, *args) -> None:
            sys.stderr.write(f"aegis-relay: {fmt % args}\n")

    server = ThreadingHTTPServer(
        (str(bind.get("host", "127.0.0.1")), int(bind.get("port", 8788))), Handler
    )
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass
    return 0


if __name__ == "__main__":
    import sys

    sys.exit(main())

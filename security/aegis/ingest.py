from __future__ import annotations

import json
import ssl
import sys
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any, Callable

from .chain import ChainError, verify_batch
from .signing import Verifier

MAX_BODY = 8 << 20


class IngestHandler(BaseHTTPRequestHandler):
    server_version = "aegis-watcher/0.1"
    protocol_version = "HTTP/1.1"

    def _read_body(self) -> bytes:
        length = int(self.headers.get("Content-Length", "0"))
        if length <= 0 or length > MAX_BODY:
            raise ValueError("invalid content length")
        return self.rfile.read(length)

    def _respond(self, status: int, text: str) -> None:
        payload = text.encode()
        self.send_response(status)
        self.send_header("Content-Type", "text/plain")
        self.send_header("Content-Length", str(len(payload)))
        self.end_headers()
        self.wfile.write(payload)

    def do_GET(self) -> None:  # noqa: N802
        if self.path == "/healthz":
            self._respond(200, "ok")
        else:
            self._respond(404, "not found")

    def do_POST(self) -> None:  # noqa: N802
        try:
            body = self._read_body()
        except ValueError:
            self._respond(400, "bad request")
            return
        if self.path == "/ingest":
            self._accept(body)
        elif self.path == "/relay":
            self._relay(body)
        else:
            self._respond(404, "not found")

    def _accept(self, body: bytes) -> None:
        try:
            batch = json.loads(body)
            digest = verify_batch(batch, self.server.verifier)  # type: ignore[attr-defined]
            batch["_verified_hash"] = digest
            self.server.on_batch(batch)  # type: ignore[attr-defined]
        except (ValueError, ChainError) as error:
            sys.stderr.write(f"aegis-watcher: rejected batch: {error}\n")
            self._respond(400, "rejected")
            return
        except Exception as error:
            sys.stderr.write(f"aegis-watcher: ingest error: {error}\n")
            self._respond(500, "error")
            return
        self._respond(202, "accepted")

    def _relay(self, body: bytes) -> None:
        forwarder = getattr(self.server, "forwarder", None)
        if forwarder is None:
            self._respond(404, "relay disabled")
            return

        def on_payload(payload: bytes) -> None:
            self._accept(payload)

        try:
            outcome = forwarder.handle(body)  # type: ignore[attr-defined]
            if not outcome.forwarded:
                on_payload(outcome.payload)
        except Exception as error:
            sys.stderr.write(f"aegis-watcher: relay rejected: {error}\n")
            self._respond(400, "rejected")
            return
        self._respond(202, "accepted")

    def log_message(self, fmt: str, *args: Any) -> None:
        if self.path == "/healthz":
            return
        sys.stderr.write(f"aegis-watcher: {self.address_string()} {fmt % args}\n")


class IngestServer:
    def __init__(
        self,
        host: str,
        port: int,
        on_batch: Callable[[dict[str, Any]], None],
        verifier: Verifier | None,
        forwarder: Any = None,
        tls: dict[str, Any] | None = None,
    ) -> None:
        self.server = ThreadingHTTPServer((host, port), IngestHandler)
        self.server.on_batch = on_batch  # type: ignore[attr-defined]
        self.server.verifier = verifier  # type: ignore[attr-defined]
        self.server.forwarder = forwarder  # type: ignore[attr-defined]
        if tls:
            context = ssl.create_default_context(ssl.Purpose.CLIENT_AUTH)
            if tls.get("cert"):
                context.load_cert_chain(
                    certfile=str(tls["cert"]), keyfile=str(tls.get("key", tls["cert"]))
                )
            if tls.get("ca"):
                context.load_verify_locations(cafile=str(tls["ca"]))
                context.verify_mode = ssl.CERT_REQUIRED
            self.server.socket = context.wrap_socket(self.server.socket, server_side=True)
        self.thread: threading.Thread | None = None

    def serve_forever(self) -> None:
        self.server.serve_forever()

    def start(self) -> None:
        self.thread = threading.Thread(target=self.serve_forever, daemon=True)
        self.thread.start()

    def stop(self) -> None:
        self.server.shutdown()
        self.server.server_close()

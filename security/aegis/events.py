from __future__ import annotations

import hashlib
import hmac
import re
from typing import Any

from . import SCHEMA_EVENT
from .util import now_iso

REDACT_KEY_PARTS = (
    "password",
    "passwd",
    "secret",
    "token",
    "authorization",
    "cookie",
    "apikey",
    "api_key",
    "private_key",
    "credential",
    "session_id",
    "csrf",
)

DROP_KEYS = {
    "content",
    "message_body",
    "prompt",
    "completion",
    "memory",
    "text",
    "body",
    "transcript",
    "image",
    "face",
    "embedding",
}

MAX_STRING = 512
MAX_LIST = 64
MAX_DEPTH = 5

SECRET_PATTERNS = [
    re.compile(r"-----BEGIN [A-Z ]{0,32}PRIVATE KEY-----"),
    re.compile(r"\bsk-[A-Za-z0-9_-]{16,}"),
    re.compile(r"\bAKIA[0-9A-Z]{16}\b"),
    re.compile(r"\bxox[abprs]-[A-Za-z0-9-]{10,}"),
    re.compile(r"\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}"),
]


def _redact_string(value: str, salt: bytes | None) -> str:
    for pattern in SECRET_PATTERNS:
        if pattern.search(value):
            return "[redacted:credential-shaped]"
    value = value.replace("\x00", "")
    if len(value) > MAX_STRING:
        value = value[:MAX_STRING] + "…"
    return value


def hash_identifier(value: str, salt: bytes | None) -> str:
    data = value.encode("utf-8", "replace")
    if salt:
        return "h:" + hmac.new(salt, data, hashlib.sha256).hexdigest()[:32]
    return "h:" + hashlib.sha256(data).hexdigest()[:32]


def redact(value: Any, *, salt: bytes | None = None, depth: int = 0) -> Any:
    if depth > MAX_DEPTH:
        return "[depth-limit]"
    if isinstance(value, dict):
        out: dict[str, Any] = {}
        for key, item in value.items():
            lowered = str(key).lower()
            if lowered in DROP_KEYS:
                continue
            if any(part in lowered for part in REDACT_KEY_PARTS):
                out[str(key)] = "[redacted]"
                continue
            out[str(key)] = redact(item, salt=salt, depth=depth + 1)
        return out
    if isinstance(value, (list, tuple)):
        return [redact(item, salt=salt, depth=depth + 1) for item in value[:MAX_LIST]]
    if isinstance(value, str):
        return _redact_string(value, salt)
    if isinstance(value, (int, float, bool)) or value is None:
        return value
    return _redact_string(str(value), salt)


def make_event(
    kind: str,
    source: str,
    *,
    data: dict[str, Any] | None = None,
    actor: dict[str, Any] | None = None,
    subject: dict[str, Any] | None = None,
    labels: dict[str, Any] | None = None,
    ts: str | None = None,
    salt: bytes | None = None,
) -> dict[str, Any]:
    return {
        "schema": SCHEMA_EVENT,
        "ts": ts or now_iso(),
        "kind": kind,
        "source": source,
        "actor": redact(actor or {}, salt=salt),
        "subject": redact(subject or {}, salt=salt),
        "data": redact(data or {}, salt=salt),
        "labels": redact(labels or {}, salt=salt),
    }


def get_path(event: dict[str, Any], path: str) -> Any:
    node: Any = event
    for part in path.split("."):
        if not isinstance(node, dict):
            return None
        node = node.get(part)
        if node is None:
            return None
    return node

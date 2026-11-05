from __future__ import annotations

from aegis.events import get_path, hash_identifier, make_event, redact


def test_secret_values_redacted() -> None:
    out = redact({"password": "hunter2", "api_key": "abc", "user": "bob"})
    assert out["password"] == "[redacted]"
    assert out["api_key"] == "[redacted]"
    assert out["user"] == "bob"


def test_credential_shaped_strings_redacted() -> None:
    out = redact({"cmd": "curl -H 'Authorization: Bearer sk-abcdefghijklmnop1234'"})
    assert "redacted" in out["cmd"]


def test_private_key_body_dropped() -> None:
    out = redact({"note": "-----BEGIN OPENSSH PRIVATE KEY-----"})
    assert out["note"] == "[redacted:credential-shaped]"


def test_content_keys_dropped() -> None:
    out = redact({"content": "hello world", "prompt": "p", "safe": 1})
    assert "content" not in out
    assert "prompt" not in out
    assert out["safe"] == 1


def test_depth_limit() -> None:
    node: dict = {}
    cursor = node
    for _ in range(10):
        cursor["child"] = {}
        cursor = cursor["child"]
    out = redact(node)
    assert "[depth-limit]" in str(out)


def test_hash_identifier_stable() -> None:
    assert hash_identifier("1.2.3.4", b"salt") == hash_identifier("1.2.3.4", b"salt")
    assert hash_identifier("1.2.3.4", b"salt") != hash_identifier("1.2.3.4", b"other")
    assert hash_identifier("1.2.3.4", None).startswith("h:")


def test_make_event_shape() -> None:
    event = make_event("kind", "src", data={"a": 1}, actor={"user": "x"})
    assert event["kind"] == "kind"
    assert event["source"] == "src"
    assert set(event) >= {"schema", "ts", "kind", "source", "actor", "subject", "data", "labels"}


def test_get_path() -> None:
    event = {"data": {"path": "/etc/passwd"}}
    assert get_path(event, "data.path") == "/etc/passwd"
    assert get_path(event, "data.missing") is None
    assert get_path(event, "nope.deep") is None

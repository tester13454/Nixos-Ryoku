from __future__ import annotations

from dataclasses import dataclass
from pathlib import Path

from cryptography.hazmat.primitives import serialization
from cryptography.hazmat.primitives.asymmetric.ed25519 import (
    Ed25519PrivateKey,
    Ed25519PublicKey,
)

from .util import atomic_write, b64d, b64e


class SigningError(Exception):
    pass


@dataclass
class Signer:
    key: Ed25519PrivateKey

    @classmethod
    def load(cls, path: Path, *, create: bool = True) -> "Signer":
        if path.exists():
            raw = path.read_bytes()
            if len(raw) != 32:
                raise SigningError(f"{path} does not contain a 32-byte Ed25519 key")
            return cls(Ed25519PrivateKey.from_private_bytes(raw))
        if not create:
            raise SigningError(f"signing key missing: {path}")
        key = Ed25519PrivateKey.generate()
        raw = key.private_bytes(
            serialization.Encoding.Raw,
            serialization.PrivateFormat.Raw,
            serialization.NoEncryption(),
        )
        atomic_write(path, raw, 0o600)
        return cls(key)

    def public_key_b64(self) -> str:
        raw = self.key.public_key().public_bytes(
            serialization.Encoding.Raw, serialization.PublicFormat.Raw
        )
        return b64e(raw)

    def sign(self, data: bytes) -> str:
        return b64e(self.key.sign(data))


class Verifier:
    def __init__(self, public_key_b64: str) -> None:
        self._key = Ed25519PublicKey.from_public_bytes(b64d(public_key_b64))

    def verify(self, data: bytes, signature_b64: str) -> bool:
        try:
            self._key.verify(b64d(signature_b64), data)
            return True
        except Exception:
            return False


class MultiVerifier:
    def __init__(self, public_keys_b64: list[str] | None = None) -> None:
        self._keys = [Verifier(key) for key in (public_keys_b64 or [])]

    @property
    def empty(self) -> bool:
        return not self._keys

    def verify(self, data: bytes, signature_b64: str) -> bool:
        return any(key.verify(data, signature_b64) for key in self._keys)


class FileMultiVerifier:
    """MultiVerifier that reloads an allow-list file when it changes.

    The sensor and watcher usually share a host during bring-up, so the sensor
    publishes its public key to a file the watcher reads. Keeping the static
    config list authoritative means an operator can also pin remote sensors.
    """

    def __init__(
        self, static_keys: list[str] | None, path: Path | None
    ) -> None:
        self._static = list(static_keys or [])
        self._path = path
        self._mtime: float | None = None
        self._verifier = MultiVerifier(self._static)

    def _reload(self) -> None:
        if self._path is None:
            return
        try:
            info = self._path.stat()
        except OSError:
            if self._mtime is not None:
                self._mtime = None
                self._verifier = MultiVerifier(self._static)
            return
        if self._mtime == info.st_mtime:
            return
        self._mtime = info.st_mtime
        keys = list(self._static)
        try:
            for line in self._path.read_text(encoding="utf-8").splitlines():
                line = line.strip()
                if line and not line.startswith("#"):
                    keys.append(line)
        except OSError:
            pass
        self._verifier = MultiVerifier(keys)

    @property
    def empty(self) -> bool:
        self._reload()
        return self._verifier.empty

    def verify(self, data: bytes, signature_b64: str) -> bool:
        self._reload()
        return self._verifier.verify(data, signature_b64)

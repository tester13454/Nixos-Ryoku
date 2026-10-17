"""Shared project configuration — single source of truth for paths and settings."""

from __future__ import annotations

import json
import logging
import os
from pathlib import Path
from typing import Any

PROJECT_DIR = Path(__file__).resolve().parent
CONFIG_FILE = PROJECT_DIR / "config.json"

_log = logging.getLogger(__name__)


def state_home() -> Path | None:
    """Writable home for config/queue/cookies/state, or None for legacy layout.

    The packaged (`tt-offline` Nix derivation) install lives in immutable
    /nix/store, so its wrapper sets TT_OFFLINE_HOME (e.g.
    ~/.local/share/tt-offline) and everything writable goes there. When unset,
    behavior is unchanged: files live next to the source checkout.
    """
    raw = os.environ.get("TT_OFFLINE_HOME", "").strip()
    return Path(raw).expanduser().resolve() if raw else None


def config_file() -> Path:
    """Return the active config.json path (home override or project copy)."""
    home = state_home()
    return (home / "config.json") if home is not None else CONFIG_FILE


def _local_file(*parts: str) -> Path:
    home = state_home()
    if home is not None:
        return home.joinpath(*parts)
    return PROJECT_DIR.joinpath(*parts)


def load_config() -> dict[str, Any]:
    """Load config.json from the project root."""
    return json.loads(config_file().read_text(encoding="utf-8"))


def save_config(config: dict[str, Any]) -> None:
    """Write config.json atomically."""
    target = config_file()
    target.parent.mkdir(parents=True, exist_ok=True)
    temporary = target.with_suffix(".json.tmp")
    temporary.write_text(json.dumps(config, indent=2, ensure_ascii=False), encoding="utf-8")
    temporary.replace(target)


def _configured_path(key: str, default: str) -> Path:
    raw = str(load_config().get(key, default))
    return Path(raw).expanduser().resolve()


def library_root() -> Path:
    """Return the library root directory from config."""
    return _configured_path("library_path", "~/Videos/tt-offline")


def music_root() -> Path:
    """Return the music library root directory from config."""
    return _configured_path("music_path", "~/Music/tt-music")


def music_archive_file() -> Path:
    """Return the yt-dlp download archive path."""
    return music_root() / str(load_config().get("music_archive", "archive.txt"))


def music_manifest_file() -> Path:
    """Return the generated music manifest path."""
    return music_root() / str(load_config().get("music_manifest", "music.m3u8"))


def videos_dir() -> Path:
    return library_root() / "videos"


def metadata_dir() -> Path:
    return library_root() / "metadata"


def downloaded_file() -> Path:
    return library_root() / "downloaded.json"


def scraped_file() -> Path:
    return library_root() / "scraped.json"


def queue_file() -> Path:
    return _local_file("scraper", "fyp_queue.json")


def cookies_file() -> Path:
    return _local_file("scraper", "cookies.json")


def state_file() -> Path:
    return _local_file("scraper", "state.json")


def warn_state_sensitivity() -> None:
    """Log a warning about state.json containing session cookies."""
    sf = state_file()
    if sf.exists():
        _log.warning(
            "state.json contains TikTok session cookies. "
            "Do NOT commit it to version control."
        )

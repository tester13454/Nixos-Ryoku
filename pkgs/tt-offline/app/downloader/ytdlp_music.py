"""YouTube Music / YouTube playlist downloads via system yt-dlp (NixOS-friendly).

Uses the `yt-dlp` binary from PATH (nixpkgs) — no Python dependency needed.
Cobalt path (`cobalt_download.py`) is left untouched for TikTok.
"""

from __future__ import annotations

import logging
import shutil
import subprocess
from pathlib import Path
from typing import Any

import tt_config as cfg

_log = logging.getLogger(__name__)


def music_root() -> Path:
    return cfg.music_root()


def archive_file() -> Path:
    return cfg.music_archive_file()


def check_ytdlp() -> str | None:
    """Return yt-dlp binary path, or None if missing."""
    return shutil.which("yt-dlp")


def build_command(url: str, extra_args: list[str] | None = None) -> list[str]:
    """Build the yt-dlp command for an audio playlist/single URL."""
    config: dict[str, Any] = cfg.load_config()
    out_dir = music_root()
    out_dir.mkdir(parents=True, exist_ok=True)

    fmt = str(config.get("music_format", "opus"))
    quality = str(config.get("music_quality", "0"))
    archive_path = archive_file()
    archive_path.parent.mkdir(parents=True, exist_ok=True)
    archive = str(archive_path)
    cookies = str(config.get("cookies_from_browser", "") or "").strip()
    output_template = str(
        config.get(
            "music_output_template",
            "%(playlist_index)02d - %(title)s [%(id)s].%(ext)s",
        )
    )

    cmd = [
        "yt-dlp",
        "-x", "--audio-format", fmt,
        "--audio-quality", quality,
        "--embed-metadata", "--embed-thumbnail",
        "--download-archive", archive,
        "-i", "--yes-playlist",
        "--sleep-interval", "1", "--max-sleep-interval", "4",
        "--retries", "10",
        "-o", output_template,
    ]
    if cookies:
        cmd += ["--cookies-from-browser", cookies]
    if extra_args:
        cmd += extra_args
    cmd.append(url)
    return cmd


def download_playlist(url: str, extra_args: list[str] | None = None) -> bool:
    """Download a YouTube/YouTube-Music playlist as audio. Returns True on success."""
    binary = check_ytdlp()
    if not binary:
        _log.error("yt-dlp not found in PATH (add `yt-dlp` to packages.nix)")
        return False
    cmd = build_command(url, extra_args)
    _log.info("Running: %s", " ".join(cmd))
    try:
        proc = subprocess.run(cmd, cwd=str(music_root()), check=False)
        return proc.returncode == 0
    except FileNotFoundError:
        _log.error("yt-dlp binary disappeared")
        return False


def check_spotdl() -> str | None:
    """Return spotdl binary path, or None if missing."""
    return shutil.which("spotdl")


def download_spotify(url: str, extra_args: list[str] | None = None) -> bool:
    """Download a Spotify playlist via spotDL (YouTube audio + tags).

    Requires: `spotdl` in PATH, Deno installed, Spotify client-id/secret
    for large playlists. See `tt spotify --help` output for setup.
    """
    binary = check_spotdl()
    if not binary:
        _log.error("spotdl not found in PATH (add `spotdl` to packages.nix)")
        return False
    out_dir = music_root()
    out_dir.mkdir(parents=True, exist_ok=True)
    cmd = ["spotdl", url, "--output", str(out_dir / "{artist}/{album}/{title}.{output-ext}")]
    if extra_args:
        cmd += extra_args
    _log.info("Running: %s", " ".join(cmd))
    try:
        proc = subprocess.run(cmd, cwd=str(out_dir), check=False)
        return proc.returncode == 0
    except FileNotFoundError:
        return False

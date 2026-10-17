"""Tests for the offline TikTok project."""

from __future__ import annotations

import json
from pathlib import Path
from typing import Any

import pytest


# ── Cookie parsing ────────────────────────────────────────────────────────


def test_cookie_header_parsing() -> None:
    from scraper.fyp_scraper import parse_cookies

    result = parse_cookies("sessionid=abc; msToken=hello=world")
    assert result == [
        {"name": "sessionid", "value": "abc", "domain": ".tiktok.com", "path": "/"},
        {"name": "msToken", "value": "hello=world", "domain": ".tiktok.com", "path": "/"},
    ]


def test_cookie_header_empty() -> None:
    from scraper.fyp_scraper import parse_cookies

    assert parse_cookies("") == []


def test_cookie_header_whitespace() -> None:
    from scraper.fyp_scraper import parse_cookies

    result = parse_cookies("  a=1 ;  b=2  ")
    assert len(result) == 2
    assert result[0]["name"] == "a"
    assert result[1]["name"] == "b"


def test_normalize_cookie_full() -> None:
    from scraper.fyp_scraper import _normalize_cookie

    raw: dict[str, Any] = {
        "name": "sessionid",
        "value": "abc123",
        "domain": ".tiktok.com",
        "path": "/",
        "httpOnly": True,
        "secure": True,
        "expirationDate": 1800000000,
        "sameSite": "no_restriction",
    }
    result = _normalize_cookie(raw)
    assert result["name"] == "sessionid"
    assert result["value"] == "abc123"
    assert result["httpOnly"] is True
    assert result["secure"] is True
    assert result["expires"] == 1800000000
    assert result["sameSite"] == "None"


def test_normalize_cookie_session() -> None:
    from scraper.fyp_scraper import _normalize_cookie

    raw: dict[str, Any] = {"name": "x", "value": "y", "session": True}
    result = _normalize_cookie(raw)
    assert "expires" not in result


# ── Filename sanitization ─────────────────────────────────────────────────


def test_safe_filename_removes_path_traversal() -> None:
    from downloader.cobalt_download import safe_filename

    assert safe_filename("../../video name?.mp4", "fallback.mp4") == "video_name_.mp4"


def test_safe_filename_empty_fallback() -> None:
    from downloader.cobalt_download import safe_filename

    assert safe_filename("???///", "default.mp4") == "default.mp4"


def test_safe_filename_preserves_dots() -> None:
    from downloader.cobalt_download import safe_filename

    assert safe_filename("my.video.2024.mp4", "f.mp4") == "my.video.2024.mp4"


# ── Ad detection ──────────────────────────────────────────────────────────


def test_is_ad_detects_is_ad() -> None:
    from scraper.fyp_scraper import _is_ad

    assert _is_ad({"isAd": True}) is True


def test_is_ad_detects_sponsored() -> None:
    from scraper.fyp_scraper import _is_ad

    assert _is_ad({"sponsored": True}) is True


def test_is_ad_detects_ad_marketing_type() -> None:
    from scraper.fyp_scraper import _is_ad

    assert _is_ad({"adMarketingType": "brand"}) is True


def test_is_ad_detects_sponsor_author() -> None:
    from scraper.fyp_scraper import _is_ad

    assert _is_ad({"author": {"sponsor": True}}) is True


def test_is_ad_ignores_normal_item() -> None:
    from scraper.fyp_scraper import _is_ad

    assert _is_ad({"id": "123", "desc": "normal video"}) is False


# ── Video parsing ─────────────────────────────────────────────────────────


def test_video_from_item_valid() -> None:
    from scraper.fyp_scraper import _video_from_item

    item: dict[str, Any] = {
        "id": "7678386928730901791",
        "author": {"uniqueId": "testuser", "nickname": "Test User"},
        "stats": {"diggCount": 1000, "commentCount": 50, "shareCount": 10},
        "desc": "Test video description",
    }
    result = _video_from_item(item)
    assert result is not None
    assert result["id"] == "7678386928730901791"
    assert result["author"] == "testuser"
    assert result["likes"] == 1000
    assert "testuser" in result["url"]


def test_video_from_item_ad_returns_none() -> None:
    from scraper.fyp_scraper import _video_from_item

    item: dict[str, Any] = {"id": "123", "isAd": True}
    assert _video_from_item(item) is None


def test_video_from_item_missing_id() -> None:
    from scraper.fyp_scraper import _video_from_item

    item: dict[str, Any] = {"author": {"uniqueId": "x"}, "stats": {}}
    assert _video_from_item(item) is None


def test_items_from_response_flat() -> None:
    from scraper.fyp_scraper import _items_from_response

    data: dict[str, Any] = {"itemList": [{"id": "1"}, {"id": "2"}]}
    assert len(_items_from_response(data)) == 2


def test_items_from_response_nested() -> None:
    from scraper.fyp_scraper import _items_from_response

    data: dict[str, Any] = {"data": {"itemList": [{"id": "1"}]}}
    assert len(_items_from_response(data)) == 1


def test_items_from_response_empty() -> None:
    from scraper.fyp_scraper import _items_from_response

    assert _items_from_response({}) == []


# ── Config module ─────────────────────────────────────────────────────────


def test_load_config() -> None:
    import tt_config as cfg

    config = cfg.load_config()
    assert "cobalt_url" in config
    assert "library_path" in config


def test_library_root_expands_home() -> None:
    import tt_config as cfg

    root = cfg.library_root()
    assert root.is_absolute()
    assert "~" not in str(root)


def test_videos_dir_is_child_of_library() -> None:
    import tt_config as cfg

    assert cfg.videos_dir().parent == cfg.library_root()


# ── Viewer generation ─────────────────────────────────────────────────────


def test_viewer_generation_escapes_metadata(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    import viewer.generate_archive as archive

    library = tmp_path / "library"
    videos = library / "videos"
    metadata = library / "metadata"
    videos.mkdir(parents=True)
    metadata.mkdir()
    (videos / "1.mp4").write_bytes(b"fake")
    (metadata / "1.json").write_text(json.dumps({
        "id": "1", "filename": "1.mp4", "author": "<author>",
        "description": "<script>alert(1)</script>", "likes": 2,
    }))

    import tt_config as cfg
    monkeypatch.setattr(cfg, "library_root", lambda: library)
    monkeypatch.setattr(cfg, "videos_dir", lambda: videos)
    monkeypatch.setattr(cfg, "metadata_dir", lambda: metadata)
    music = tmp_path / "music"
    music.mkdir()
    monkeypatch.setattr(cfg, "music_root", lambda: music)
    monkeypatch.setattr(cfg, "music_manifest_file", lambda: music / "music.m3u8")

    archive.main()
    output = (library / "index.html").read_text()
    assert "<script>alert(1)</script>" not in output
    assert "&lt;script&gt;alert(1)&lt;/script&gt;" in output
    assert "#EXTM3U" in (library / "playlist.m3u").read_text()


def test_viewer_uses_relative_paths(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    import viewer.generate_archive as archive

    library = tmp_path / "library"
    videos = library / "videos"
    metadata = library / "metadata"
    videos.mkdir(parents=True)
    metadata.mkdir()
    (videos / "vid1.mp4").write_bytes(b"fake")
    (metadata / "1.json").write_text(json.dumps({
        "id": "1", "filename": "vid1.mp4", "author": "user", "desc": "test", "likes": 0,
    }))

    import tt_config as cfg
    monkeypatch.setattr(cfg, "library_root", lambda: library)
    monkeypatch.setattr(cfg, "videos_dir", lambda: videos)
    monkeypatch.setattr(cfg, "metadata_dir", lambda: metadata)
    music = tmp_path / "music"
    music.mkdir()
    monkeypatch.setattr(cfg, "music_root", lambda: music)
    monkeypatch.setattr(cfg, "music_manifest_file", lambda: music / "music.m3u8")

    archive.main()
    html_content = (library / "index.html").read_text()
    assert "file://" not in html_content
    assert "vid1.mp4" in html_content
    assert "videos/vid1.mp4" in html_content


def test_music_index_scans_filesystem_and_writes_manifest(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    import tt_config as cfg
    import viewer.generate_archive as archive

    music = tmp_path / "music"
    nested = music / "Artist" / "Album"
    nested.mkdir(parents=True)
    (music / "root.opus").write_bytes(b"audio")
    (nested / "track #1.mp3").write_bytes(b"audio")
    (music / "incomplete.temp.opus").write_bytes(b"partial")
    (music / "cover.png").write_bytes(b"image")
    (music / "archive.txt").write_text("youtube missing-id\n", encoding="utf-8")
    monkeypatch.setattr(cfg, "music_root", lambda: music)
    monkeypatch.setattr(cfg, "music_manifest_file", lambda: music / "music.m3u8")

    assert archive.generate_music_html() == 2
    html_content = (music / "music.html").read_text(encoding="utf-8")
    manifest = (music / "music.m3u8").read_text(encoding="utf-8")
    assert "Offline Music (2 tracks)" in html_content
    assert "Artist/Album/track%20%231.mp3" in html_content
    assert "incomplete.temp.opus" not in html_content
    assert "youtube missing-id" not in manifest
    assert "Artist/Album/track #1.mp3" in manifest
    assert str(music) not in html_content


def test_music_command_reindexes_after_download(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    from click.testing import CliRunner
    import cli
    import downloader.ytdlp_music as ytdlp
    import viewer.generate_archive as archive

    calls: list[str] = []
    monkeypatch.setattr(ytdlp, "check_ytdlp", lambda: "yt-dlp")
    monkeypatch.setattr(ytdlp, "music_root", lambda: tmp_path)
    monkeypatch.setattr(ytdlp, "archive_file", lambda: tmp_path / "archive.txt")
    monkeypatch.setattr(ytdlp, "download_playlist", lambda url, extra: calls.append("download") or True)
    monkeypatch.setattr(archive, "generate_music_html", lambda: calls.append("index") or 4)

    result = CliRunner().invoke(cli.cli, ["music", "playlist-url"])
    assert result.exit_code == 0, result.output
    assert calls == ["download", "index"]


def test_spotify_command_reindexes_after_download(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    from click.testing import CliRunner
    import cli
    import downloader.ytdlp_music as ytdlp
    import viewer.generate_archive as archive

    calls: list[str] = []
    monkeypatch.setattr(ytdlp, "check_spotdl", lambda: "spotdl")
    monkeypatch.setattr(ytdlp, "music_root", lambda: tmp_path)
    monkeypatch.setattr(ytdlp, "download_spotify", lambda url: calls.append("download") or True)
    monkeypatch.setattr(archive, "generate_music_html", lambda: calls.append("index") or 2)

    result = CliRunner().invoke(cli.cli, ["spotify", "playlist-url"])
    assert result.exit_code == 0, result.output
    assert calls == ["download", "index"]


def test_ytdlp_output_template_avoids_cross_playlist_collisions(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    import tt_config as cfg
    from downloader.ytdlp_music import build_command

    music = tmp_path / "music"
    music.mkdir()
    monkeypatch.setattr(cfg, "load_config", lambda: {"music_path": str(music)})
    monkeypatch.setattr(cfg, "music_root", lambda: music)
    monkeypatch.setattr(cfg, "music_archive_file", lambda: music / "archive.txt")

    command = build_command("playlist-url")
    assert "%(id)s" in command[command.index("-o") + 1]
    assert str(music / "archive.txt") in command


def test_video_playlist_uses_relative_paths(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    import tt_config as cfg
    import viewer.generate_archive as archive

    library = tmp_path / "library"
    videos = library / "videos"
    videos.mkdir(parents=True)
    (videos / "vid.mp4").write_bytes(b"video")
    monkeypatch.setattr(cfg, "library_root", lambda: library)
    monkeypatch.setattr(cfg, "videos_dir", lambda: videos)

    archive.generate_playlist([{"filename": "vid.mp4", "author": "user", "description": "test"}])
    playlist = (library / "playlist.m3u").read_text(encoding="utf-8")
    assert "videos/vid.mp4" in playlist
    assert str(library) not in playlist


# ── Compressor ─────────────────────────────────────────────────────────────


def test_build_ffmpeg_cmd_av1() -> None:
    from compressor import _build_ffmpeg_cmd
    from pathlib import Path

    cmd = _build_ffmpeg_cmd(Path("in.mp4"), Path("out.mp4"), codec="av1", crf=30, preset=6, target_height=720)
    assert "libsvtav1" in cmd or "libx265" in cmd  # depends on system
    assert "-crf" in cmd
    assert "30" in cmd
    assert "-preset" in cmd
    assert "6" in cmd
    # -vf only added when source height is known and > target; can't probe non-existent file


def test_build_ffmpeg_cmd_h265() -> None:
    from compressor import _build_ffmpeg_cmd
    from pathlib import Path

    cmd = _build_ffmpeg_cmd(Path("in.mp4"), Path("out.mp4"), codec="h265", crf=28, preset="medium", target_height=1080)
    assert "libx265" in cmd
    assert "-tag:v" in cmd
    assert "hvc1" in cmd
    # No downscale filter when target >= source (or source unknown)
    assert "scale" not in cmd or "1080" not in " ".join(cmd)


def test_config_has_codec_settings() -> None:
    import tt_config as cfg
    config = cfg.load_config()
    assert "codec" in config
    assert "crf" in config
    assert "preset" in config
    assert "target_height" in config

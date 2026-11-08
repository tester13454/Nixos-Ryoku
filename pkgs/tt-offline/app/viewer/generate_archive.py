"""Build the offline browser archive and mpv playlist."""

from __future__ import annotations

import html
import json
import logging
from pathlib import Path
from typing import Any
from urllib.parse import quote

import tt_config as cfg

_log = logging.getLogger(__name__)

_AUDIO_EXTENSIONS = frozenset({".flac", ".m4a", ".mp3", ".ogg", ".opus", ".wav"})
_INCOMPLETE_MARKERS = (".part.", ".temp.", ".ytdl")


def load_videos() -> list[dict[str, Any]]:
    """Load metadata for all videos that have files on disk."""
    vdir = cfg.videos_dir()
    mdir = cfg.metadata_dir()
    videos: list[dict[str, Any]] = []
    if not mdir.exists() or not vdir.exists():
        return videos
    for metadata_file in sorted(mdir.glob("*.json")):
        try:
            metadata = json.loads(metadata_file.read_text(encoding="utf-8"))
            if not isinstance(metadata, dict):
                continue
            filename = metadata.get("filename", "")
            if not (vdir / filename).is_file():
                candidates = sorted(vdir.glob(f"{metadata.get('id', '')}*"))
                if not candidates:
                    continue
                metadata["filename"] = candidates[0].name
            videos.append(metadata)
        except (OSError, json.JSONDecodeError):
            continue
    return videos


def generate_html(videos: list[dict[str, Any]]) -> None:
    """Generate index.html in the library root with relative video paths."""
    lib = cfg.library_root()

    authors = sorted({str(video.get("author", "unknown")) for video in videos})
    cards: list[str] = []
    for video in videos:
        author = str(video.get("author", "unknown"))
        description = str(video.get("description", "No description"))
        filename = str(video.get("filename", ""))
        likes = video.get("likes", 0)
        # Relative path from library root to video file
        video_src = f"videos/{filename}"
        cards.append(
            f'<article class="video-card" '
            f'data-author="{html.escape(author)}" '
            f'data-search="{html.escape((author + " " + description).lower())}">'
            f'\n  <video src="{html.escape(video_src)}" controls preload="metadata"></video>'
            f'\n  <div class="info"><strong>@{html.escape(author)}</strong>'
            f'<span>&hearts; {likes:,}</span></div>'
            f'\n  <p>{html.escape(description)}</p>'
            f'\n</article>'
        )
    options = "\n".join(
        f'<option value="{html.escape(author)}">@{html.escape(author)}</option>'
        for author in authors
    )
    content = "\n".join(cards) or '<p class="empty">No videos downloaded yet. Run <code>tt download</code> first.</p>'

    document = (
        '<!doctype html>\n'
        '<html lang="en"><head><meta charset="utf-8">'
        '<meta name="viewport" content="width=device-width,initial-scale=1">\n'
        '<title>Offline TikTok</title>\n'
        '<style>\n'
        '*{box-sizing:border-box} body{margin:0;background:#000;color:#fff;font:14px system-ui,sans-serif}\n'
        'header{position:sticky;top:0;z-index:1;padding:16px;background:#111;border-bottom:1px solid #333}\n'
        'h1{font-size:20px;margin:0 0 10px} .controls{display:flex;gap:8px} '
        'input,select{min-width:0;flex:1;padding:9px;border:1px solid #444;border-radius:8px;background:#222;color:#fff}\n'
        '.grid{display:grid;grid-template-columns:repeat(auto-fill,minmax(280px,1fr));gap:16px;padding:16px} '
        'article{overflow:hidden;border:1px solid #222;border-radius:12px;background:#111}\n'
        'video{display:block;width:100%;aspect-ratio:9/16;object-fit:cover;background:#000} '
        '.info{display:flex;justify-content:space-between;padding:10px 12px 0} '
        'strong{color:#fe2c55} .info span{color:#aaa} '
        'p{margin:8px 12px 14px;color:#bbb;line-height:1.4} .empty{padding:40px;text-align:center;color:#777}\n'
        '</style></head><body>'
        f'<header><h1>Offline TikTok ({len(videos)} videos)</h1>'
        '<div class="controls">'
        '<input id="search" placeholder="Search videos..." aria-label="Search videos">'
        '<select id="author" aria-label="Filter by creator">'
        f'<option value="">All creators</option>{options}</select>'
        '</div></header>\n'
        f'<main class="grid" id="grid">{content}</main>'
        '<script>\n'
        'const q=document.querySelector(\'#search\'), a=document.querySelector(\'#author\');\n'
        'function update(){const query=q.value.toLowerCase(), author=a.value;'
        'document.querySelectorAll(\'.video-card\').forEach(card=>{'
        'card.hidden=Boolean((query&&!card.dataset.search.includes(query))'
        '||(author&&card.dataset.author!==author));});}\n'
        'q.addEventListener(\'input\',update);a.addEventListener(\'change\',update);\n'
        '</script></body></html>'
    )

    lib.mkdir(parents=True, exist_ok=True)
    (lib / "index.html").write_text(document, encoding="utf-8")


def generate_playlist(videos: list[dict[str, Any]]) -> None:
    """Generate playlist.m3u in the library root with relative paths."""
    vdir = cfg.videos_dir()
    lib = cfg.library_root()
    lines = ["#EXTM3U"]
    for video in videos:
        path = vdir / str(video.get("filename", ""))
        if path.is_file():
            lines.extend([
                f"#EXTINF:-1,{video.get('author', 'unknown')} - {str(video.get('description', ''))[:50]}",
                path.relative_to(lib).as_posix(),
            ])
    lib.mkdir(parents=True, exist_ok=True)
    (lib / "playlist.m3u").write_text("\n".join(lines) + "\n", encoding="utf-8")


def main() -> int:
    """Generate both the HTML viewer and m3u playlist. Returns video count."""
    videos = load_videos()
    generate_html(videos)
    generate_playlist(videos)
    try:
        generate_music_html()
    except Exception as exc:  # music library optional — never break video viewer
        _log.warning("Music viewer skipped: %s", exc)
    _log.info("Generated viewer for %d videos", len(videos))
    return len(videos)


def _music_tracks() -> list[Path]:
    music_dir = cfg.music_root()
    if not music_dir.is_dir():
        return []
    tracks = [
        path
        for path in music_dir.rglob("*")
        if path.is_file()
        and path.suffix.casefold() in _AUDIO_EXTENSIONS
        and not any(marker in path.name.casefold() for marker in _INCOMPLETE_MARKERS)
    ]
    return sorted(
        tracks,
        key=lambda path: path.relative_to(music_dir).as_posix().casefold(),
    )


def _music_relative_path(track: Path, music_dir: Path) -> str:
    return track.relative_to(music_dir).as_posix()


def _music_source(relative: str) -> str:
    return html.escape(quote(relative, safe="/"), quote=True)


def _write_music_manifest(tracks: list[Path], music_dir: Path) -> None:
    manifest = cfg.music_manifest_file()
    lines = ["#EXTM3U"]
    for track in tracks:
        relative = _music_relative_path(track, music_dir)
        display = relative.replace("\r", " ").replace("\n", " ")
        lines.extend([f"#EXTINF:-1,{display}", relative])
    manifest.parent.mkdir(parents=True, exist_ok=True)
    manifest.write_text("\n".join(lines) + "\n", encoding="utf-8")


def generate_music_html() -> int:
    """Generate music.html and a portable manifest from audio files on disk."""
    music_dir = cfg.music_root()
    tracks = _music_tracks()
    music_dir.mkdir(parents=True, exist_ok=True)
    _write_music_manifest(tracks, music_dir)

    cards = "\n".join(
        f'<article class="video-card"><audio src="{_music_source(relative)}" '
        f'controls preload="metadata" style="width:100%"></audio>'
        f'<p>{html.escape(relative)}</p></article>'
        for relative in (
            _music_relative_path(track, music_dir) for track in tracks
        )
    ) or '<p class="empty">No music yet. Run <code>tt music &lt;playlist-url&gt;</code>.</p>'
    document = (
        '<!doctype html><html lang="en"><head><meta charset="utf-8">'
        '<meta name="viewport" content="width=device-width,initial-scale=1">'
        '<title>Offline Music</title><style>'
        '*{box-sizing:border-box}body{margin:0;background:#000;color:#fff;font:14px system-ui,sans-serif}'
        '.grid{display:grid;grid-template-columns:repeat(auto-fill,minmax(280px,1fr));gap:16px;padding:16px}'
        'article{border:1px solid #222;border-radius:12px;background:#111;padding:12px}'
        'p{color:#bbb}header{padding:16px;background:#111;border-bottom:1px solid #333}</style></head><body>'
        f'<header><h1>Offline Music ({len(tracks)} tracks)</h1></header>'
        f'<main class="grid">{cards}</main></body></html>'
    )
    (music_dir / "music.html").write_text(document, encoding="utf-8")
    return len(tracks)


if __name__ == "__main__":
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(name)s %(levelname)s %(message)s")
    main()

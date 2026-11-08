#!/usr/bin/env python3
"""Offline TikTok CLI — download and play your FYP offline."""

from __future__ import annotations

import asyncio
import json
import logging
import platform
import random
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path
from typing import Any

IS_WINDOWS = platform.system() == "Windows"

import click
from rich.console import Console
from rich.table import Table

sys.path.insert(0, str(Path(__file__).resolve().parent))

import tt_config as cfg

_log = logging.getLogger(__name__)
console = Console()

# Suppress noisy httpx request/response logs
logging.getLogger("httpx").setLevel(logging.WARNING)


def _load_downloaded() -> dict[str, dict[str, Any]]:
    """Load metadata for all downloaded videos (only those with files on disk)."""
    videos: dict[str, dict[str, Any]] = {}
    vdir = cfg.videos_dir()
    mdir = cfg.metadata_dir()
    if not mdir.exists() or not vdir.exists():
        return videos
    for meta_file in mdir.glob("*.json"):
        try:
            data = json.loads(meta_file.read_text(encoding="utf-8"))
            vid = data.get("id", "")
            if vid and _find_video_file(vid):
                videos[vid] = data
        except (json.JSONDecodeError, KeyError):
            continue
    return videos


def _find_video_file(video_id: str) -> Path | None:
    """Find the video file for a given ID."""
    vdir = cfg.videos_dir()
    if not vdir.exists():
        return None
    for ext in ("mp4", "webm", "mkv"):
        matches = list(vdir.glob(f"tiktok_*_{video_id}.{ext}"))
        if matches:
            return matches[0]
    return None


# ── Commands ──────────────────────────────────────────────────────────────


@click.group()
def cli() -> None:
    """Offline TikTok — scrape, download, and watch your FYP offline."""


@cli.command()
@click.option("-n", "--count", default=None, type=int, help="Number of videos to download (default: scrape all)")
@click.option("--skip-scrape", is_flag=True, help="Download from existing queue without re-scraping")
@click.option("--dirty", is_flag=True, help="Keep old videos/metadata (default: clean before downloading)")
@click.option("--author", "-a", default=None, type=str, help="Only download from this creator")
def download(count: int | None, skip_scrape: bool, dirty: bool, author: str | None) -> None:
    """Scrape FYP and download videos."""
    asyncio.run(_download(count, skip_scrape, not dirty, author))


async def _download(count: int | None, skip_scrape: bool, clean: bool, author: str | None) -> None:
    from rich.panel import Panel

    console.print(Panel("Offline TikTok Download", style="bold magenta"))

    if clean:
        vdir = cfg.videos_dir()
        mdir = cfg.metadata_dir()
        if vdir.exists():
            shutil.rmtree(vdir)
            console.print("[yellow]Deleted old videos[/]")
        if mdir.exists():
            shutil.rmtree(mdir)
            console.print("[yellow]Deleted old metadata[/]")
        cfg.downloaded_file().unlink(missing_ok=True)
        cfg.scraped_file().unlink(missing_ok=True)
        console.print("[yellow]Reset download history[/]")

    if not skip_scrape:
        from scraper.fyp_scraper import scrape_fyp

        config = cfg.load_config()
        if count is not None:
            scroll_count = max(33, count)
            config["fyp_scroll_count"] = scroll_count
            cfg.save_config(config)

        console.print("[cyan]Scraping FYP...[/]")
        videos = await scrape_fyp()
        console.print(f"[green]Scraped {len(videos)} new videos[/]")
    else:
        qf = cfg.queue_file()
        if not qf.exists():
            console.print("[red]No queue file found. Run without --skip-scrape first.[/]")
            return
        videos = json.loads(qf.read_text(encoding="utf-8"))
        console.print(f"[yellow]Using existing queue: {len(videos)} videos[/]")

    # Filter by author if requested
    if author:
        videos = [v for v in videos if v.get("author") == author]
        if not videos:
            console.print(f"[red]No videos found for @{author}[/]")
            return
        console.print(f"[cyan]Filtered to {len(videos)} videos by @{author}[/]")

    # Trim to requested count after scraping
    if count is not None and not skip_scrape and len(videos) > count:
        videos = videos[:count]
        cfg.queue_file().parent.mkdir(parents=True, exist_ok=True)
        tmp = cfg.queue_file().with_suffix(".json.tmp")
        tmp.write_text(json.dumps(videos, indent=2, ensure_ascii=False), encoding="utf-8")
        tmp.replace(cfg.queue_file())
        console.print(f"[yellow]Trimmed to {len(videos)} videos[/]")

    from downloader.cobalt_download import download_all

    console.print("[cyan]Downloading videos...[/]")
    downloaded = await download_all()
    console.print(f"[green]Downloaded {downloaded} videos[/]")

    from viewer.generate_archive import main as gen_viewer

    gen_viewer()
    console.print("[green]Viewer updated[/]")


@cli.command()
@click.option("--shuffle", "-s", is_flag=True, help="Shuffle video order")
@click.option("--limit", "-n", default=0, type=int, help="Max videos to play (0=all)")
@click.option("--author", "-a", default=None, type=str, help="Filter by creator username")
def play(shuffle: bool, limit: int, author: str | None) -> None:
    """Play downloaded videos in a terminal player."""
    videos = _load_downloaded()
    if not videos:
        console.print("[red]No downloaded videos found. Run `tt download` first.[/]")
        return

    playlist = list(videos.values())
    if author:
        playlist = [v for v in playlist if v.get("author") == author]
        if not playlist:
            console.print(f"[red]No videos found for @{author}[/]")
            return
    if shuffle:
        random.shuffle(playlist)
    if limit > 0:
        playlist = playlist[:limit]

    console.print(f"[cyan]Playing {len(playlist)} videos[/]")
    _play_in_mpv(playlist)


def _play_in_mpv(playlist: list[dict[str, Any]]) -> None:
    """Play videos with mpv using IPC socket for controls."""
    files: list[tuple[str, dict[str, Any]]] = []
    for v in playlist:
        vf = _find_video_file(v["id"])
        if vf:
            files.append((str(vf), v))

    if not files:
        console.print("[red]No video files found on disk[/]")
        return

    if IS_WINDOWS:
        ipc_path = Path("\\\\.\\pipe\\mpv-ipc-" + tempfile.mktemp(suffix=""))
    else:
        ipc_path = Path(tempfile.mktemp(suffix=".sock"))

    console.print()
    console.print("[bold magenta]╔══════════════════════════════════════════════════╗[/]")
    console.print("[bold magenta]║          OFFLINE TIKTOK PLAYER                  ║[/]")
    console.print("[bold magenta]╚══════════════════════════════════════════════════╝[/]")
    console.print()
    for i, (_fpath, meta) in enumerate(files):
        author = meta.get("author", "unknown")
        desc = (meta.get("description") or "")[:50]
        console.print(f"  {i+1}. @{author} — {desc}")
    console.print()
    console.print("[dim]Controls (press in mpv window):[/]")
    console.print("[dim]  SPACE     pause/resume[/]")
    console.print("[dim]  RIGHT     next video[/]")
    console.print("[dim]  LEFT      previous video[/]")
    console.print("[dim]  UP/DOWN   volume +/-[/]")
    console.print("[dim]  ]         speed +0.25x[/]")
    console.print("[dim]  [         speed -0.25x[/]")
    console.print("[dim]  q         quit[/]")
    console.print("[dim]  f         fullscreen toggle[/]")
    console.print("[dim]  s         screenshot[/]")
    console.print()

    file_args = [fp for fp, _ in files]
    cmd = [
        "mpv",
        "--fullscreen",
        "--keep-open=no",
        "--save-position-on-quit=no",
        f"--input-ipc-server={ipc_path}",
        "--term-osd-bar",
        "--msg-level=all=error",
        *file_args,
    ]

    try:
        proc = subprocess.Popen(cmd, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        proc.wait()
    except KeyboardInterrupt:
        proc.terminate()
        proc.wait()
    finally:
        if not IS_WINDOWS:
            ipc_path.unlink(missing_ok=True)


@cli.command("list")
@click.option("--author", "-a", default=None, type=str, help="Filter by creator")
def list_videos(author: str | None) -> None:
    """List downloaded videos."""
    videos = _load_downloaded()
    if not videos:
        console.print("[yellow]No downloaded videos[/]")
        return

    items = list(videos.values())
    if author:
        items = [v for v in items if v.get("author") == author]

    table = Table(title=f"Downloaded Videos ({len(items)})")
    table.add_column("#", style="dim", width=4)
    table.add_column("Author", style="cyan")
    table.add_column("Description", max_width=50)
    table.add_column("Likes", style="green", justify="right")
    table.add_column("Size", style="yellow", justify="right")

    for i, v in enumerate(sorted(items, key=lambda x: x.get("author", "")), 1):
        vf = _find_video_file(v["id"])
        size = f"{vf.stat().st_size / 1024 / 1024:.1f}M" if vf else "missing"
        desc = (v.get("description") or "")[:50]
        table.add_row(
            str(i),
            f"@{v.get('author', '?')}",
            desc,
            str(v.get("likes", 0)),
            size,
        )

    console.print(table)


@cli.command()
@click.option("--query", "-q", prompt="Search", help="Search term")
def search(query: str) -> None:
    """Search downloaded videos."""
    videos = _load_downloaded()
    query_lower = query.lower()
    results = [
        v for v in videos.values()
        if query_lower in (v.get("description") or "").lower()
        or query_lower in (v.get("author") or "").lower()
        or query_lower in (v.get("author_name") or "").lower()
    ]
    if not results:
        console.print(f"[yellow]No results for '{query}'[/]")
        return

    console.print(f"[green]{len(results)} results for '{query}'[/]")
    for v in results:
        console.print(f"  @{v.get('author', '?')} — {(v.get('description') or '')[:60]}")


@cli.command()
@click.argument("urls", nargs=-1, required=True)
def link(urls: tuple[str, ...]) -> None:
    """Download video(s) from a URL. Supports TikTok, YouTube, Instagram, X, and more.

    \b
    Examples:
        tt link https://www.tiktok.com/@user/video/123
        tt link https://youtube.com/shorts/abc https://instagram.com/reel/xyz
    """
    asyncio.run(_link(urls))


async def _link(urls: tuple[str, ...]) -> None:
    from downloader.cobalt_download import download_url

    console.print(f"[cyan]Downloading {len(urls)} link(s)...[/]")
    success = 0
    for url in urls:
        ok = await download_url(url.strip())
        if ok:
            success += 1
    console.print(f"[green]Downloaded {success}/{len(urls)}[/]")

    if success:
        from viewer.generate_archive import main as gen_viewer
        gen_viewer()
        console.print("[green]Viewer updated[/]")


@cli.command()
def status() -> None:
    """Show library status."""
    videos = _load_downloaded()
    vdir = cfg.videos_dir()
    total_size = 0
    if vdir.exists():
        total_size = sum(f.stat().st_size for f in vdir.iterdir() if f.is_file())

    console.print("[bold]Library Status[/]")
    console.print(f"  Videos: {len(videos)}")
    console.print(f"  Size:   {total_size / 1024 / 1024:.1f} MB")
    console.print(f"  Path:   {cfg.library_root()}")

    qf = cfg.queue_file()
    if qf.exists():
        queue = json.loads(qf.read_text(encoding="utf-8"))
        console.print(f"  Queue:  {len(queue)} pending")


# ── History ────────────────────────────────────────────────────────────────


@cli.command()
def history() -> None:
    """Show all previously downloaded videos with dates."""
    mdir = cfg.metadata_dir()
    if not mdir.exists():
        console.print("[yellow]No history found[/]")
        return

    items: list[dict[str, Any]] = []
    for meta_file in mdir.glob("*.json"):
        try:
            data = json.loads(meta_file.read_text(encoding="utf-8"))
            if data.get("id"):
                items.append(data)
        except (json.JSONDecodeError, KeyError):
            continue

    if not items:
        console.print("[yellow]No history found[/]")
        return

    def _sort_key(v: dict[str, Any]) -> str:
        return str(v.get("timestamp", ""))

    items.sort(key=_sort_key, reverse=True)

    table = Table(title=f"Download History ({len(items)} videos)")
    table.add_column("#", style="dim", width=4)
    table.add_column("Date", style="green", width=12)
    table.add_column("Author", style="cyan")
    table.add_column("Description", max_width=50)
    table.add_column("Likes", style="magenta", justify="right")
    table.add_column("On Disk", justify="center")

    for i, v in enumerate(items, 1):
        ts = str(v.get("timestamp", ""))[:10]
        desc = (v.get("description") or "")[:50]
        on_disk = "✓" if _find_video_file(v["id"]) else "✗"
        table.add_row(
            str(i),
            ts,
            f"@{v.get('author', '?')}",
            desc,
            str(v.get("likes", 0)),
            on_disk,
        )

    console.print(table)


# ── Remove ─────────────────────────────────────────────────────────────────


@cli.command()
@click.argument("video_id")
def remove(video_id: str) -> None:
    """Delete a video from the library by its ID."""
    vdir = cfg.videos_dir()
    mdir = cfg.metadata_dir()

    # Find and delete video file(s)
    deleted_files = 0
    if vdir.exists():
        for ext in ("mp4", "webm", "mkv"):
            for f in vdir.glob(f"*_{video_id}.{ext}"):
                f.unlink()
                deleted_files += 1

    # Delete metadata
    meta = mdir / f"{video_id}.json"
    meta_deleted = meta.exists()
    if meta_deleted:
        meta.unlink()

    # Remove from downloaded tracking
    from downloader.cobalt_download import load_downloaded, save_downloaded
    dl = load_downloaded()
    if video_id in dl:
        dl.discard(video_id)
        save_downloaded(dl)

    if deleted_files or meta_deleted:
        console.print(f"[green]Removed {video_id}[/]")
        from viewer.generate_archive import main as gen_viewer
        gen_viewer()
        console.print("[green]Viewer updated[/]")
    else:
        console.print(f"[yellow]Video {video_id} not found[/]")


# ── Update ─────────────────────────────────────────────────────────────────


@cli.command()
@click.option("-n", "--count", default=None, type=int, help="Number of videos to download")
def update(count: int | None) -> None:
    """Re-scrape FYP and download only new videos."""
    asyncio.run(_update(count))


async def _update(count: int | None) -> None:
    from scraper.fyp_scraper import scrape_fyp
    from downloader.cobalt_download import download_all

    console.print("[cyan]Re-scraping FYP for new videos...[/]")
    config = cfg.load_config()
    if count is not None:
        scroll_count = max(33, count)
        config["fyp_scroll_count"] = scroll_count
        cfg.save_config(config)

    videos = await scrape_fyp()
    console.print(f"[green]Scraped {len(videos)} new videos[/]")

    if count and len(videos) > count:
        videos = videos[:count]

    console.print("[cyan]Downloading new videos...[/]")
    downloaded = await download_all()
    console.print(f"[green]Downloaded {downloaded} new videos[/]")

    from viewer.generate_archive import main as gen_viewer
    gen_viewer()
    console.print("[green]Viewer updated[/]")


# ── Import ─────────────────────────────────────────────────────────────────


@cli.command()
@click.argument("url_file", type=click.Path(exists=True))
def import_urls(url_file: str) -> None:
    """Bulk download from a text file of URLs (one per line).

    \b
    Example:
        tt import urls.txt
    """
    asyncio.run(_import_urls(url_file))


async def _import_urls(url_file: str) -> None:
    from downloader.cobalt_download import download_url

    path = Path(url_file)
    lines = path.read_text(encoding="utf-8").splitlines()
    urls = [line.strip() for line in lines if line.strip() and not line.strip().startswith("#")]

    if not urls:
        console.print("[yellow]No URLs found in file[/]")
        return

    console.print(f"[cyan]Importing {len(urls)} URL(s)...[/]")
    success = 0
    for i, url in enumerate(urls, 1):
        console.print(f"  [{i}/{len(urls)}] {url[:60]}...")
        ok = await download_url(url)
        if ok:
            success += 1

    console.print(f"[green]Downloaded {success}/{len(urls)}[/]")
    if success:
        from viewer.generate_archive import main as gen_viewer
        gen_viewer()
        console.print("[green]Viewer updated[/]")


# ── Stats ──────────────────────────────────────────────────────────────────


@cli.command()
def stats() -> None:
    """Show library statistics: per-author breakdown, total size."""
    videos = _load_downloaded()
    if not videos:
        console.print("[yellow]No downloaded videos[/]")
        return

    # Gather stats
    authors: dict[str, dict[str, Any]] = {}
    total_size = 0
    vdir = cfg.videos_dir()

    for v in videos.values():
        author = v.get("author", "unknown")
        if author not in authors:
            authors[author] = {"count": 0, "total_likes": 0, "size": 0, "name": v.get("author_name", "")}
        authors[author]["count"] += 1
        authors[author]["total_likes"] += v.get("likes", 0)

        vf = _find_video_file(v["id"])
        if vf:
            sz = vf.stat().st_size
            authors[author]["size"] += sz
            total_size += sz

    # Sort by count descending
    sorted_authors = sorted(authors.items(), key=lambda x: x[1]["count"], reverse=True)

    table = Table(title=f"Library Stats — {len(videos)} videos, {total_size / 1024 / 1024:.1f} MB")
    table.add_column("Author", style="cyan")
    table.add_column("Name", style="dim")
    table.add_column("Videos", style="green", justify="right")
    table.add_column("Total Likes", style="magenta", justify="right")
    table.add_column("Size", style="yellow", justify="right")

    for author, s in sorted_authors:
        size_str = f"{s['size'] / 1024 / 1024:.1f}M"
        table.add_row(
            f"@{author}",
            s["name"],
            str(s["count"]),
            str(s["total_likes"]),
            size_str,
        )

    console.print(table)

    # Top 5 by likes
    top_by_likes = sorted(videos.values(), key=lambda x: x.get("likes", 0), reverse=True)[:5]
    if top_by_likes:
        console.print()
        console.print("[bold]Top 5 by Likes[/]")
        for i, v in enumerate(top_by_likes, 1):
            console.print(f"  {i}. @{v.get('author', '?')} — {v.get('likes', 0):,} likes — {(v.get('description') or '')[:40]}")


# ── Export ─────────────────────────────────────────────────────────────────


@cli.command()
@click.argument("destination", type=click.Path())
@click.option("--zip", "as_zip", is_flag=True, help="Create a zip archive instead of copying")
def export(destination: str, as_zip: bool) -> None:
    """Export playlist to a directory or zip file.

    \b
    Examples:
        tt export /path/to/tt-offline
        tt export ~/Desktop/tt-offline.zip --zip
    """
    import zipfile

    dest = Path(destination)
    vdir = cfg.videos_dir()

    if not vdir.exists():
        console.print("[yellow]No videos to export[/]")
        return

    videos = list(vdir.glob("*.mp4")) + list(vdir.glob("*.webm")) + list(vdir.glob("*.mkv"))
    if not videos:
        console.print("[yellow]No video files found[/]")
        return

    if as_zip:
        console.print(f"[cyan]Creating zip with {len(videos)} videos...[/]")
        dest.parent.mkdir(parents=True, exist_ok=True)
        with zipfile.ZipFile(dest, "w", zipfile.ZIP_DEFLATED) as zf:
            for i, vf in enumerate(videos, 1):
                zf.write(vf, f"tt-offline/{vf.name}")
                if i % 10 == 0:
                    console.print(f"  [{i}/{len(videos)}] {vf.name}")
        console.print(f"[green]Exported to {dest}[/]")
    else:
        dest.mkdir(parents=True, exist_ok=True)
        console.print(f"[cyan]Copying {len(videos)} videos to {dest}...[/]")
        for i, vf in enumerate(videos, 1):
            shutil.copy2(vf, dest / vf.name)
            if i % 10 == 0:
                console.print(f"  [{i}/{len(videos)}] {vf.name}")
        console.print(f"[green]Exported {len(videos)} videos to {dest}[/]")


# ── Music (yt-dlp) ─────────────────────────────────────────────────────────


def _regenerate_music_index() -> None:
    from viewer.generate_archive import generate_music_html

    try:
        count = generate_music_html()
    except Exception as exc:
        console.print(f"[yellow]Music index update failed: {exc}[/]")
        return
    console.print(f"[green]Music index updated ({count} tracks)[/]")


@cli.command()
def reindex() -> None:
    """Rebuild the video viewer and music index from files on disk."""
    from viewer.generate_archive import main as gen_viewer

    gen_viewer()
    console.print("[green]Viewer and music index updated[/]")


@cli.command()
@click.argument("urls", nargs=-1, required=True)
@click.option("--format", "audio_format", default=None, help="Audio format (opus/mp3/m4a, default from config)")
@click.option("--playlist-items", "-I", default=None, help="Only these items, e.g. '1:10' or '1,3,7-10'")
def music(urls: tuple[str, ...], audio_format: str | None, playlist_items: str | None) -> None:
    """Download YouTube / YouTube Music playlist as audio via yt-dlp.

    \b
    Examples:
        tt music https://music.youtube.com/playlist?list=OLAK...
        tt music https://www.youtube.com/playlist?list=PL... -I 1:10
        tt music https://www.youtube.com/watch?v=abc --format mp3
    """
    from downloader.ytdlp_music import archive_file, check_ytdlp, download_playlist, music_root

    if not check_ytdlp():
        console.print("[red]yt-dlp not found. On NixOS add `yt-dlp` to packages.nix and rebuild.[/]")
        return
    extra: list[str] = []
    if audio_format:
        # override config format for this run: -x --audio-format <fmt>
        extra += ["--audio-format", audio_format]
    if playlist_items:
        extra += ["--playlist-items", playlist_items]
    out = music_root()
    console.print(f"[cyan]Music library: {out} (archive: {archive_file()})[/]")
    ok = 0
    try:
        for url in urls:
            console.print(f"[cyan]Downloading playlist: {url[:80]}...[/]")
            if download_playlist(url.strip(), extra or None):
                ok += 1
    finally:
        _regenerate_music_index()
    console.print(f"[green]Done {ok}/{len(urls)}[/]")


@cli.command()
@click.argument("urls", nargs=-1, required=True)
def spotify(urls: tuple[str, ...]) -> None:
    """Download Spotify playlist via spotDL (YouTube audio + tags).

    Requires `spotdl` + `deno` (both in packages.nix) and, for large
    playlists, your own Spotify client-id/secret:
    https://developer.spotify.com/dashboard

    \b
    Example:
        tt spotify https://open.spotify.com/playlist/37i9dQZF1DX...
    """
    from downloader.ytdlp_music import check_spotdl, download_spotify, music_root

    if not check_spotdl():
        console.print("[red]spotdl not found. On NixOS add `spotdl` to packages.nix and rebuild.[/]")
        return
    console.print(f"[cyan]Music library: {music_root()}[/]")
    console.print("[dim]Tip: for 403/rate-limits create your own Spotify app and pass "
                  "--client-id/--client-secret via `spotdl download --help`. "
                  "Install Deno if you see 'made for kids' YT-DLP errors.[/]")
    ok = 0
    try:
        for url in urls:
            if download_spotify(url.strip()):
                ok += 1
    finally:
        _regenerate_music_index()
    console.print(f"[green]Done {ok}/{len(urls)}[/]")


if __name__ == "__main__":
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(name)s %(levelname)s %(message)s")
    cli()

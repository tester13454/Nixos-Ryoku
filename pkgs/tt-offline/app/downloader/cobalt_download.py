"""Download queued TikTok posts through a local Cobalt instance."""

from __future__ import annotations

import asyncio
import json
import logging
import re
from pathlib import Path
from typing import Any

import httpx
from rich.progress import BarColumn, Progress, SpinnerColumn, TaskProgressColumn, TextColumn

import tt_config as cfg

_log = logging.getLogger(__name__)


def _read_json(path: Path, default: Any) -> Any:
    """Read a JSON file, returning *default* on missing/corrupt."""
    if not path.exists():
        return default
    try:
        return json.loads(path.read_text(encoding="utf-8"))
    except json.JSONDecodeError:
        return default


def load_downloaded() -> set[str]:
    """Return the set of already-downloaded video IDs."""
    return {str(value) for value in _read_json(cfg.downloaded_file(), [])}


def save_downloaded(downloaded: set[str]) -> None:
    """Persist the downloaded-ID set atomically."""
    lib = cfg.library_root()
    lib.mkdir(parents=True, exist_ok=True)
    df = cfg.downloaded_file()
    temporary = df.with_suffix(".json.tmp")
    temporary.write_text(json.dumps(sorted(downloaded), indent=2), encoding="utf-8")
    temporary.replace(df)


def ensure_dirs() -> None:
    """Create library subdirectories if they don't exist."""
    cfg.videos_dir().mkdir(parents=True, exist_ok=True)
    cfg.metadata_dir().mkdir(parents=True, exist_ok=True)


def safe_filename(filename: str, fallback: str) -> str:
    """Sanitise a filename to contain only safe characters."""
    name = Path(filename).name
    name = re.sub(r"[^A-Za-z0-9._-]+", "_", name).strip("._")
    return name or fallback


async def _get_file(http: httpx.AsyncClient, url: str) -> bytes:
    """Download raw bytes from a URL."""
    response = await http.get(url)
    response.raise_for_status()
    return response.content


async def download_one(
    video: dict[str, Any],
    http: httpx.AsyncClient,
    config: dict[str, Any],
    downloaded: set[str],
) -> tuple[bool, str]:
    """Download a single video via Cobalt. Returns (success, label)."""
    video_id = str(video.get("id", "")).strip()
    author = str(video.get("author", "unknown"))
    url = str(video.get("url", "")).strip()
    if not video_id or not url or video_id in downloaded:
        return False, "skipped"

    retries = max(0, int(config.get("download_retries", 2)))
    headers = {"Accept": "application/json"}
    payload: dict[str, Any] = {
        "url": url,
        "videoQuality": config.get("video_quality", "1080"),
        "filenameStyle": config.get("filename_style", "pretty"),
    }
    vdir = cfg.videos_dir()
    mdir = cfg.metadata_dir()

    for attempt in range(retries + 1):
        try:
            response = await http.post(
                str(config["cobalt_url"]).rstrip("/"), json=payload, headers=headers
            )
            response.raise_for_status()
            data = response.json()
            status = data.get("status")
            if status == "error":
                raise RuntimeError(str(data.get("error", {}).get("code", "Cobalt error")))

            saved_files: list[str] = []
            if status in {"tunnel", "redirect"} and data.get("url"):
                filename = safe_filename(str(data.get("filename", "")), f"{video_id}.mp4")
                content = await _get_file(http, str(data["url"]))
                (vdir / filename).write_bytes(content)
                saved_files.append(filename)
            elif status == "picker":
                for index, item in enumerate(data.get("picker", [])):
                    if isinstance(item, dict) and item.get("type") == "video" and item.get("url"):
                        filename = f"{video_id}_{index}.mp4"
                        content = await _get_file(http, str(item["url"]))
                        (vdir / filename).write_bytes(content)
                        saved_files.append(filename)
            else:
                raise RuntimeError(f"Unsupported Cobalt response status: {status!r}")

            if not saved_files:
                raise RuntimeError("Cobalt returned no downloadable video files")
            metadata = {**video, "filename": saved_files[0], "files": saved_files}
            (mdir / f"{video_id}.json").write_text(
                json.dumps(metadata, indent=2, ensure_ascii=False), encoding="utf-8"
            )
            downloaded.add(video_id)
            return True, f"@{author}"
        except (httpx.HTTPError, ValueError, RuntimeError, KeyError) as error:
            if attempt >= retries:
                return False, f"@{author}: {error}"
            await asyncio.sleep(2**attempt)
    return False, f"@{author}: failed"


async def download_all() -> int:
    """Download all pending videos from the queue. Returns count of successful downloads."""
    config = cfg.load_config()
    ensure_dirs()
    queue = _read_json(cfg.queue_file(), [])
    if not isinstance(queue, list):
        raise ValueError("scraper/fyp_queue.json must contain a list")
    downloaded = load_downloaded()
    pending = [
        item
        for item in queue
        if isinstance(item, dict) and str(item.get("id", "")) not in downloaded
    ]
    to_download = pending

    if not to_download:
        _log.info("Nothing to download")
        return 0

    success_count = 0
    timeout = httpx.Timeout(float(config.get("request_timeout_seconds", 60)))

    with Progress(
        SpinnerColumn(),
        TextColumn("[bold blue]{task.description}"),
        BarColumn(),
        TaskProgressColumn(),
        TextColumn("•"),
        TextColumn("[green]{task.fields[done]}[/] done, [red]{task.fields[failed]}[/] failed"),
    ) as progress:
        task = progress.add_task("Downloading", total=len(to_download), done=0, failed=0)
        async with httpx.AsyncClient(timeout=timeout, follow_redirects=True) as http:
            for index, video in enumerate(to_download):
                author = str(video.get("author", "?"))
                progress.update(task, description=f"@{author}")
                ok, msg = await download_one(video, http, config, downloaded)
                if ok:
                    success_count += 1
                    save_downloaded(downloaded)
                    progress.update(task, done=success_count)
                else:
                    progress.update(
                        task, failed=progress.tasks[task].fields["failed"] + 1
                    )
                progress.advance(task)
                if index + 1 < len(to_download):
                    await asyncio.sleep(
                        max(0, float(config.get("download_delay_seconds", 3)))
                    )

    _log.info("Downloaded %d new videos", success_count)
    return success_count


async def download_url(url: str) -> bool:
    """Download a single URL via Cobalt. Returns True on success."""
    import hashlib
    from datetime import datetime, timezone

    config = cfg.load_config()
    ensure_dirs()
    vdir = cfg.videos_dir()
    mdir = cfg.metadata_dir()
    downloaded = load_downloaded()

    # Generate a stable ID from the URL
    video_id = hashlib.sha256(url.encode()).hexdigest()[:16]

    # Skip if already downloaded
    existing = list(vdir.glob(f"*_{video_id}.*"))
    if existing:
        _log.info("Already downloaded: %s", url)
        return False

    headers = {"Accept": "application/json"}
    payload: dict[str, Any] = {
        "url": url,
        "videoQuality": config.get("video_quality", "1080"),
        "filenameStyle": config.get("filename_style", "pretty"),
    }

    retries = max(0, int(config.get("download_retries", 2)))
    timeout = httpx.Timeout(float(config.get("request_timeout_seconds", 60)))

    async with httpx.AsyncClient(timeout=timeout, follow_redirects=True) as http:
        for attempt in range(retries + 1):
            try:
                response = await http.post(
                    str(config["cobalt_url"]).rstrip("/"), json=payload, headers=headers
                )
                response.raise_for_status()
                data = response.json()
                status = data.get("status")
                if status == "error":
                    code = data.get("error", {}).get("code", "Cobalt error")
                    _log.error("Cobalt error for %s: %s", url, code)
                    return False

                saved_files: list[str] = []
                if status in {"tunnel", "redirect"} and data.get("url"):
                    cobalt_name = str(data.get("filename", ""))
                    ext = Path(cobalt_name).suffix or ".mp4"
                    filename = f"link_{video_id}{ext}"
                    content = await _get_file(http, str(data["url"]))
                    (vdir / filename).write_bytes(content)
                    saved_files.append(filename)
                elif status == "picker":
                    for index, item in enumerate(data.get("picker", [])):
                        if isinstance(item, dict) and item.get("type") == "video" and item.get("url"):
                            filename = f"link_{video_id}_{index}.mp4"
                            content = await _get_file(http, str(item["url"]))
                            (vdir / filename).write_bytes(content)
                            saved_files.append(filename)
                else:
                    _log.error("Unsupported response status: %r", status)
                    return False

                if not saved_files:
                    _log.error("No downloadable files returned")
                    return False

                # Save metadata
                metadata = {
                    "id": video_id,
                    "url": url,
                    "author": "link",
                    "author_name": "",
                    "description": url,
                    "likes": 0,
                    "filename": saved_files[0],
                    "files": saved_files,
                    "timestamp": datetime.now(timezone.utc).isoformat(),
                }
                (mdir / f"{video_id}.json").write_text(
                    json.dumps(metadata, indent=2, ensure_ascii=False), encoding="utf-8"
                )
                downloaded.add(video_id)
                save_downloaded(downloaded)
                _log.info("Downloaded: %s", url)
                return True

            except (httpx.HTTPError, ValueError, RuntimeError, KeyError) as error:
                if attempt >= retries:
                    _log.error("Failed to download %s: %s", url, error)
                    return False
                await asyncio.sleep(2**attempt)

    return False


if __name__ == "__main__":
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(name)s %(levelname)s %(message)s")
    asyncio.run(download_all())

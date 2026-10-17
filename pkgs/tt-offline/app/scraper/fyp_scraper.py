"""Capture new TikTok FYP metadata into a download queue."""

from __future__ import annotations

import asyncio
import json
import logging
import random
from datetime import datetime, timezone
from pathlib import Path
from typing import Any

from playwright.async_api import Response
from playwright_stealth import Stealth

import tt_config as cfg

_log = logging.getLogger(__name__)

VIEWPORTS: list[dict[str, int]] = [
    {"width": 1920, "height": 1080},
    {"width": 1366, "height": 768},
    {"width": 1536, "height": 864},
    {"width": 1440, "height": 900},
    {"width": 1280, "height": 720},
]

USER_AGENTS: list[str] = [
    # Chrome — Windows
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36",
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/129.0.0.0 Safari/537.36",
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/128.0.0.0 Safari/537.36",
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/127.0.0.0 Safari/537.36",
    # Chrome — macOS
    "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
    "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36",
    "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/129.0.0.0 Safari/537.36",
    # Chrome — Linux
    "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
    "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36",
    "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/129.0.0.0 Safari/537.36",
    # Firefox — Windows
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:133.0) Gecko/20100101 Firefox/133.0",
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:132.0) Gecko/20100101 Firefox/132.0",
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:131.0) Gecko/20100101 Firefox/131.0",
    # Firefox — macOS
    "Mozilla/5.0 (Macintosh; Intel Mac OS X 10.15; rv:133.0) Gecko/20100101 Firefox/133.0",
    "Mozilla/5.0 (Macintosh; Intel Mac OS X 10.15; rv:132.0) Gecko/20100101 Firefox/132.0",
    # Firefox — Linux
    "Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0",
    "Mozilla/5.0 (X11; Linux x86_64; rv:132.0) Gecko/20100101 Firefox/132.0",
    # Edge
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.0.0",
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36 Edg/130.0.0.0",
    # Safari — macOS
    "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.2 Safari/605.1.15",
    "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.6 Safari/605.1.15",
]

STEALTH_JS: str = """
Object.defineProperty(navigator, 'webdriver', { get: () => undefined });
Object.defineProperty(navigator, 'plugins', { get: () => [1, 2, 3, 4, 5] });
Object.defineProperty(navigator, 'languages', { get: () => ['en-US', 'en'] });
window.chrome = { runtime: {} };
"""

SAMESITE_MAP: dict[str | None, str | None] = {
    "no_restriction": "None",
    "lax": "Lax",
    "strict": "Strict",
    None: None,
}


def _load_id_file(path: Path) -> set[str]:
    """Load a JSON list of string IDs from a file."""
    if not path.exists():
        return set()
    try:
        values = json.loads(path.read_text(encoding="utf-8"))
        return {str(value) for value in values}
    except (json.JSONDecodeError, TypeError):
        return set()


def load_seen_ids() -> set[str]:
    """Return all previously seen video IDs (downloaded + scraped)."""
    return _load_id_file(cfg.downloaded_file()) | _load_id_file(cfg.scraped_file())


def parse_cookies(cookie_header: str) -> list[dict[str, str]]:
    """Convert a browser Cookie header string into Playwright cookie dicts."""
    cookies: list[dict[str, str]] = []
    for part in cookie_header.split(";"):
        name, separator, value = part.strip().partition("=")
        if separator and name:
            cookies.append({
                "name": name,
                "value": value,
                "domain": ".tiktok.com",
                "path": "/",
            })
    return cookies


def _normalize_cookie(raw: dict[str, Any]) -> dict[str, Any]:
    """Convert a Cookie-Editor JSON cookie into a Playwright cookie."""
    cookie: dict[str, Any] = {
        "name": str(raw["name"]),
        "value": str(raw["value"]),
        "domain": str(raw.get("domain", ".tiktok.com")),
        "path": raw.get("path", "/"),
    }
    if raw.get("httpOnly"):
        cookie["httpOnly"] = True
    if raw.get("secure"):
        cookie["secure"] = True
    expires = raw.get("expirationDate") or raw.get("expires")
    if expires and not raw.get("session"):
        cookie["expires"] = float(expires)
    same_site = raw.get("sameSite")
    if same_site in SAMESITE_MAP:
        mapped = SAMESITE_MAP[same_site]
        if mapped is not None:
            cookie["sameSite"] = mapped
    return cookie


def load_cookies() -> list[dict[str, Any]]:
    """Load Cookie-Editor JSON or a copied Cookie header from disk."""
    raw = cfg.cookies_file().read_text(encoding="utf-8").strip()
    try:
        data = json.loads(raw)
    except json.JSONDecodeError:
        return parse_cookies(raw)
    if not isinstance(data, list):
        raise ValueError("scraper/cookies.json must contain a JSON array or cookie header text")
    return [_normalize_cookie(c) for c in data]


def _items_from_response(data: dict[str, Any]) -> list[dict[str, Any]]:
    """Extract video item dicts from a TikTok API response."""
    candidates = [data.get("itemList")]
    nested = data.get("data")
    if isinstance(nested, dict):
        candidates.extend([nested.get("itemList"), nested.get("data")])
    for items in candidates:
        if isinstance(items, list):
            return [item for item in items if isinstance(item, dict)]
    return []


def _is_ad(item: dict[str, Any]) -> bool:
    """Detect TikTok ads/sponsored content."""
    if item.get("isAd") or item.get("isAdvertisement"):
        return True
    if item.get("adMarketingType") or item.get("adMarketingTypeStr"):
        return True
    if item.get("sponsored") or item.get("isSponsored"):
        return True
    if item.get("CreativeType") or item.get("isTop"):
        return True
    author = item.get("author") or {}
    if isinstance(author, dict) and author.get("sponsor"):
        return True
    return False


def _video_from_item(item: dict[str, Any]) -> dict[str, Any] | None:
    """Parse a single TikTok API item into a video metadata dict. Returns None for ads."""
    if _is_ad(item):
        return None
    video_id = str(item.get("id", "")).strip()
    author_data = item.get("author") or {}
    stats = item.get("stats") or {}
    if not video_id or not isinstance(author_data, dict) or not isinstance(stats, dict):
        return None
    author = str(author_data.get("uniqueId") or "unknown")
    return {
        "id": video_id,
        "url": f"https://www.tiktok.com/@{author}/video/{video_id}",
        "author": author,
        "author_name": str(author_data.get("nickname") or ""),
        "description": str(item.get("desc") or ""),
        "likes": stats.get("diggCount", 0),
        "comments": stats.get("commentCount", 0),
        "shares": stats.get("shareCount", 0),
        "timestamp": datetime.now(timezone.utc).isoformat(),
    }


def _write_json(path: Path, value: Any) -> None:
    """Write JSON atomically (write-to-tmp then rename)."""
    path.parent.mkdir(parents=True, exist_ok=True)
    temporary = path.with_suffix(path.suffix + ".tmp")
    temporary.write_text(json.dumps(value, indent=2, ensure_ascii=False), encoding="utf-8")
    temporary.replace(path)


async def _human_like_scroll(page: Any, _scroll_index: int) -> None:
    """Scroll with human-like randomness: variable distance, pauses, small mouse drifts."""
    distance = random.randint(400, 1200)
    await page.mouse.wheel(0, distance)
    await asyncio.sleep(random.uniform(1.5, 4.0))

    if random.random() < 0.3:
        x = random.randint(100, 800)
        y = random.randint(100, 500)
        await page.mouse.move(x, y, steps=random.randint(5, 15))
        await asyncio.sleep(random.uniform(0.3, 0.8))

    if random.random() < 0.15:
        await asyncio.sleep(random.uniform(3.0, 6.0))


async def scrape_fyp() -> list[dict[str, Any]]:
    """Open TikTok, capture FYP API responses, and write the new queue."""
    config = cfg.load_config()
    seen_ids = load_seen_ids()
    videos_by_id: dict[str, dict[str, Any]] = {}
    ads_counter = [0]

    cfg.warn_state_sensitivity()

    viewport = random.choice(VIEWPORTS)
    user_agent = random.choice(USER_AGENTS)

    from playwright.async_api import async_playwright

    async with Stealth().use_async(async_playwright()) as pw:
        browser = await pw.chromium.launch(
            headless=True,
            args=[
                "--disable-blink-features=AutomationControlled",
                "--no-first-run",
                "--no-default-browser-check",
                f"--window-size={viewport['width']},{viewport['height']}",
            ],
        )
        context_kwargs: dict[str, Any] = {
            "viewport": viewport,
            "user_agent": user_agent,
            "locale": "en-US",
            "timezone_id": "America/New_York",
        }
        sf = cfg.state_file()
        if sf.exists():
            context_kwargs["storage_state"] = str(sf)
        context = await browser.new_context(**context_kwargs)

        await context.add_init_script(STEALTH_JS)

        if not sf.exists():
            if not cfg.cookies_file().exists():
                await browser.close()
                raise FileNotFoundError(
                    "Missing scraper/cookies.json; export your logged-in TikTok cookies first"
                )
            context_cookies = load_cookies()
            await context.add_cookies(context_cookies)
            _log.info("Injected %d cookies", len(context_cookies))

        page = await context.new_page()

        async def on_response(response: Response) -> None:
            url = response.url.lower()
            if not any(key in url for key in ("item_list", "recommend", "foryou", "fyp")):
                return
            try:
                data = await response.json()
            except Exception:
                return
            if not isinstance(data, dict):
                return
            for item in _items_from_response(data):
                if _is_ad(item):
                    ads_counter[0] += 1
                    continue
                video = _video_from_item(item)
                if video and video["id"] not in seen_ids:
                    videos_by_id.setdefault(video["id"], video)

        page.on("response", on_response)

        _log.info("Navigating to TikTok FYP...")
        try:
            await page.goto("https://www.tiktok.com/foryou", wait_until="domcontentloaded", timeout=30000)
        except Exception as exc:
            _log.warning("Navigation warning: %s", exc)

        await asyncio.sleep(random.uniform(3.0, 5.0))

        title = await page.title()
        _log.info("Page title: %s", title)

        scroll_count = int(config.get("fyp_scroll_count", 15))
        for index in range(scroll_count):
            await _human_like_scroll(page, index)
            _log.info("Scroll %d/%d: %d new videos", index + 1, scroll_count, len(videos_by_id))

        await context.storage_state(path=str(sf))
        await browser.close()

    videos = list(videos_by_id.values())
    qf = cfg.queue_file()
    _write_json(qf, videos)

    existing_scraped = _load_id_file(cfg.scraped_file())
    new_ids = [v["id"] for v in videos if v["id"] not in existing_scraped]
    if new_ids:
        _write_json(cfg.scraped_file(), sorted(existing_scraped | set(new_ids)))

    _log.info("Captured %d new videos (%d ads filtered) -> %s", len(videos), ads_counter[0], qf)
    return videos


if __name__ == "__main__":
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(name)s %(levelname)s %(message)s")
    asyncio.run(scrape_fyp())

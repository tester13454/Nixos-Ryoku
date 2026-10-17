# Offline TikTok — Feasibility Research

**Date:** 2026-08-26  
**Status:** Research / Planning (no code written yet)  
**User context:** PC (TikTok web), has Cobalt self-hosted via Podman

---

## 1. Executive Summary

Building an automatic "offline TikTok" that **pulls from your FYP** is **very feasible**. The pipeline:

1. **Playwright script** logs into TikTok, scrolls your FYP, intercepts video URLs from API responses
2. **Cobalt API** (already running) downloads each video — watermark-free
3. **HTML viewer or mpv** plays them locally

You already have Cobalt. The missing piece is a scheduled FYP scraper — which is ~50 lines of Playwright code.

TikTok's built-in offline feature is **mobile-only, PC web doesn't have it**, and it only downloads random FYP videos (no choice, no organization).

---

## 2. Your Existing Infrastructure: Cobalt

### Cobalt API (Already Running)

```
POST http://localhost:9000/
Content-Type: application/json

{
  "url": "https://www.tiktok.com/@user/video/1234567890",
  "videoQuality": "720",
  "filenameStyle": "pretty"
}
```

**TikTok support confirmed:** watermark-free downloads, slideshow extraction, H.265 option, full original audio.

### Cobalt vs yt-dlp

| Factor | Cobalt (self-hosted) | yt-dlp |
|--------|---------------------|--------|
| Already installed | Yes (Podman) | No |
| TikTok support | Good (watermark-free) | Excellent (more formats) |
| API available | Yes (REST) | CLI only |
| Cookie/auth support | Optional | Yes (`--cookies-from-browser`) |

**Verdict:** Use Cobalt. yt-dlp as fallback if Cobalt's resolver breaks.

---

## 3. Automated FYP Sourcing (The Key Piece)

### 3.1 How It Works

TikTok's FYP is personalized per account. To scrape it:

1. **Your session cookies** — `sessionid`, `msToken`, `ttwid` from your logged-in browser
2. **Browser-based scraping** — TikTok is an SPA, plain HTTP requests return empty shells
3. **Your residential IP** — TikTok serves personalized FYP only to IPs matching your region

### 3.2 Recommended: Playwright Script (Free, Self-Hosted)

Launch a browser, inject your cookies, scroll FYP, intercept the API responses:

```python
from playwright.async_api import async_playwright
import json, asyncio

async def scrape_fyp():
    async with async_playwright() as p:
        browser = await p.chromium.launch(headless=False)
        context = await browser.new_context()
        
        # Inject your TikTok cookies (export from browser DevTools)
        await context.add_cookies([
            {"name": "sessionid", "value": "YOUR_SESSION_ID", 
             "domain": ".tiktok.com", "path": "/"},
            {"name": "msToken", "value": "YOUR_MS_TOKEN", 
             "domain": ".tiktok.com", "path": "/"},
        ])
        
        page = await context.new_page()
        videos = []
        
        async def handle_response(response):
            if "item_list" in response.url or "recommend" in response.url:
                try:
                    data = await response.json()
                    for item in data.get("itemList", []):
                        videos.append({
                            "id": item["id"],
                            "url": f"https://www.tiktok.com/@{item['author']['uniqueId']}/video/{item['id']}",
                            "author": item["author"]["uniqueId"],
                            "desc": item.get("desc", ""),
                            "likes": item.get("stats", {}).get("diggCount", 0),
                        })
                except:
                    pass
        
        page.on("response", handle_response)
        await page.goto("https://www.tiktok.com/foryou")
        
        # Scroll to load more FYP videos
        for _ in range(10):
            await page.mouse.wheel(0, 1000)
            await page.wait_for_timeout(2000)
        
        await browser.close()
        return videos

# Save to queue for download
videos = asyncio.run(scrape_fyp())
with open("download_queue.json", "w") as f:
    json.dump(videos, f, indent=2)
```

**Why this works for your setup:**
- Runs on your machine → your residential IP → TikTok sees a real user
- No paid services, no proxy needed
- Can run headless in a Podman container
- Scheduled via cron/systemd timer

### 3.3 Cookie Management

**How to get cookies:**
1. Open TikTok in Firefox/Chrome, log in
2. Open DevTools → Application → Cookies → tiktok.com
3. Copy `sessionid`, `msToken`, `ttwid` values

**How long they last:** Weeks to months. Re-export if you get empty responses.

**Playwright storage state** (better approach):
```python
# Save full browser state (cookies + localStorage)
await context.storage_state(path="tiktok_state.json")

# Reload it next time
context = await browser.new_context(storage_state="tiktok_state.json")
```

### 3.4 Alternative: TikTok-Api (Python Library)

**Repo:** [davidteather/TikTok-Api](https://github.com/davidteather/TikTok-Api) (6.5k stars)

```python
from TikTokApi import TikTokApi
import asyncio, os

async def get_fyp():
    async with TikTokApi() as api:
        await api.create_sessions(
            ms_tokens=[os.environ.get("ms_token")],
            num_sessions=1, sleep_after=3,
            browser="chromium"
        )
        async for video in api.for_you.videos(count=30):
            print(video.id, video.author.username)

asyncio.run(get_fyp())
```

**Pros:** Clean API, structured data  
**Cons:** Fragile (TikTok changes API often), `EmptyResponseException` common

### 3.5 Alternative: Apify FYP Scraper (Paid, Most Reliable)

**Actor:** `romy/tiktok-for-you-scraper` — $8/1k videos

Uses your `sessionid` cookie, calls the same mobile API the app uses. Most reliable but costs money.

---

## 4. Download Pipeline

### 4.1 Full Automated Pipeline

```
┌──────────────────────────────────┐
│  Playwright FYP Scraper          │
│  (scheduled via cron)            │
│  - Opens TikTok with cookies     │
│  - Scrolls FYP for N minutes     │
│  - Intercepts video metadata     │
│  - Saves URLs to queue file      │
└──────────────┬───────────────────┘
               │ download_queue.json
               ▼
┌──────────────────────────────────┐
│  Download Script (Python)        │
│  - Reads queue.json              │
│  - Calls Cobalt API for each URL │
│  - Saves MP4 to library/         │
│  - Skips already-downloaded      │
│  - Sleeps between requests       │
└──────────────┬───────────────────┘
               │ MP4 files + metadata.json
               ▼
┌──────────────────────────────────┐
│  Offline Viewer                  │
│  - HTML archive (open in browser)│
│  - or mpv/VLC playlist           │
└──────────────────────────────────┘
```

### 4.2 Download Script (Pseudocode)

```python
import json, httpx, asyncio, hashlib
from pathlib import Path

COBALT = "http://localhost:9000"
LIBRARY = Path("library")
DOWNLOADED = LIBRARY / "downloaded.json"

def already_downloaded():
    if DOWNLOADED.exists():
        return set(json.loads(DOWNLOADED.read_text()))
    return set()

async def download_one(url: str, http: httpx.AsyncClient, done: set):
    video_id = hashlib.md5(url.encode()).hexdigest()[:12]
    if video_id in done:
        return
    
    resp = await http.post(COBALT, json={
        "url": url,
        "videoQuality": "720",
        "filenameStyle": "pretty"
    })
    data = resp.json()
    
    if data["status"] == "tunnel":
        video = await http.get(data["url"])
        name = data.get("filename", f"{video_id}.mp4")
        (LIBRARY / name).write_bytes(video.content)
        done.add(video_id)
    elif data["status"] == "picker":
        for item in data.get("picker", []):
            if item["type"] == "video":
                video = await http.get(item["url"])
                (LIBRARY / item["url"].split("/")[-1]).write_bytes(video.content)
        done.add(video_id)

async def main():
    LIBRARY.mkdir(exist_ok=True)
    queue = json.loads(Path("download_queue.json").read_text())
    done = already_downloaded()
    
    async with httpx.AsyncClient(timeout=60) as http:
        for v in queue:
            await download_one(v["url"], http, done)
            await asyncio.sleep(2)  # rate limit
            DOWNLOADED.write_text(json.dumps(list(done)))

asyncio.run(main())
```

### 4.3 pybalt (Python Cobalt Wrapper)

**Repo:** [nichind/pybalt](https://github.com/nichind/pybalt) — 56 stars

```bash
pip install pybalt
cobalt "path/to/links.txt"  # batch download from URL list
```

Auto-detects your local Cobalt instance. Could replace custom download script entirely.

---

## 5. Existing Reference: TikTok-Archive-Builder

**Repo:** [volt72/TikTok-Archive-Builder](https://github.com/volt72/TikTok-Archive-Builder)

Does almost exactly what you want, but with yt-dlp instead of Cobalt:
- Downloads TikTok profile posts
- Saves thumbnails, metadata, comments
- **Builds a searchable offline `index.html` archive viewer**

Could adapt its HTML viewer to work with our Cobalt-downloaded videos.

---

## 6. Storage Estimates

| # Videos | Avg Duration | Quality | Size |
|----------|-------------|---------|------|
| 50 | 30 sec | 720p | ~500 MB |
| 100 | 30 sec | 720p | ~1 GB |
| 200 | 30 sec | 1080p | ~4 GB |
| 500 | 45 sec | 1080p | ~15 GB |

**Recommendation:** 720p — saves 40% storage, minimal quality difference on phone screens.

---

## 7. Player Options

| Option | Effort | Experience |
|--------|--------|------------|
| **mpv --shuffle library/*.mp4** | 0 min | Basic but works |
| **TikTok-Archive-Builder HTML viewer** | 30 min | Full archive with search, comments |
| **Custom HTML player** | 2-4 hours | TikTok-like vertical scroll |
| **VLC playlist** | 5 min | Familiar interface |

---

## 8. Key Challenges & Mitigations

| Challenge | Severity | Mitigation |
|-----------|----------|------------|
| **Cookie expiration** | MEDIUM | Save Playwright `storage_state`, re-export monthly |
| **TikTok anti-bot detection** | MEDIUM | Use your real IP (residential), random delays, not too aggressive |
| **Cobalt TikTok resolver breaks** | LOW | Cobalt is actively maintained; update Podman image |
| **FYP is personalized** | N/A | That's the point — scrape YOUR FYP specifically |
| **Storage fills up** | LOW | LRU eviction, quality selection, max library size |

---

## 9. Recommended Implementation Path

### Phase 1: Manual Test (15 min)
1. Verify Cobalt can download a TikTok video (curl test)
2. Confirm it plays locally

### Phase 2: FYP Scraper (1 hour)
1. Export TikTok cookies from your browser
2. Write Playwright script that scrolls FYP and intercepts video URLs
3. Run it once, confirm you get video metadata

### Phase 3: Download Pipeline (1 hour)
1. Script reads video URLs from FYP scraper output
2. Calls Cobalt API for each, saves to library/
3. Skips already-downloaded videos

### Phase 4: Schedule It (30 min)
1. Set up cron job or systemd timer to run FYP scraper daily
2. Download script runs after scraper completes
3. Library grows automatically

### Phase 5: Viewer (1-2 hours)
1. Use TikTok-Archive-Builder's HTML viewer, or
2. Build a simple vertical-scroll HTML player
3. Open in browser for offline viewing

---

## 10. Existing Projects

| Project | Relevance |
|---------|-----------|
| **[TikTok-Archive-Builder](https://github.com/volt72/TikTok-Archive-Builder)** | HTML archive viewer — reference for player UI |
| **[pybalt](https://github.com/nichind/pybalt)** | Python Cobalt wrapper — batch downloads |
| **[TikTok-Api](https://github.com/davidteather/TikTok-Api)** | FYP scraping via Python |
| **[tiktok-to-ytdlp](https://github.com/Dinoosauro/tiktok-to-ytdlp)** | URL collection from browser |
| **[Cobalt](https://github.com/imputnet/cobalt)** | Core download engine (already installed) |

---

## 11. Conclusion

**The automated FYP → offline pipeline is very doable:**

1. **Playwright** scrolls your FYP and captures video URLs (free, self-hosted)
2. **Cobalt** downloads them watermark-free (already running)
3. **HTML viewer** or **mpv** plays them locally

**No paid services needed.** The hardest part (Cobalt) is already done. The FYP scraper is ~50 lines of Playwright code. The download loop is straightforward HTTP calls. The viewer can be as simple as `mpv --shuffle`.

**The sweet spot:** A cron job that runs the FYP scraper daily, downloads new videos via Cobalt, and adds them to a growing offline library you can browse in your browser.

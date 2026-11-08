# TT-Offline — Complete Codebase Overview

> **Goal:** Automatically scrape your personal TikTok FYP, download the videos
> watermark-free via a self-hosted Cobalt instance, optionally compress them to
> AV1 for massive disk savings, and build an offline viewer you can browse in
> your browser or play in mpv — all scheduled via cron.

---

## Table of Contents

1. [What This Project Does](#1-what-this-project-does)
2. [Architecture at a Glance](#2-architecture-at-a-glance)
3. [Directory Layout](#3-directory-layout)
4. [Configuration](#4-configuration)
5. [Module-by-Module Deep Dive](#5-module-by-module-deep-dive)
   - 5.1 [Shared Config — `tt_config.py`](#51-shared-config--tt_configpy)
   - 5.2 [Scraper — `scraper/fyp_scraper.py`](#52-scraper--scraperfyp_scraperpy)
   - 5.3 [Downloader — `downloader/cobalt_download.py`](#53-downloader--downloadercobalt_downloadpy)
   - 5.4 [Viewer — `viewer/generate_archive.py`](#54-viewer--viewergenerate_archivepy)
   - 5.5 [Compressor — `compressor.py`](#55-compressor--compressorpy)
   - 5.6 [CLI — `cli.py`](#56-cli--clipy)
6. [Data Flow](#6-data-flow)
7. [Storage Layout](#7-storage-layout)
8. [Key Design Decisions](#8-key-design-decisions)
9. [Running It](#9-running-it)
10. [Testing](#10-testing)
11. [Troubleshooting](#11-troubleshooting)

---

## 1. What This Project Does

TikTok's web version has **no offline mode**. The mobile app has one, but it
only works on phones, downloads random FYP videos with no control, and gives you
no way to organize or browse them. This project fills that gap for desktop:

1. **Scrape** — A headless Chromium browser logs into TikTok with your cookies,
   scrolls your For You Page, and intercepts the API responses to capture video
   metadata (ID, author, description, likes, URL). Ads are filtered out.
2. **Download** — Each video URL is sent to a self-hosted
   [Cobalt](https://github.com/imputnet/cobalt) instance, which returns a
   watermark-free MP4. The file and its metadata are saved to disk.
3. **Compress** *(optional)* — Re-encodes downloaded videos to AV1 (or H.265 as
   fallback) with automatic downscaling. Saves 60–70% disk space.
4. **View** — An offline HTML page (dark theme, TikTok-style grid) and an mpv
   playlist are generated from the downloaded library. Search and filter by
   creator are built in.

The whole pipeline runs automatically via a daily cron job (Linux/macOS) or
scheduled task (Windows) so your library grows while you sleep.

**Cross-platform:** Works on Linux, macOS, and Windows. The core pipeline
(scrape, download, HTML viewer) is pure Python + httpx + Playwright — no
platform-specific code. mpv integration uses named pipes on Windows and Unix
sockets elsewhere. The Cobalt backend runs in Podman/Docker containers, so it
works on any OS with a container runtime.

---

## 2. Architecture at a Glance

```
┌──────────────────────────────────────────────────────────────────┐
│                           cli.py                                 │
│               (single entry point — Click CLI)                   │
│               imports tt_config as cfg everywhere                │
└────────┬──────────────────┬───────────────────┬─────────────────┘
         │                  │                   │
         ▼                  ▼                   ▼
┌─────────────────┐ ┌───────────────────┐ ┌──────────────────┐
│   scraper/      │ │   downloader/     │ │   viewer/        │
│   fyp_scraper   │ │   cobalt_download │ │   generate_      │
│                 │ │                   │ │   archive        │
│ Playwright +    │ │ httpx + Cobalt    │ │ HTML + M3U       │
│ stealth         │ │ REST API          │ │ generation       │
└────────┬────────┘ └────────┬──────────┘ └────────┬─────────┘
         │                   │                     │
         ▼                   ▼                     ▼
   fyp_queue.json     ~/Videos/tt-offline/    index.html + playlist.m3u
   (video metadata)   ├── videos/*.mp4        (written to both viewer/
                       ├── metadata/*.json     dir and library root)
                       ├── downloaded.json
                       ├── scraped.json
                       ├── index.html
                       └── playlist.m3u

                    ┌──────────────────┐
                    │   compressor.py  │  (optional post-download step)
                    │ ffmpeg → AV1/H.265│
                    └──────────────────┘
```

**Centralized configuration:** Every module imports `tt_config as cfg` for
paths and settings. No module hardcodes paths — `tt_config.py` is the single
source of truth.

---

## 3. Directory Layout

```
TT-Offline/                          # Project root
├── cli.py                           # Click CLI (download, play, list, search, status, compress, link)
├── tt_config.py                     # Shared config — paths, settings, warnings
├── compressor.py                    # AV1/H.265 re-encoder with downscale
├── setup.py                         # Cross-platform installer (python setup.py)
├── config.json                      # All tunable settings
├── requirements.txt                 # Python dependencies
├── cookies.json                     # TikTok cookies (root copy, convenience)
├── tt.sh                            # Bash wrapper (portable, uses script dir)
├── tt.cmd                           # Windows wrapper
├── .gitignore
│
├── scraper/
│   ├── __init__.py
│   ├── fyp_scraper.py               # Playwright FYP scraper (main logic)
│   ├── cookies.json                 # [gitignored] TikTok login cookies
│   ├── state.json                   # [gitignored] Playwright browser storage state
│   └── fyp_queue.json               # [gitignored] Scraped video metadata queue
│
├── downloader/
│   ├── __init__.py
│   └── cobalt_download.py           # Calls Cobalt API, saves MP4s + metadata
│
├── viewer/
│   ├── __init__.py
│   ├── generate_archive.py          # Builds index.html + playlist.m3u
│   ├── index.html                   # [generated] Offline browser viewer
│   └── playlist.m3u                 # [generated] mpv playlist
│
├── tests/
│   └── test_offline.py              # 28 unit tests
│
├── BUILD-GUIDE.md                   # Step-by-step build instructions
└── FEASIBILITY-RESEARCH.md          # Research & design document
```

**Runtime data lives outside the project** at `~/Videos/tt-offline/`:
```
~/Videos/tt-offline/
├── videos/          # Downloaded .mp4 files (tiktok_AUTHOR_ID.mp4)
├── metadata/        # One JSON per video (ID, author, stats, filename)
├── downloaded.json  # List of already-downloaded video IDs
├── scraped.json     # All video IDs ever scraped (for dedup)
├── index.html       # Copy of the viewer (for easy access)
└── playlist.m3u     # Copy of the mpv playlist (for easy access)
```

**Why `~/Videos/tt-offline/` instead of inside the project?** Keeping the
library outside the project means you can delete, reinstall, or version-control
the code without touching your downloaded videos. It also puts the videos where
other media tools expect them (`~/Videos/` is the XDG user Videos directory).

**Why are `cookies.json`, `state.json`, and `fyp_queue.json` gitignored?**
`cookies.json` contains your login session — committing it would leak your
TikTok account. `state.json` is browser state that expires. `fyp_queue.json`
is a transient scratch file that changes every run.

---

## 4. Configuration

`config.json` controls every tunable parameter. All paths are resolved through
`tt_config.py` (which expands `~` to your home directory).

| Key | Default | Why it exists |
|-----|---------|---------------|
| `cobalt_url` | `http://localhost:9000` | Points to your Cobalt instance. Default assumes it's local. Change if Cobalt runs on another machine or port. |
| `library_path` | `~/Videos/tt-offline` | Root directory for all downloaded content. Expanded via `Path.expanduser()`. Configurable if you want the library on a different drive. |
| `video_quality` | `"1080"` | Cobalt quality parameter. 1080p gives best quality; the compressor can downscale to 720p later. |
| `filename_style` | `"pretty"` | Cobalt naming convention. "pretty" gives human-readable filenames instead of hash strings. |
| `fyp_scroll_count` | `100` | How many times to scroll the FYP. 100 scrolls yields a good pool of videos. More scrolls = more videos but longer scrape time and more detection risk. |
| `download_delay_seconds` | `3` | Pause between downloads. Prevents hammering Cobalt too fast, which could trigger rate limits or look like bot traffic to upstream services. |
| `request_timeout_seconds` | `60` | HTTP timeout. Cobalt can take a few seconds to resolve TikTok URLs, and video files can be large. 60s gives enough headroom. |
| `download_retries` | `2` | Retry count per failed download. Network hiccups happen; retrying 2x with exponential backoff catches transient failures without wasting permanent retries on genuinely broken URLs. |
| `codec` | `"av1"` | Compression codec. AV1 (libsvtav1) gives best compression. Falls back to H.265 if libsvtav1 isn't available in ffmpeg. |
| `crf` | `24` | Constant Rate Factor — lower = better quality, larger files. 24 is a good balance. 30 would be more aggressive compression. |
| `preset` | `8` | Speed/quality tradeoff for the encoder. For libsvtav1: -2 (slowest/best) to 13 (fastest/worst). 8 is a fast preset. |
| `target_height` | `1080` | Downscale target. Videos taller than this get scaled down. 720 saves more space; 1080 keeps full quality. |

The CLI's `download` command auto-adjusts `fyp_scroll_count` when a `--count`
is provided: it sets scrolls to `max(33, count)` to over-scrape, then trims
to the requested count after scraping. This ensures enough unique videos are
captured even if some are duplicates or ads.

---

## 5. Module-by-Module Deep Dive

### 5.1 Shared Config — `tt_config.py`

**Purpose:** Single source of truth for all paths and settings. Every other
module imports this instead of computing paths independently.

#### Why this exists

Before `tt_config.py`, every module hardcoded `Path.home() / "Videos" / "tt-offline"`.
Changing the library location meant editing 4 files. Now every path flows through
one module — change `library_path` in `config.json` and everything follows.

#### Key Functions

| Function | What it returns | Why |
|----------|----------------|-----|
| `load_config()` | `dict` from `config.json` | Centralized config reading — every module gets the same settings |
| `save_config()` | Writes `config.json` atomically | CLI modifies scroll count at runtime; atomic write prevents corruption |
| `library_root()` | `Path` to `~/Videos/tt-offline/` | Expands `~` and resolves — one place to change the library location |
| `videos_dir()` | `library_root() / "videos"` | Video files directory |
| `metadata_dir()` | `library_root() / "metadata"` | Metadata JSON directory |
| `downloaded_file()` | `library_root() / "downloaded.json"` | Downloaded ID tracking file |
| `scraped_file()` | `library_root() / "scraped.json"` | Scraped ID tracking file |
| `queue_file()` | `project / "scraper" / "fyp_queue.json"` | Scraper output queue |
| `cookies_file()` | `project / "scraper" / "cookies.json"` | TikTok login cookies |
| `state_file()` | `project / "scraper" / "state.json"` | Playwright browser state |
| `warn_state_sensitivity()` | Logs warning if `state.json` exists | Security reminder — `state.json` contains session cookies that should never be committed |

---

### 5.2 Scraper — `scraper/fyp_scraper.py`

**Purpose:** Capture new TikTok FYP video metadata into a download queue.

#### How It Works (Step by Step)

1. **Load config and seen IDs** — reads `config.json`, merges `downloaded.json`
   and `scraped.json` to build a set of video IDs already known.

   **Why merge both files?** `downloaded.json` tracks videos that were
   successfully downloaded. `scraped.json` tracks videos that were seen during
   scraping but may not have been downloaded yet (e.g., if the download was
   interrupted). Without merging both, you'd re-queue videos you already
   scraped but didn't download — wasting time and risking duplicate Cobalt calls.

2. **Launch stealth Chromium** — Uses `playwright-stealth` to hide automation
   signals. Randomizes viewport (5 presets) and user-agent (20+ presets across
   Chrome/Firefox/Edge/Safari on Windows/macOS/Linux) on each run. Injects
   JavaScript to override `navigator.webdriver`, `navigator.plugins`, and
   `navigator.languages`.

   **Why stealth + randomization?** TikTok actively detects and blocks automated
   browsers. `navigator.webdriver` is `true` in Playwright by default — that's
   the first thing anti-bot scripts check. Randomizing viewport and user-agent
   makes each run look like a different real user, reducing the chance of
   pattern-based detection that would flag repeated requests from the same
   fingerprint.

3. **Inject cookies** — If no saved browser state exists, loads
   `scraper/cookies.json`. Accepts two formats:
   - **Cookie-Editor JSON array** (preferred): each entry has `name`, `value`,
     `domain`, `httpOnly`, `secure`, `sameSite`, `expires`
   - **Raw cookie header string**: `name=value; name2=value2`

   **Why two formats?** Cookie-Editor (a browser extension) exports structured
   JSON with all cookie metadata. But it's also common to just copy-paste the
   raw `Cookie` header from DevTools. Supporting both means you don't have to
   install an extra tool — either format works.

   **Why does the scraper need cookies at all?** TikTok's FYP is personalized
   per account. Without cookies, you'd get a generic, unauthenticated feed
   (or no feed at all). The cookies carry your session so TikTok serves the
   videos *you* would actually see.

4. **Navigate to FYP** — Goes to `https://www.tiktok.com/foryou` and waits for
   `domcontentloaded`.

   **Why `domcontentloaded` instead of `networkidle`?** TikTok keeps
   connections open for analytics and real-time updates. Waiting for
   `networkidle` would hang indefinitely. `domcontentloaded` fires as soon as
   the DOM is ready — enough to start intercepting API responses.

5. **Intercept API responses** — Registers a `page.on("response", ...)` handler
   that watches for URLs containing `item_list`, `recommend`, `foryou`, or `fyp`.
   Each matching response is parsed as JSON and video items are extracted from
   `data.itemList`, `data.data.itemList`, or `data.data.data`.

   **Why intercept responses instead of scraping the DOM?** TikTok's video
   player is a complex SPA — the DOM doesn't contain clean links to MP4 files.
   The API responses, however, contain structured JSON with video IDs, author
   info, stats, and URLs. Intercepting them gives us exactly the data we need
   without brittle CSS selectors that break every time TikTok updates their UI.

   **Why check multiple nested paths (`data.itemList`, `data.data.itemList`,
   `data.data.data`)?** TikTok's API response format varies between endpoints
   and has changed over time. Checking multiple paths makes the scraper
   resilient to these variations.

6. **Filter and structure** — For each item:
   - Ads are detected via `isAd`, `isAdvertisement`, `adMarketingType`,
     `sponsored`, `isSponsored`, `CreativeType`, `isTop`, and
     `author.sponsor` flags
   - Valid videos are converted to a normalized dict:
     ```json
     {
       "id": "7660764374470085919",
       "url": "https://www.tiktok.com/@aleka7032/video/7660764374470085919",
       "author": "aleka7032",
       "author_name": "алека",
       "description": "#fypシ #boyfriend #fyp #abcxyz #relatable",
       "likes": 39500,
       "comments": 193,
       "shares": 9110,
       "timestamp": "2026-08-27T06:27:44.886202+00:00"
     }
     ```

   **Why check so many ad flags?** TikTok doesn't use a single consistent
   field for ads. Different ad types, placements, and API versions use different
   keys. Checking all known variants catches the vast majority of sponsored
   content. Missing an ad means wasting a Cobalt download on content you
   don't want.

7. **Human-like scrolling** — Scrolls `fyp_scroll_count` times with randomized:
   - Scroll distance (400–1200px)
   - Pause between scrolls (1.5–4.0s)
   - 30% chance of random mouse movement (100–800, 100–500)
   - 15% chance of extra long pause (3–6s)

   **Why not just scroll at fixed intervals?** A bot that scrolls exactly
   800px every 2 seconds is trivially detectable. Real users scroll varying
   distances, pause to read, move the mouse to look at something, and
   occasionally put their phone down. The randomness makes the traffic pattern
   indistinguishable from a real human session.

8. **Rotate user agent** — Every 5 scrolls during long scrapes, the scraper
   closes the current browser context and opens a new one with a different
   user-agent. Re-injects cookies and re-attaches the response interceptor.

   **Why rotate mid-scrape?** A single fingerprint for 300 scrolls looks
   suspicious. Rotating every 5 scrolls makes each "session" short enough to
   avoid pattern detection while still capturing enough videos per session.

9. **Save state and output** — Saves Playwright `storage_state` (cookies +
   localStorage) to `state.json` for faster future runs. Writes unique new
   videos to `fyp_queue.json` and updates `scraped.json`.

   **Why save browser state?** TikTok sets additional cookies and localStorage
   items during the session. Reusing the full state means the next run starts
   with a warm session instead of re-injecting cookies from scratch. This is
   faster and more reliable — fewer cookies expire between runs.

#### Key Functions

| Function | Lines | Role |
|----------|-------|------|
| `scrape_fyp()` | 217–331 | Main entry point — orchestrates the full scrape |
| `on_response()` | 266–282 | Nested callback — intercepts and parses TikTok API responses |
| `_video_from_item()` | 170–190 | Converts raw TikTok item to normalized video dict |
| `_is_ad()` | 154–167 | Multi-signal ad/sponsor detection |
| `_human_like_scroll()` | 201–214 | Randomized scrolling with mouse drifts |
| `load_cookies()` | 130–139 | Parses Cookie-Editor JSON or header string |
| `_normalize_cookie()` | 107–127 | Converts Cookie-Editor format to Playwright format |
| `_items_from_response()` | 142–151 | Extracts video list from varying API response shapes |

#### Deduplication Strategy

- `downloaded.json` — IDs of videos that have been successfully downloaded
- `scraped.json` — IDs of all videos ever scraped (prevents re-queueing)
- `load_seen_ids()` merges both into a single set
- Videos in `seen_ids` are silently skipped during scraping

**Why two separate files instead of one?** They serve different purposes and
have different lifetimes. `downloaded.json` is about what's on disk. `scraped.json`
is about what the scraper has already seen. With clean mode (default), the
scraper resets `scraped.json` so it re-scrapes fresh, but the download logic
still needs `downloaded.json` to know what's on disk. Keeping them separate
lets clean mode wipe scrape history while preserving download tracking when
`--dirty` is used.

---

### 5.3 Downloader — `downloader/cobalt_download.py`

**Purpose:** Read the queue, call Cobalt API for each video, save MP4 files.

#### How It Works (Step by Step)

1. **Load queue and downloaded set** — reads `scraper/fyp_queue.json` and
   `~/Videos/tt-offline/downloaded.json`.

2. **Filter pending** — Removes any video whose ID is already in `downloaded`.
   Downloads all remaining pending videos (no cap — the scraper controls how
   many are queued).

   **Why no download cap?** The scraper's `fyp_scroll_count` already controls
   how many videos enter the queue. Adding a second cap in the downloader would
   be redundant. If you want fewer downloads, reduce `fyp_scroll_count` or use
   `--count N` in the CLI.

3. **For each pending video:**

   a. **POST to Cobalt** — Sends `{"url": "...", "videoQuality": "1080",
      "filenameStyle": "pretty"}` to `http://localhost:9000`.

      **Why Cobalt and not yt-dlp?** Cobalt was already running (self-hosted
      via Podman). It has a clean REST API (easy to call from Python), produces
      watermark-free downloads, and handles TikTok's various content types
      (regular videos, slideshows, music posts). yt-dlp is more powerful but
      CLI-only and would require subprocess calls and output parsing.

   b. **Handle response status:**
      - `"tunnel"` or `"redirect"` — Cobalt provides a direct download URL.
        The file is fetched and saved with the Cobalt-provided filename.
      - `"picker"` — Multi-video post (slideshow). Each item with
        `type: "video"` is downloaded separately, named `{video_id}_{index}.mp4`.
      - `"error"` — Raises `RuntimeError` with the Cobalt error code.

      **Why two different statuses?** TikTok posts can be a single video or a
      carousel/slideshow of multiple clips. Cobalt returns `"tunnel"` for
      single videos (here's the URL, go get it) and `"picker"` for carousels
      (here are multiple URLs, pick the ones you want). The downloader handles
      both so it works regardless of post type.

   c. **Save metadata** — Writes `{video_id}.json` to `metadata/` with the
      original scraped data plus `filename` and `files` list.

      **Why save metadata separately?** The HTML viewer needs author, description,
      and likes to display cards. The mpv playlist needs the author for track
      info. Without metadata files, you'd have to re-scrape to get this info.
      Storing it alongside the video means the viewer works fully offline.

   d. **Track completion** — Adds the video ID to the `downloaded` set and
      persists `downloaded.json` after each successful download.

      **Why save after every download instead of at the end?** If the process
      crashes mid-run (power outage, Ctrl+C, OOM), you don't lose track of
      what was already downloaded. Next run skips those videos instead of
      re-downloading them.

   e. **Rate limit** — Sleeps `download_delay_seconds` between requests.

      **Why delay?** Hammering Cobalt with rapid requests could overwhelm it
      (it's a single-instance Podman container). It also mimics human behavior
      — you wouldn't open 50 TikTok tabs in 2 seconds. The delay keeps
      everything smooth and prevents connection pool exhaustion in httpx.

4. **Retry logic** — On HTTP or parsing errors, retries up to `download_retries`
   times with exponential backoff (`2^attempt` seconds).

   **Why exponential backoff?** If Cobalt is temporarily overloaded, retrying
   immediately just adds more load. Waiting 1s, then 2s, then 4s gives it
   time to recover. If it's still failing after retries, the video is probably
   genuinely broken (removed, geo-blocked) and we stop wasting time.

#### Key Functions

| Function | Lines | Role |
|----------|-------|------|
| `download_all()` | 130–181 | Main entry — loads queue, loops through videos, shows progress |
| `download_one()` | 65–127 | Downloads a single video with retry, returns (success, message) |
| `download_url()` | 184–269 | Downloads an arbitrary URL via Cobalt (used by `tt link`) |
| `_get_file()` | 58–62 | Simple HTTP GET for file content |
| `safe_filename()` | 51–55 | Sanitizes filenames (strips path traversal, special chars) |
| `load_downloaded()` / `save_downloaded()` | 30–42 | Read/write the downloaded ID set |

**Why does `safe_filename()` exist?** Cobalt sometimes returns filenames with
spaces, unicode, or even path traversal characters (`../../`). If we use
those filenames directly, we could write files to the wrong directory or
create filenames that break shell commands. `safe_filename()` strips
everything except `A-Za-z0-9._-` and replaces the rest with underscores.

#### Progress Display

Uses `rich` for a progress bar showing:
- Current creator being downloaded (@author)
- Spinner + bar + count of done/failed

`rich` is a hard dependency (listed in `requirements.txt`) — no fallback.

#### Safety: Atomic Writes

All JSON writes use a temp-file-then-rename pattern (`path.json.tmp` →
`path.json`) to prevent corruption if the process is killed mid-write.

**Why bother?** If you Ctrl+C or the machine crashes while `downloaded.json`
is being written, the file could end up half-written (empty or truncated).
The next run would think no videos were downloaded and re-download everything.
Atomic writes guarantee the file is always either the old version or the new
version — never corrupt.

---

### 5.4 Viewer — `viewer/generate_archive.py`

**Purpose:** Build an offline browser archive and an mpv playlist from the
downloaded library.

#### How It Works

1. **Load videos** — Iterates `~/Videos/tt-offline/metadata/*.json`. For each,
   verifies the corresponding video file exists on disk (tries the stored
   filename, then falls back to glob matching by ID). Skips orphaned metadata.

   **Why check if the file exists?** If you manually delete a video file but
   keep its metadata, the viewer would show a broken card. Glob fallback
   handles the case where the filename in metadata doesn't match the actual
   file on disk (e.g., if you renamed files manually).

2. **Generate HTML** (`index.html`) — A single-file, zero-dependency web page:
   - **Dark theme** with TikTok-red accents (`#fe2c55`)
   - **Responsive grid** — `repeat(auto-fill, minmax(280px, 1fr))`
   - **Video cards** — Each has a `<video>` element pointing to the local MP4
     via **relative paths** (`videos/filename.mp4`), with native browser controls
   - **Sticky header** with:
     - Text search input (filters by author + description, case-insensitive)
     - Creator dropdown filter (built from unique author list)
   - **Client-side filtering** — JavaScript toggles `hidden` attribute on cards
     based on search query and selected author
   - **XSS protection** — All user content is escaped via `html.escape()`

   **Why a single HTML file?** This is meant to work fully offline. If the
   viewer were split into separate CSS/JS files or used a build tool, you'd
   need a local server or multiple files to open. A single file with inline
   everything means you just double-click `index.html` and it works.

   **Why relative paths instead of absolute `file://`?** Relative paths
   (`videos/vid.mp4`) are portable — the viewer works regardless of where the
   library lives on disk. Previous versions used absolute `file://` paths,
   which broke if you moved the project. The HTML viewer and the library root
   must maintain a `videos/` subdirectory relationship for relative paths.

   **Why `html.escape()`?** Video descriptions and author names come from
   TikTok users. A malicious user could include `<script>alert(1)</script>` in
   their description. Without escaping, this would execute in your browser.
   The escape converts `<` to `&lt;` etc., rendering it harmless text.

   **Portable output:** The HTML is written beside the media in the configured
   library root, so its relative media paths remain valid when the library is
   moved to another device.

3. **Generate playlist** (`playlist.m3u`) — Standard M3U format with `#EXTINF`
   metadata lines, written to the library root (`~/Videos/tt-offline/playlist.m3u`).

   **Why an M3U playlist?** `mpv --shuffle playlist.m3u` is the easiest way to
   play a randomized stream of TikTok videos with proper controls (pause,
   speed, volume, seek). The M3U format is universal — it works with mpv, VLC,
   and any media player that reads playlists.

   **Why write to the library root?** The playlist uses paths relative to that
   directory, such as `videos/filename.mp4`, so it remains portable when the
   library is copied to another device.

4. **Generate music outputs** — Recursively scans the configured music folder
   for complete audio files, then writes `music.html` and `music.m3u8` from
   the same sorted list. Playlist and artist/album subdirectories are included,
   while temporary files such as `.part`, `.temp`, and `.ytdl` are excluded.
   `archive.txt` remains yt-dlp's download-ID history and is not used as the
   media index.

#### Key Functions

| Function | Role |
|----------|------|
| `main()` | Loads videos and rebuilds all video and music outputs |
| `load_videos()` | Reads metadata JSON and validates files on disk |
| `generate_html()` | Builds the portable video HTML document |
| `generate_playlist()` | Builds the portable video M3U playlist |
| `generate_music_html()` | Rebuilds music HTML and M3U8 from audio files |

---

### 5.5 Compressor — `compressor.py`

**Purpose:** Re-encode downloaded videos to AV1 (or H.265) for massive disk
savings. Optional — not part of the main download pipeline.

#### Why this exists

TikTok videos at 1080p are ~10–15MB each. AV1 re-encoding at CRF 24–30 with
downscaling can reduce that to 3–5MB — a 60–70% savings. Over hundreds of
videos, this adds up to gigabytes saved. The compressor runs as a separate step
after download, not inline, because:
- ffmpeg encoding is slow (minutes per video)
- Not everyone has ffmpeg or libsvtav1 installed
- You might prefer to keep original quality

#### How It Works

1. **Probe the video** — Uses `ffprobe` to check current codec and height.
   Skips videos already in the target codec (AV1).

2. **Build ffmpeg command** — Assembles the command based on config:
   - **Codec:** AV1 (`libsvtav1`) if available, else H.265 (`libx265`)
   - **CRF:** From config (default 24) — lower = better quality
   - **Preset:** From config (default 8) — lower = slower/better
   - **Downscale:** Only if source height > `target_height`
   - **Audio:** AAC at 64kbps (sufficient for TikTok speech/music)
   - **Container:** `-movflags +faststart` for web playback

3. **Encode and compare** — Runs ffmpeg, then checks if the output is actually
   smaller. If the output is larger (can happen with low-motion content at low
   CRF), deletes the output and keeps the original.

4. **Replace original** — On success, replaces the original MP4 with the
   compressed version using atomic rename (`.tmp.mp4` → `.mp4`).

5. **Batch mode** — `compress_library()` iterates all `.mp4` files in the
   videos directory, skipping already-AV1 files and files under 500KB.

#### Key Functions

| Function | Lines | Role |
|----------|-------|------|
| `compress_library()` | 164–205 | Batch compress all videos in the library |
| `compress_video()` | 122–161 | Compress a single video with safety checks |
| `_build_ffmpeg_cmd()` | 65–119 | Assembles the ffmpeg command with all flags |
| `_get_video_codec()` | 18–29 | Probes current codec via ffprobe |
| `_get_video_height()` | 32–42 | Probes video height via ffprobe |
| `_is_already_target_codec()` | 45–47 | Quick check if video is already AV1 |
| `_detect_svta1_available()` | 50–58 | Checks if ffmpeg has libsvtav1 encoder |

#### Safety Features

- **Skips tiny files** — Videos under 500KB aren't worth encoding (overhead makes them larger)
- **Skips already-compressed** — Checks codec before processing
- **Output size check** — If compressed output is larger than original, keeps the original
- **Timeout** — 20-minute timeout per video prevents hanging on corrupt files
- **Atomic replace** — Uses `.tmp.mp4` rename pattern

---

### 5.6 CLI — `cli.py`

**Purpose:** Single entry point for all operations. Rich interactive CLI built
with [Click](https://click.palletsprojects.com/).

#### Commands

| Command | Description | Why it exists |
|---------|-------------|---------------|
| `tt download` | Scrape FYP + download videos + update viewer | One-command full pipeline for interactive use |
| `tt play` | Play downloaded videos in mpv | Quick way to watch without opening a browser |
| `tt list` | List downloaded videos in a table | See what's in your library at a glance |
| `tt search` | Search videos by keyword | Find specific videos without scrolling through 50+ cards |
| `tt link <urls>` | Download arbitrary URLs via Cobalt (TikTok, YouTube, Instagram, X, etc.) | Grab a specific video without scraping the whole FYP |
| `tt status` | Show library stats (count, size, queue) | Quick health check — is the library growing? How much disk? |
| `tt music <urls>` | Download audio and rebuild the music index/manifest | Keeps YouTube and YouTube Music libraries synchronized with files on disk |
| `tt spotify <urls>` | Download Spotify audio and rebuild the music index/manifest | Supports nested artist/album layouts without a separate metadata index |
| `tt reindex` | Rebuild video and music outputs from disk | Repairs indexes after manual file additions, removals, or moves |
| `tt compress` | Re-encode library to AV1 | Save disk space on downloaded videos |

#### `tt download` Options

| Flag | Effect |
|------|--------|
| `-n / --count N` | Download ~N videos (over-scrapes to ensure enough unique results, then trims) |
| `--skip-scrape` | Use existing `fyp_queue.json` without re-scraping |
| `--dirty` | Keep old videos/metadata (default: clean before downloading) |

#### Clean Mode (Default Behavior)

By default, `tt download` runs in **clean mode** — it wipes everything before
downloading. This means each run starts from a blank slate:

1. Deletes the entire `~/Videos/tt-offline/videos/` directory (all MP4s)
2. Deletes the entire `~/Videos/tt-offline/metadata/` directory (all JSON)
3. Deletes `~/Videos/tt-offline/downloaded.json` (download history)
4. Deletes `~/Videos/tt-offline/scraped.json` (scrape history)

Then it scrapes fresh, downloads fresh, and rebuilds the viewer.

**Why clean by default?** The FYP changes every day. A clean run ensures your
library always reflects what TikTok would show you *right now*, not a
cumulative mix of old and new that grows forever. It also prevents stale
metadata from lingering. If you want to accumulate videos across days, use
`--dirty`.

To **keep existing downloads and only add new ones**, pass `--dirty`:
```bash
tt download --dirty          # scrape + download without wiping old videos
tt download --dirty -n 20    # add 20 new videos, keep existing library
tt download --dirty --skip-scrape  # just download from existing queue, keep old
```

Without `--dirty`, every run replaces your entire library with whatever the
new scrape brings in.

#### `tt play` Options

| Flag | Effect | Why |
|------|--------|-----|
| `-s / --shuffle` | Randomize video order | TikTok is about novelty — watching in order defeats the purpose |
| `-n / --limit N` | Play at most N videos | Quick 5-minute session vs. binge — let the user choose |
| `-a / --author @user` | Filter to one creator | "Show me more from this person" — common FYP behavior |

**mpv integration** — Launches mpv in fullscreen with IPC socket, displays a
playlist banner in the terminal showing video numbers, authors, and
descriptions. Supports keyboard controls (space, arrows, speed, screenshot, etc).

**Why mpv and not VLC or a browser?** mpv is lightweight, starts fast, has
excellent keyboard controls, and works perfectly from the command line. It
also has an IPC socket for programmatic control. VLC works too (the M3U
playlist is compatible) but mpv is lighter and more scriptable on Linux.

#### `tt link` — Download Arbitrary URLs

```bash
tt link https://www.tiktok.com/@user/video/123
tt link https://youtube.com/shorts/abc https://instagram.com/reel/xyz
```

Downloads any URL supported by Cobalt (TikTok, YouTube, Instagram, X, and
more). Generates a stable ID from the URL (SHA-256 hash) for deduplication.
Metadata is saved with `author: "link"` and the URL as the description.
The viewer is automatically regenerated after successful downloads.

**Why this exists?** Sometimes you want a specific video without scraping
the whole FYP — someone sent you a link, or you found something worth
keeping. `tt link` handles this without touching the scraper pipeline.

---

## 6. Data Flow

```
                    ┌──────────────────┐
                    │  TikTok FYP API  │
                    │  (intercepted)   │
                    └────────┬─────────┘
                             │ JSON responses
                             ▼
                    ┌──────────────────┐
                    │  fyp_scraper.py  │
                    │  (Playwright)    │
                    └────────┬─────────┘
                             │ writes
                             ▼
                    ┌──────────────────┐
                    │  fyp_queue.json  │  ← list of video metadata dicts
                    └────────┬─────────┘
                             │ reads
                             ▼
                    ┌──────────────────┐
                    │  cobalt_download │
                    │  (httpx + API)   │
                    └──┬───────────┬───┘
                       │           │
              ┌────────▼──┐  ┌────▼──────────┐
              │ videos/   │  │ metadata/     │
              │ *.mp4     │  │ *.json        │
              └───────────┘  └────┬──────────┘
                                  │ reads
                                  ▼
                    ┌──────────────────┐
                    │ generate_archive │
                    │ (HTML + M3U)     │
                    └──┬───────────┬───┘
                       │           │
              ┌────────▼──┐  ┌────▼──────────┐
              │ index.html│  │ playlist.m3u  │
              └───────────┘  └───────────────┘

              ┌──────────────────┐
              │  compressor.py   │  (optional, post-download)
              │  ffmpeg → AV1    │
              └──────────────────┘
```

**Why this pipeline shape?** Each stage produces a file that the next stage
reads. This means you can:
- Re-run any stage independently (just re-download, or just regenerate viewer)
- Debug by inspecting intermediate files (check `fyp_queue.json` to see what
  the scraper found)
- Swap out any module (replace Cobalt with yt-dlp, replace HTML viewer with
  something else) without touching the others
- Skip compression entirely if you don't need it

---

## 7. Storage Layout

### Project-local files

| File | Lifetime | Why it exists |
|------|----------|---------------|
| `scraper/cookies.json` | Manual, gitignored | TikTok login cookies. Without these, the scraper can't access your personalized FYP. You must export them from your browser periodically. |
| `scraper/state.json` | Auto-generated, gitignored | Playwright browser state. Saves cookies + localStorage between runs so the next scrape doesn't need fresh cookie injection. Regenerated automatically. Contains session cookies — never commit. |
| `scraper/fyp_queue.json` | Overwritten each scrape | The output of the scraper — a list of video metadata. The downloader reads this. It's transient because a new scrape replaces it. |

### Library files (`~/Videos/tt-offline/`)

| File/Dir | Lifetime | Why it exists |
|----------|----------|---------------|
| `videos/tiktok_AUTHOR_ID.mp4` | Permanent | The actual downloaded video files. Named with author + ID for easy identification and dedup. |
| `metadata/VIDEO_ID.json` | Permanent | Metadata for each video (author, description, likes, filename). The viewer reads these to build cards without re-scraping TikTok. |
| `downloaded.json` | Grows over time | Set of all downloaded video IDs. Prevents re-downloading the same video across runs. |
| `scraped.json` | Grows over time | Set of all video IDs ever scraped. Prevents re-queueing videos the scraper has already seen. |
| `index.html` | Regenerated each sync | Portable browser viewer using paths relative to the library root. |
| `playlist.m3u` | Regenerated each sync | Portable mpv playlist using paths relative to the library root. |

---

## 8. Key Design Decisions

1. **Centralized config (`tt_config.py`)** — Every module imports `tt_config as cfg`
   for paths and settings. No module hardcodes paths.
   **Why:** The old code had `Path.home() / "Videos" / "tt-offline"` in 4 files.
   Changing the library location meant editing all 4. Now one function controls
   everything.

2. **Playwright over raw HTTP** — TikTok is an SPA; plain HTTP returns an empty
   shell. Playwright renders the real page and intercepts the API responses.
   **Why:** There's no way to get FYP content via plain HTTP — TikTok serves a
   JavaScript app that makes API calls after rendering. You need a real browser.

3. **playwright-stealth + randomized fingerprints** — Avoids TikTok's
   automation detection. 20+ user-agents across Chrome/Firefox/Edge/Safari.
   Rotates every 5 scrolls during long scrapes.
   **Why:** TikTok's anti-bot system checks for `navigator.webdriver`, uniform
   fingerprints, and non-human scroll patterns. Without stealth, your scraper
   gets blocked within minutes. Rotating mid-scrape prevents fingerprint
   accumulation over 300 scrolls.

4. **Cobalt over yt-dlp** — Cobalt was already self-hosted (Podman), provides
   watermark-free downloads via a clean REST API, and is actively maintained.
   **Why:** yt-dlp is more powerful but CLI-only (requires subprocess calls and
   output parsing). Cobalt's REST API is trivial to call from Python and was
   already running. The watermark-free output is a bonus.

5. **Dual cookie format support** — Accepts both Cookie-Editor JSON exports
   and raw cookie header strings, making it easy to set up.
   **Why:** Not everyone installs browser extensions. Some people just copy the
   Cookie header from DevTools. Both should work without conversion.

6. **Human-like scroll behavior** — Randomized distance, timing, mouse drifts,
   and occasional long pauses to mimic real user behavior.
   **Why:** TikTok's anti-bot detects fixed-interval scrolling. Randomization
   makes the traffic pattern indistinguishable from a real human session,
   preventing blocks and ensuring you actually get FYP content.

7. **Atomic JSON writes** — All state files are written to a `.tmp` file first,
   then renamed, preventing corruption on crash.
   **Why:** A half-written `downloaded.json` would make the next run think no
   videos were downloaded, causing a full re-download of everything. Atomic
   writes guarantee consistency.

8. **Incremental downloads** — `downloaded.json` tracks completed IDs. Re-running
   the pipeline only fetches new videos.
   **Why:** Without this, every sync would re-download everything. Tracking
   completed IDs means the pipeline is idempotent — running it twice has the
   same effect as running it once.

9. **Ad filtering** — Multi-signal detection catches sponsored content before it
   enters the queue.
   **Why:** You're building an offline library of content you *want* to watch.
   Ads are noise. They waste download bandwidth, disk space, and viewer space.
   TikTok doesn't use a single consistent ad flag, so multiple signals are
   checked to catch the majority.

10. **Zero-dependency viewer** — The HTML viewer is a single file with inline CSS
    and JS. No build step, no CDN, works fully offline.
    **Why:** The whole point is offline viewing. A viewer that needs npm install
    or an internet connection defeats the purpose. A single HTML file works on
    any machine, even one without Python.

11. **Relative paths in viewer** — Uses `videos/filename.mp4` instead of absolute
    `file://` paths.
    **Why:** Absolute paths break if you move the project or the library.
    Relative paths are portable. The viewer and library must maintain the
    `videos/` subdirectory relationship.

12. **Optional compressor** — AV1/H.265 re-encoding is a separate step, not
    inline with download.
    **Why:** ffmpeg encoding is slow (minutes per video). Not everyone has
    ffmpeg or libsvtav1. Some prefer original quality. Making it optional
    keeps the download pipeline fast and simple.

13. **Graceful degradation** — The sync pipeline continues even if one step fails.
    **Why:** If the scraper crashes (cookies expired), the downloader should
    still work with whatever queue exists. If download fails (Cobalt down),
    the viewer can still be regenerated from existing files.

14. **Cross-platform mpv IPC** — Uses named pipes (`\\.\pipe\...`) on Windows
    and Unix sockets (`.sock`) elsewhere.
    **Why:** mpv's IPC mechanism differs between platforms. Windows doesn't
    support Unix domain sockets. Detecting the platform and using the right
    mechanism means `tt play` works everywhere.

15. **Portable generated outputs** — The viewer and playlists are written next
    to the media and use relative paths only.
    **Why:** Copying the library directory to another device does not require
    regenerating files or rewriting user-specific absolute paths.

---

## 9. Running It

### First-time setup (recommended)

```bash
cd ~/TT-Offline/TT-Offline
python setup.py
```

This handles everything: installs system deps (ffmpeg, mpv), pip packages,
Playwright Chromium, creates the `tt` command, sets up the library directory,
and starts Cobalt. Works on Linux, macOS, and Windows.

**Flags:**

| Flag | What it does |
|------|-------------|
| *(none)* | Full install: system deps, pip, Playwright, tt command, library, Cobalt |
| `--check` | Shows what's installed and what's missing |
| `--cobalt` | Sets up Cobalt only (pull image, create container, start) |

### Manual setup (Linux/macOS)

```bash
cd ~/TT-Offline/TT-Offline
python -m venv .venv
source .venv/bin/activate
pip install -r requirements.txt
python -m playwright install chromium
```

### Manual setup (Windows)

```powershell
cd C:\path\to\TT-Offline\TT-Offline
python -m venv .venv
.venv\Scripts\activate
pip install -r requirements.txt
python -m playwright install chromium
```

### Platform notes

| | Linux | macOS | Windows |
|---|---|---|---|
| Python | `python3` | `python3` | `python` |
| Activate venv | `source .venv/bin/activate` | `source .venv/bin/activate` | `.venv\Scripts\activate` |
| `tt` command | `~/.local/bin/tt` (auto) or `./tt.sh` | `./tt.sh` | `tt.cmd` |
| mpv install | `pacman -S mpv` | `brew install mpv` | [mpv.io](https://mpv.io) — add to PATH |
| ffmpeg (compressor) | `pacman -S ffmpeg` | `brew install ffmpeg` | [ffmpeg.org](https://ffmpeg.org) — add to PATH |
| Cobalt | Podman/Docker | Podman/Docker | Podman Machine (WSL2) or Docker Desktop |
| Cron equivalent | `crontab -e` | `crontab -e` | Task Scheduler (run `python cli.py download`) |

**Why a venv?** Isolates dependencies from your system Python. Playwright in
particular installs a large Chromium binary — you don't want that leaking
into other projects.

**Why `playwright install chromium`?** Playwright downloads its own browser
binaries. The system Chromium (if any) isn't compatible with Playwright's
API. This step downloads a known-good Chromium version that Playwright can
control.

Export your TikTok cookies (via Cookie-Editor or DevTools) to
`scraper/cookies.json`.

### Daily use

```bash
# Full pipeline
python cli.py download

# Or with shorthand
tt download
tt play --shuffle
tt list
tt search "funny"
tt link https://www.tiktok.com/@user/video/123
tt status
tt compress
```

### Cron job

```
0 3 * * * cd "$HOME/TT-Offline/TT-Offline" && "$HOME/TT-Offline/TT-Offline/.venv/bin/python" cli.py download >> "$HOME/TT-Offline/sync.log" 2>&1
```

**Why 3 AM?** Low traffic time means less chance of TikTok rate-limiting your
scraper. It also means fresh videos are waiting for you in the morning.

**Why redirect to `sync.log`?** Cron jobs run silently. If something fails,
you'd never know without a log. The log captures stdout/stderr from all steps.

---

## 10. Testing

```bash
cd ~/TT-Offline/TT-Offline
python -m pytest tests/ -v
```

32 tests in `tests/test_offline.py` covering:

| Category | Tests | What they verify | Why it matters |
|----------|-------|-----------------|----------------|
| Cookie parsing | `test_cookie_header_parsing`, `test_cookie_header_empty`, `test_cookie_header_whitespace` | Cookie header strings are correctly parsed into Playwright format | Wrong format = cookies not injected = scraper gets unauthenticated feed = 0 videos |
| Cookie normalization | `test_normalize_cookie_full`, `test_normalize_cookie_session` | Cookie-Editor JSON is converted to Playwright format, session cookies skip expiry | Ensures both cookie formats work |
| Filename sanitization | `test_safe_filename_removes_path_traversal`, `test_safe_filename_empty_fallback`, `test_safe_filename_preserves_dots` | Path traversal is stripped, dots preserved, empty names fall back | Security — a crafted filename could write files outside the videos directory |
| Ad detection | `test_is_ad_detects_is_ad`, `test_is_ad_detects_sponsored`, `test_is_ad_detects_ad_marketing_type`, `test_is_ad_detects_sponsor_author`, `test_is_ad_ignores_normal_item` | All ad flag variants are detected, normal items pass through | Missing an ad = wasting a download on content you don't want |
| Video parsing | `test_video_from_item_valid`, `test_video_from_item_ad_returns_none`, `test_video_from_item_missing_id` | Valid items parse correctly, ads return None, missing fields return None | Ensures scraper produces clean output |
| API response parsing | `test_items_from_response_flat`, `test_items_from_response_nested`, `test_items_from_response_empty` | Items extracted from flat, nested, and empty API responses | TikTok API format varies — this ensures resilience |
| Config module | `test_load_config`, `test_library_root_expands_home`, `test_videos_dir_is_child_of_library` | Config loads, `~` expands, paths are correctly nested | Validates `tt_config.py` works as the central path authority |
| Viewer generation | `test_viewer_generation_escapes_metadata`, `test_viewer_uses_relative_paths`, `test_video_playlist_uses_relative_paths` | HTML escapes metadata and all generated media paths remain relative | Security and portability |
| Music indexing | `test_music_index_scans_filesystem_and_writes_manifest`, `test_music_command_reindexes_after_download`, `test_spotify_command_reindexes_after_download` | Nested audio files are indexed, temporary files are excluded, and commands rebuild outputs | The music page always matches files on disk |
| Downloader naming | `test_ytdlp_output_template_avoids_cross_playlist_collisions` | Filenames include stable media IDs | Different playlists cannot overwrite same-number/same-title tracks |
| Compressor | `test_build_ffmpeg_cmd_av1`, `test_build_ffmpeg_cmd_h265`, `test_config_has_codec_settings` | ffmpeg commands contain correct codec/crf/preset flags, config has compression keys | Validates compressor builds correct commands |

---

## 11. Troubleshooting

| Problem | Fix | Why it happens |
|---------|-----|----------------|
| Scraper gets 0 videos | Re-export cookies to `scraper/cookies.json`. Delete `scraper/state.json` to force fresh login | Cookies expire (TikTok sessions last weeks to months). The saved `state.json` may contain expired cookies that TikTok silently ignores. |
| Cobalt returns error | Check `curl http://localhost:9000/` — is Cobalt running? | Cobalt runs in Podman. It may have crashed, been stopped, or run out of disk. The health check tells you if it's reachable. |
| Videos won't play in browser | Run `tt reindex` and open `index.html` from the configured library root | The viewer uses relative paths (`videos/vid.mp4`) and must stay beside the `videos/` directory. |
| Music page is stale | Run `tt reindex` | Music downloads and manual file changes are synchronized by recursively scanning the configured music directory. |
| Cron doesn't run | Check `sync.log`, verify venv path in crontab | Cron uses a minimal PATH. The venv Python path must be absolute. Missing `>> sync.log 2>&1` means errors vanish silently. |
| Cookie expires | Re-export from browser, save to `scraper/cookies.json` | TikTok sessions expire after weeks/months. You must periodically log in again and re-export. |
| "playwright-stealth not installed" | Run `pip install playwright-stealth` | The scraper requires it for anti-detection. Without it, TikTok's bot detection will block you. |
| Downloads are slow | Increase `download_delay_seconds` or check Cobalt's logs | The 3-second delay between downloads adds up. Cobalt may also be slow resolving TikTok URLs. |
| Compressor says "ffmpeg not found" | Install ffmpeg: `pacman -S ffmpeg` or `apt install ffmpeg` | The compressor is optional and requires ffmpeg. Install it only if you want compression. |
| Compressed file is larger | Normal — the compressor keeps the original | Low-motion or short videos can compress poorly. The compressor detects this and keeps the original. |
| `tt` command not found | Linux: add `~/.local/bin` to PATH. Windows/macOS: run `python cli.py` directly, or create a `.bat`/`.ps1` alias | The `tt` wrapper is a Linux bash script at `~/.local/bin/tt`. No Windows/macOS equivalent ships with the project. |
| mpv won't play on Windows | Ensure `mpv.exe` is in PATH. Run from project root: `python cli.py play` | mpv must be installed and accessible from the command line. Download from mpv.io. |
| Cobalt won't start on Windows | Use Podman Desktop (WSL2 backend) or Docker Desktop. Run `podman machine init && podman machine start` first | Windows containers don't work for Cobalt. Podman/Docker Desktop use a Linux VM under the hood. |

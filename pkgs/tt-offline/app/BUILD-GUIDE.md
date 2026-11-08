# Offline TikTok — Build Guide

**Project:** Automatic offline TikTok that scrapes your FYP and downloads videos via Cobalt  
**Stack:** Python 3.14 + Playwright + httpx + Rich + Cobalt API + AV1 compression  
**Storage:** `~/Videos/tt-offline/`  
**CLI:** `tt` command (Linux) or `python cli.py` (all platforms)  
**Platforms:** Linux, macOS, Windows

---

## Project Structure

```
~/TT-Offline/TT-Offline/
├── cli.py                 ← single entry point (Click CLI)
├── tt_config.py           ← shared config module (paths, settings)
├── compressor.py          ← AV1/H.265 re-encoder with downscale
├── setup.py               ← cross-platform installer (run first)
├── config.json            ← project settings
├── requirements.txt       ← Python dependencies
├── cookies.json           ← TikTok cookies (root copy, convenience)
├── tt.sh                  ← bash wrapper (portable, uses script dir)
├── tt.cmd                 ← Windows wrapper
├── scraper/
│   ├── fyp_scraper.py     ← Playwright FYP scraper with stealth
│   ├── cookies.json       ← exported TikTok cookies (gitignored)
│   ├── state.json         ← browser state (auto-generated, gitignored)
│   └── fyp_queue.json     ← pending videos to download
├── downloader/
│   ├── cobalt_download.py ← calls Cobalt API, saves MP4s
│   └── ytdlp_music.py     ← downloads YouTube/Spotify audio
├── viewer/
│   └── generate_archive.py← builds portable HTML/M3U indexes
├── tests/
│   └── test_offline.py    ← unit tests
└── tt.sh / tt.cmd         ← local wrappers (run from project dir)

~/Videos/tt-offline/
├── videos/                ← downloaded MP4 files
├── metadata/              ← JSON metadata per video
├── downloaded.json        ← list of downloaded video IDs
├── scraped.json           ← list of all scraped video IDs
├── index.html             ← generated portable video viewer
└── playlist.m3u           ← generated portable video playlist

~/Music/tt-music/
├── audio files            ← flat or nested playlist/artist layouts
├── archive.txt            ← yt-dlp download-ID history
├── music.html             ← generated portable music viewer
└── music.m3u8             ← generated portable music manifest
```

---

## Step 1: Environment Setup

### Quick setup (recommended)

```bash
cd ~/TT-Offline/TT-Offline
python setup.py
```

Installs everything: system deps (ffmpeg, mpv), pip packages, Playwright
Chromium, `tt` command, library directory, and Cobalt. Works on Linux,
macOS, and Windows.

| Flag | What it does |
|------|-------------|
| *(none)* | Full install |
| `--check` | Show what's installed and what's missing |
| `--cobalt` | Set up Cobalt only |

### Verify

```bash
python setup.py --check
```

### Manual setup (if needed)

<details>
<summary>NixOS (declarative — recommended on this machine)</summary>

Do **not** run `setup.py` on NixOS (it calls `apt`/`pacman`, which don't
exist there). Everything comes from `~/nixos`:

```bash
sudo nixos-rebuild switch --flake ~/nixos#nixos
```

That single rebuild delivers, via the `tt-offline` overlay package
(`~/nixos/pkgs/tt-offline`, same pattern as `tiktok-desktop`):

- `tt` on PATH (Python + click/rich/httpx/playwright, no venv)
- `yt-dlp`, `ffmpeg`, `mpv`, `spotdl`, `deno` on PATH for `tt music`/`tt spotify`
- Cobalt OCI container on Podman (`http://localhost:9000`)
- Default `config.json` seeded to `~/.local/share/tt-offline/` on first `tt` run
- TT source defaults to `$HOME/TT-Offline/TT-Offline`; override it with
  `TT_OFFLINE_SRC` when the checkout lives elsewhere
- Per-device username, home, and flake paths are declared in
  `~/nixos/hosts/<hostname>.nix` and reused by NixOS, Home Manager, and `nixified`

```bash
tt status          # seeds config on first run
tt music "<playlist-url>"
```

Playwright browsers (TikTok scraper only) still download on demand:
`python -m playwright install chromium`.

</details>

<details>
<summary>Linux/macOS</summary>

```bash
cd ~/TT-Offline/TT-Offline
python -m venv .venv
source .venv/bin/activate
pip install -r requirements.txt
python -m playwright install chromium
```
</details>

<details>
<summary>Windows</summary>

```powershell
cd C:\path\to\TT-Offline\TT-Offline
python -m venv .venv
.venv\Scripts\activate
pip install -r requirements.txt
python -m playwright install chromium
```
</details>

---

## Step 2: Cookie Export (one-time)

1. Open TikTok in browser, log in
2. Install Cookie-Editor extension (hotcleaner.com)
3. Click Cookie-Editor → Export → JSON
4. Save to `scraper/cookies.json`

---

## Step 3: CLI Usage

### Install system-wide
```bash
# Linux — tt is already in ~/.local/bin/
tt --help

# Windows / macOS — run directly
python cli.py --help
```

### Commands

| Command | Description |
|---------|-------------|
| `tt download` | Scrape FYP + download (clean by default) |
| `tt download -n 10` | Download ~10 videos (over-scrapes, then trims) |
| `tt download --dirty` | Keep old videos, accumulate new ones |
| `tt download --skip-scrape` | Download from existing queue |
| `tt play` | Play all videos in mpv |
| `tt play -s` | Shuffle play |
| `tt play -n 5` | Play only 5 videos |
| `tt play -a @username` | Play only one creator |
| `tt link <urls>` | Download arbitrary URLs (TikTok, YouTube, Instagram, X) |
| `tt list` | List all downloaded videos |
| `tt search -q "query"` | Search by keyword/author |
| `tt status` | Show library stats |
| `tt music <urls>` | Download YouTube/YouTube Music audio and rebuild the music outputs |
| `tt spotify <urls>` | Download Spotify audio and rebuild the music outputs |
| `tt reindex` | Rebuild video and music outputs from files on disk |
| `tt compress` | Re-encode library to AV1 (saves ~60-70%) |

### mpv Controls
- `SPACE` — pause/resume
- `LEFT/RIGHT` — prev/next video
- `UP/DOWN` — volume
- `]/[` — speed ±0.25x
- `f` — fullscreen
- `q` — quit

---

## Step 4: Architecture

### Shared Config (`tt_config.py`)
Single source of truth for all paths and settings. Every module imports
`tt_config as cfg` instead of hardcoding paths:
- `library_root()` → `~/Videos/tt-offline/` (expands `~` from config)
- `music_root()`, `music_archive_file()`, `music_manifest_file()`
- `videos_dir()`, `metadata_dir()`, `downloaded_file()`, etc.
- `load_config()` / `save_config()` for `config.json`
- `warn_state_sensitivity()` — logs warning about cookies in state.json

### Scraper (`scraper/fyp_scraper.py`)
- Uses `playwright-stealth` for anti-detection
- Headless Chromium with randomized viewport (5 presets) and UA (20+ presets)
- Rotates user agent every 5 scrolls during long scrapes
- Human-like scrolling with random pauses and mouse drifts
- Intercepts TikTok API responses to capture video metadata
- Filters ads via `_is_ad()` (checks `isAd`, `sponsored`, `adMarketingType`, etc.)
- Deduplicates against `downloaded.json` + `scraped.json`
- Persists scraped IDs to prevent re-scraping on next run
- Saves browser state for session reuse between runs

### Downloader (`downloader/cobalt_download.py`)
- Reads queue from `scraper/fyp_queue.json`
- Calls Cobalt API with `Accept: application/json` header
- Handles `tunnel`, `redirect`, and `picker` response types
- `download_url()` — downloads arbitrary URLs (used by `tt link`)
- Rich progress bar with author name, done/failed counts
- Retry with exponential backoff
- Rate limiting via `download_delay_seconds`
- Atomic JSON writes (temp file → rename)

### Viewer (`viewer/generate_archive.py`)
- Video HTML and M3U outputs use relative paths
- Music HTML and M3U8 outputs are rebuilt from files recursively, not download metadata
- Temporary/incomplete audio files are excluded
- Search + filter by creator
- XSS protection via `html.escape()` on all user content
- Regenerated after video changes, music/Spotify downloads, or `tt reindex`

### Compressor (`compressor.py`)
- AV1 (libsvtav1) primary codec, H.265 fallback
- CRF + preset configurable in config.json
- Auto-downscale videos taller than `target_height`
- AAC 64k audio (optimized for speech/TikTok)
- Skips already-compressed files and files that would get larger
- ~60-70% disk savings vs original downloads
- Runs as separate step (`tt compress`), not inline with download

---

## Step 5: Config (`config.json`)

```json
{
  "cobalt_url": "http://localhost:9000",
  "library_path": "~/Videos/tt-offline",
  "video_quality": "1080",
  "filename_style": "pretty",
  "fyp_scroll_count": 300,
  "download_delay_seconds": 3,
  "request_timeout_seconds": 60,
  "download_retries": 2,
  "codec": "av1",
  "crf": 24,
  "preset": 8,
  "target_height": 1080,
  "music_path": "~/Music/tt-music",
  "music_format": "opus",
  "music_archive": "archive.txt",
  "music_manifest": "music.m3u8",
  "music_output_template": "%(playlist_index)02d - %(title)s [%(id)s].%(ext)s"
}
```

| Key | What it does |
|-----|-------------|
| `cobalt_url` | Your Cobalt instance URL |
| `library_path` | Where videos/metadata live (expands `~`) |
| `video_quality` | Quality sent to Cobalt (`720`, `1080`) |
| `filename_style` | Cobalt naming (`pretty` = human-readable) |
| `fyp_scroll_count` | How many FYP scrolls per scrape (100 = good pool) |
| `download_delay_seconds` | Pause between Cobalt requests (rate limiting) |
| `request_timeout_seconds` | HTTP timeout for Cobalt + file downloads |
| `download_retries` | Retry count with exponential backoff |
| `codec` | Compression codec (`av1` or `h265`) |
| `crf` | Quality level (lower = better, 24 = good balance) |
| `preset` | Speed/quality tradeoff (libsvtav1: -2..13, lower = slower) |
| `target_height` | Downscale target (720 saves space, 1080 keeps quality) |
| `music_path` | Root folder scanned for the music HTML and manifest |
| `music_format` | Audio format requested from yt-dlp |
| `music_archive` | yt-dlp download-ID history; not used to build the media index |
| `music_manifest` | Generated portable music playlist filename |
| `music_output_template` | yt-dlp filename template; includes the video ID to avoid playlist collisions |

---

## Step 6: Tests

```bash
cd ~/TT-Offline/TT-Offline
python -m pytest tests/ -v
```

32 tests covering:
- Cookie parsing (header, empty, whitespace, JSON normalization, session cookies)
- Filename sanitization (path traversal, empty fallback, dot preservation)
- Ad detection (6 cases: isAd, sponsored, adMarketingType, sponsor author, normal item)
- Video parsing (valid item, ad rejection, missing ID)
- API response parsing (flat, nested, empty)
- Config module (load, path expansion, directory structure)
- Viewer generation (HTML escaping, relative video/music paths)
- Music indexing (nested files, temporary-file exclusion, manifest, automatic reindexing)
- Downloader naming (stable IDs across playlists)
- Compressor (AV1/H.265 command building, config key validation)

---

## Quick Reference

| What | Where |
|------|-------|
| Library | `~/Videos/tt-offline/` |
| Config | `~/TT-Offline/TT-Offline/config.json` |
| Cookies | `~/TT-Offline/TT-Offline/scraper/cookies.json` |
| Queue | `~/TT-Offline/TT-Offline/scraper/fyp_queue.json` |
| Video viewer | `~/Videos/tt-offline/index.html` or the configured `library_path` |
| Music viewer | `~/Music/tt-music/music.html` or the configured `music_path` |
| Tests | `~/TT-Offline/TT-Offline/tests/test_offline.py` |

---

## Troubleshooting

| Problem | Solution |
|---------|----------|
| 0 videos scraped | Re-export cookies to `scraper/cookies.json` |
| Cobalt error | Check `curl http://localhost:9000/` (or PowerShell: `Invoke-WebRequest http://localhost:9000`) |
| Videos won't play | Check `tt list` for "missing" size; run `tt reindex` |
| Music page is stale | Run `tt reindex`; the music outputs are rebuilt from files recursively |
| `tt` not found | Linux: check `~/.local/bin/` is in PATH. Windows/macOS: use `python cli.py` directly |
| Cookie expires | Re-export from browser |
| Compressor: ffmpeg not found | Linux: `pacman -S ffmpeg` or `apt install ffmpeg`. Windows: download from ffmpeg.org, add to PATH |
| Compressed file larger | Normal — compressor keeps original for small/low-motion videos |
| Windows: mpv won't play | Ensure `mpv.exe` is in PATH. Download from mpv.io |
| Windows: Cobalt won't start | Use Podman Desktop or Docker Desktop (WSL2 backend). Run `podman machine init && podman machine start` first |

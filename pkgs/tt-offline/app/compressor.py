"""Re-encode downloaded videos to AV1 (libsvtav1) for maximum compression.

Default: AV1 CRF 30 + slow preset + 720p downscale + AAC 64k
Falls back to H.265 if libsvtav1 is unavailable.
"""

from __future__ import annotations

import logging
import subprocess
from pathlib import Path

import tt_config as cfg

_log = logging.getLogger(__name__)


def _get_video_codec(path: Path) -> str | None:
    """Return the codec name for the first video stream, or None."""
    try:
        result = subprocess.run(
            ["ffprobe", "-v", "quiet", "-select_streams", "v:0",
             "-show_entries", "stream=codec_name", "-of", "csv=p=0", str(path)],
            capture_output=True, text=True, timeout=10,
        )
        codec = result.stdout.strip().lower()
        return codec or None
    except Exception:
        return None


def _get_video_height(path: Path) -> int | None:
    """Return the video height in pixels, or None."""
    try:
        result = subprocess.run(
            ["ffprobe", "-v", "quiet", "-select_streams", "v:0",
             "-show_entries", "stream=height", "-of", "csv=p=0", str(path)],
            capture_output=True, text=True, timeout=10,
        )
        return int(result.stdout.strip())
    except Exception:
        return None


def _is_already_target_codec(path: Path) -> bool:
    """Check if video is already AV1 encoded."""
    return _get_video_codec(path) == "av1"


def _detect_svta1_available() -> bool:
    """Check if libsvtav1 is available in ffmpeg."""
    try:
        result = subprocess.run(
            ["ffmpeg", "-hide_banner", "-encoders"],
            capture_output=True, text=True, timeout=10,
        )
        return "libsvtav1" in result.stdout
    except Exception:
        return False


SVTAV1_AVAILABLE = _detect_svta1_available()


def _build_ffmpeg_cmd(
    input_path: Path,
    output_path: Path,
    codec: str = "av1",
    crf: int = 30,
    preset: int = 6,
    target_height: int = 720,
    audio_bitrate: str = "64k",
) -> list[str]:
    """Build the ffmpeg command with optional downscale.

    preset: libsvtav1 numeric preset -2..13 (lower = slower/better).
            6 ≈ "slow" equivalent (good quality/speed balance).
    """
    cmd = [
        "ffmpeg", "-y", "-i", str(input_path),
    ]

    # Video filters
    filters: list[str] = []
    current_height = _get_video_height(input_path)
    if current_height and current_height > target_height:
        filters.append(f"scale=-2:{target_height}")
    if filters:
        cmd.extend(["-vf", ",".join(filters)])

    # Video codec
    if codec == "av1" and SVTAV1_AVAILABLE:
        cmd.extend(["-c:v", "libsvtav1"])
    elif codec == "av1":
        _log.warning("libsvtav1 not available, falling back to H.265")
        cmd.extend(["-c:v", "libx265", "-tag:v", "hvc1"])
        crf = 28
        preset = "medium"  # H.265 uses string presets
    elif codec == "h265":
        cmd.extend(["-c:v", "libx265", "-tag:v", "hvc1"])
        crf = 28
        preset = "medium"
    else:
        cmd.extend(["-c:v", codec])

    cmd.extend(["-crf", str(crf), "-preset", str(preset)])

    # 10-bit pixel format for AV1 (better compression, less banding)
    if codec == "av1" and SVTAV1_AVAILABLE:
        cmd.extend(["-pix_fmt", "yuv420p10le"])

    # Audio
    cmd.extend(["-c:a", "aac", "-b:a", audio_bitrate])

    # Container optimization
    cmd.extend(["-movflags", "+faststart"])
    cmd.append(str(output_path))

    return cmd


def compress_video(
    input_path: Path,
    output_path: Path,
    codec: str = "av1",
    crf: int = 30,
    preset: int = 6,
    target_height: int = 720,
) -> bool:
    """Re-encode a video to AV1. Returns True on success."""
    if _is_already_target_codec(input_path):
        _log.info("Already AV1, skipping: %s", input_path.name)
        return True

    # Skip very small files — encoding overhead makes them larger
    if input_path.stat().st_size < 500 * 1024:  # < 500KB
        _log.info("Too small to compress, skipping: %s", input_path.name)
        return False

    cmd = _build_ffmpeg_cmd(input_path, output_path, codec, crf, preset, target_height)
    _log.info("Compressing: %s (codec=%s, crf=%d, preset=%s)", input_path.name, codec, crf, preset)

    try:
        result = subprocess.run(cmd, capture_output=True, text=True, timeout=1200)
        if result.returncode != 0:
            _log.error("ffmpeg failed for %s: %s", input_path.name, result.stderr[-300:])
            return False

        # Skip if output is larger
        if output_path.stat().st_size >= input_path.stat().st_size:
            _log.info("  Output larger, keeping original: %s", input_path.name)
            output_path.unlink(missing_ok=True)
            return False

        return True
    except subprocess.TimeoutExpired:
        _log.error("ffmpeg timeout for %s", input_path.name)
        return False
    except FileNotFoundError:
        _log.error("ffmpeg not found — install ffmpeg to enable compression")
        return False


def compress_library() -> int:
    """Compress all uncompressed videos in the library. Returns count of compressed files."""
    vdir = cfg.videos_dir()
    if not vdir.exists():
        return 0

    # Read codec settings from config
    config = cfg.load_config()
    codec = config.get("codec", "av1")
    crf = config.get("crf", 30)
    preset = config.get("preset", 6)
    target_height = config.get("target_height", 720)

    count = 0
    for video_file in sorted(vdir.glob("*.mp4")):
        if _is_already_target_codec(video_file):
            continue

        # Skip very small files
        if video_file.stat().st_size < 500 * 1024:
            continue

        tmp_output = video_file.with_suffix(".tmp.mp4")
        if compress_video(video_file, tmp_output, codec, crf, preset, target_height):
            original_size = video_file.stat().st_size
            new_size = tmp_output.stat().st_size
            ratio = (1 - new_size / original_size) * 100 if original_size > 0 else 0
            _log.info(
                "  %s: %.1fMB -> %.1fMB (%.0f%% saved)",
                video_file.name,
                original_size / 1024 / 1024,
                new_size / 1024 / 1024,
                ratio,
            )
            tmp_output.replace(video_file)
            count += 1

    # Clean up any leftover tmp files
    for tmp in vdir.glob("*.tmp.mp4"):
        tmp.unlink(missing_ok=True)

    return count


if __name__ == "__main__":
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(name)s %(levelname)s %(message)s")
    n = compress_library()
    print(f"Compressed {n} videos")

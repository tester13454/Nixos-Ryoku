#!/usr/bin/env python3
"""Offline TikTok — full setup script for Windows and Linux.

Usage:
    python setup.py            # full setup
    python setup.py --check    # check what's installed
    python setup.py --cobalt   # set up Cobalt only
"""

from __future__ import annotations

import json
import os
import platform
import shutil
import subprocess
import sys
import time
from pathlib import Path

import tt_config as cfg

IS_WINDOWS = platform.system() == "Windows"
IS_LINUX = platform.system() == "Linux"
PROJECT_DIR = Path(__file__).resolve().parent
BIN_DIR = Path.home() / ".local" / "bin"
COBALT_IMAGE = "ghcr.io/imputnet/cobalt:latest"
COBALT_PORT = 9000


# ── Helpers ─────────────────────────────────────────────────────────────────


class SetupError(Exception):
    pass


def _run(
    cmd: list[str],
    check: bool = True,
    capture: bool = False,
    shell: bool = False,
    **kwargs,
) -> subprocess.CompletedProcess:
    label = " ".join(cmd) if not shell else cmd
    print(f"  $ {label}")
    return subprocess.run(
        cmd,
        check=check,
        capture_output=capture,
        text=True,
        shell=shell,
        **kwargs,
    )


def _check(name: str) -> bool:
    return shutil.which(name) is not None


def _ok(msg: str) -> None:
    print(f"  [OK] {msg}")


def _fail(msg: str) -> None:
    print(f"  [FAIL] {msg}")


def _info(msg: str) -> None:
    print(f"  [..] {msg}")


def _section(title: str) -> None:
    print(f"\n{'=' * 50}")
    print(f"  {title}")
    print(f"{'=' * 50}\n")


# ── Dependency installation ─────────────────────────────────────────────────


def install_system_deps() -> None:
    """Install system-level dependencies (ffmpeg, mpv) if missing."""
    _section("System Dependencies")

    # ffmpeg
    if _check("ffmpeg"):
        _ok("ffmpeg")
    else:
        _info("Installing ffmpeg...")
        if IS_WINDOWS:
            _try_install_windows(["scoop", "install", "ffmpeg"])
            _try_install_windows(["winget", "install", "FFmpeg"])
        elif IS_LINUX:
            _try_install_linux(["sudo", "apt", "install", "-y", "ffmpeg"])
            _try_install_linux(["sudo", "pacman", "-S", "--noconfirm", "ffmpeg"])
        else:
            _try_install_linux(["brew", "install", "ffmpeg"])

        if _check("ffmpeg"):
            _ok("ffmpeg installed")
        else:
            _fail("ffmpeg — install manually")

    # mpv
    mpv_ok = _check("mpv") or _check("mpv.exe")
    if mpv_ok:
        _ok("mpv")
    else:
        _info("Installing mpv...")
        if IS_WINDOWS:
            _try_install_windows(["scoop", "install", "mpv"])
            _try_install_windows(["winget", "install", "mpv"])
        elif IS_LINUX:
            _try_install_linux(["sudo", "apt", "install", "-y", "mpv"])
            _try_install_linux(["sudo", "pacman", "-S", "--noconfirm", "mpv"])
        else:
            _try_install_linux(["brew", "install", "mpv"])

        if _check("mpv") or _check("mpv.exe"):
            _ok("mpv installed")
        else:
            _fail("mpv — install manually")


def _try_install_windows(cmd: list[str]) -> bool:
    """Try to install via a Windows package manager."""
    if not _check(cmd[0]):
        return False
    try:
        _run(cmd, check=True, capture=True, shell=IS_WINDOWS)
        return True
    except (subprocess.CalledProcessError, FileNotFoundError):
        return False


def _try_install_linux(cmd: list[str]) -> bool:
    """Try to install via a Linux package manager."""
    try:
        _run(cmd, check=True, capture=True)
        return True
    except (subprocess.CalledProcessError, FileNotFoundError):
        return False


def install_pip_deps() -> None:
    """Install Python package dependencies."""
    _section("Python Dependencies")
    req = PROJECT_DIR / "requirements.txt"
    _run([sys.executable, "-m", "pip", "install", "-r", str(req), "--quiet"])
    _ok("pip packages installed")


def install_playwright() -> None:
    """Install Playwright chromium browser."""
    _section("Playwright Browser")
    _run(
        [sys.executable, "-m", "playwright", "install", "chromium", "--with-deps"],
        check=False,
    )
    _ok("Playwright chromium installed")


# ── Wrapper / tt command ────────────────────────────────────────────────────


def install_wrapper() -> None:
    """Install the `tt` command."""
    _section("tt Command")

    if IS_WINDOWS:
        # Create tt.cmd in project dir
        wrapper = PROJECT_DIR / "tt.cmd"
        wrapper.write_text(
            f'@"{sys.executable}" "{PROJECT_DIR / "cli.py"}" %*\n',
            encoding="utf-8",
        )
        _ok(f"Created {wrapper}")

        # Try to put it on PATH via Python Scripts dir
        scripts_dir = Path(sys.prefix) / "Scripts"
        if scripts_dir.exists():
            alt = scripts_dir / "tt.cmd"
            alt.write_text(
                f'@"{sys.executable}" "{PROJECT_DIR / "cli.py"}" %*\n',
                encoding="utf-8",
            )
            _ok(f"Created {alt}")

        print()
        _info("To use 'tt' from anywhere, add project to PATH:")
        print(f"       setx PATH \"%PATH%;{PROJECT_DIR}\"")
        print(f"     Or run tt.cmd from the project folder directly.")
    else:
        BIN_DIR.mkdir(parents=True, exist_ok=True)
        wrapper = BIN_DIR / "tt"
        wrapper.write_text(
            f"#!/usr/bin/env bash\nexec {sys.executable} {PROJECT_DIR / 'cli.py'} \"$@\"\n",
            encoding="utf-8",
        )
        wrapper.chmod(0o755)
        _ok(f"Created {wrapper}")

        path_dirs = os.environ.get("PATH", "").split(os.pathsep)
        if str(BIN_DIR) not in path_dirs:
            shell = os.environ.get("SHELL", "")
            rc = "~/.zshrc" if "zsh" in shell else "~/.bashrc"
            print(f"\n  Add to {rc}:")
            print(f'    export PATH="{BIN_DIR}:$PATH"')


# ── Cobalt setup ────────────────────────────────────────────────────────────


def setup_cobalt() -> None:
    """Install and start Cobalt via Podman/Docker."""
    _section("Cobalt (Video Downloader Backend)")

    # Check if already running
    config_path = cfg.config_file()
    if config_path.exists():
        config = json.loads(config_path.read_text(encoding="utf-8"))
        cobalt_url = config.get("cobalt_url", f"http://localhost:{COBALT_PORT}")
        try:
            import httpx
            r = httpx.get(cobalt_url, timeout=3)
            if r.status_code < 400:
                _ok(f"Cobalt already running at {cobalt_url}")
                return
        except Exception:
            pass

    # Find container runtime
    runtime = _find_container_runtime()
    if not runtime:
        _fail("No container runtime found (podman or docker)")
        if IS_WINDOWS:
            print("\n  Windows setup for Podman:")
            print("    1. Install WSL2:  wsl --install")
            print("    2. Reboot your computer")
            print("    3. Open WSL terminal and run:")
            print("       sudo apt update && sudo apt install -y podman")
            print("       podman machine init")
            print("       podman machine start")
            print("    4. Re-run:  python setup.py --cobalt")
        else:
            print("\n  Install podman or docker, then re-run:  python setup.py --cobalt")
        return

    _info(f"Using {runtime}")

    # Pull and start Cobalt
    _info("Pulling Cobalt image...")
    _run([runtime, "pull", COBALT_IMAGE], check=False, capture=True)

    # Stop existing container if any
    _info("Stopping existing Cobalt container (if any)...")
    _run([runtime, "rm", "-f", "cobalt"], check=False, capture=True)

    _info("Starting Cobalt...")
    _run([
        runtime, "run", "-d",
        "--name", "cobalt",
        "-p", f"{COBALT_PORT}:{COBALT_PORT}",
        "--restart", "unless-stopped",
        COBALT_IMAGE,
    ], check=False, capture=True)

    # Wait for it to come up
    _info("Waiting for Cobalt to start...")
    for _ in range(15):
        time.sleep(1)
        try:
            import httpx
            r = httpx.get(f"http://localhost:{COBALT_PORT}", timeout=2)
            if r.status_code < 500:
                _ok(f"Cobalt running at http://localhost:{COBALT_PORT}")
                return
        except Exception:
            pass

    _fail("Cobalt may not have started — check: podman logs cobalt")


def _find_container_runtime() -> str | None:
    """Find podman or docker."""
    if _check("podman"):
        return "podman"
    if _check("docker"):
        return "docker"
    return None


# ── Library directory ────────────────────────────────────────────────────────


def create_library() -> None:
    """Create the configured video library directory."""
    _section("Library Directory")
    try:
        lib = cfg.library_root()
    except (OSError, ValueError):
        lib = Path.home() / "Videos" / "tt-offline"
    (lib / "videos").mkdir(parents=True, exist_ok=True)
    (lib / "metadata").mkdir(parents=True, exist_ok=True)
    _ok(f"{lib}")


# ── Environment check ───────────────────────────────────────────────────────


def check_environment() -> None:
    """Print full environment status."""
    _section("Environment Check")

    print(f"  Python:     {sys.version.split()[0]} ({sys.executable})")
    print(f"  Platform:   {platform.system()} {platform.release()}")

    # pip
    try:
        import httpx, playwright, rich, click  # noqa: F401
        _ok("pip packages")
    except ImportError as e:
        _fail(f"pip packages — missing: {e.name}")

    # Playwright
    pw_cache = Path.home() / ".cache" / "ms-playwright"
    if IS_WINDOWS:
        pw_cache = Path(os.environ.get("LOCALAPPDATA", "")) / "ms-playwright"
    if pw_cache.exists():
        _ok("Playwright chromium")
    else:
        _fail("Playwright chromium")

    # ffmpeg / ffprobe
    for tool in ("ffmpeg", "ffprobe"):
        if _check(tool):
            _ok(tool)
        else:
            _fail(tool)

    # mpv
    mpv_ok = _check("mpv") or _check("mpv.exe")
    if mpv_ok:
        _ok("mpv")
    else:
        _fail("mpv")

    # Container runtime
    runtime = _find_container_runtime()
    if runtime:
        _ok(f"{runtime}")
    else:
        _fail("podman/docker")

    # Cobalt
    config_path = cfg.config_file()
    if config_path.exists():
        config = json.loads(config_path.read_text(encoding="utf-8"))
        cobalt_url = config.get("cobalt_url", "http://localhost:9000")
        try:
            import httpx
            r = httpx.get(cobalt_url, timeout=3)
            if r.status_code < 400:
                _ok(f"Cobalt running")
            else:
                _fail(f"Cobalt responded {r.status_code}")
        except Exception:
            _fail("Cobalt not running")

    # tt command
    tt_ok = _check("tt") or _check("tt.cmd") or (PROJECT_DIR / "tt.cmd").exists()
    if tt_ok:
        _ok("tt command")
    else:
        _fail("tt command")

    print()


# ── Main ────────────────────────────────────────────────────────────────────


def main() -> None:
    args = sys.argv[1:]

    if "--check" in args:
        check_environment()
        return

    if "--cobalt" in args:
        setup_cobalt()
        return

    print("\n╔══════════════════════════════════════════════════╗")
    print("║       OFFLINE TIKTOK — SETUP                    ║")
    print("╚══════════════════════════════════════════════════╝")

    install_system_deps()
    install_pip_deps()
    install_playwright()
    install_wrapper()
    create_library()
    setup_cobalt()

    print("\n╔══════════════════════════════════════════════════╗")
    print("║       SETUP COMPLETE                            ║")
    print("╚══════════════════════════════════════════════════╝\n")
    print("  Next steps:")
    print("    1. Export TikTok cookies to scraper/cookies.json")
    print("    2. tt download -n 20")
    print("    3. tt play\n")


if __name__ == "__main__":
    main()

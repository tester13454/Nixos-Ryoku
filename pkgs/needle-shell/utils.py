"""Shared utilities for needle_shell — path expansion, subprocess execution, sub-agent spawning."""

from __future__ import annotations

import os
import shutil
import subprocess
import sys
from typing import Sequence


# ---------------------------------------------------------------------------
# Path helpers
# ---------------------------------------------------------------------------

def expand_path(path: str) -> str:
    '''Expand ~ and guard against double-expansion (<home>/home/<user>/...).'''
    p = os.path.expanduser(path)
    home = os.path.expanduser("~")
    user = os.path.basename(home.rstrip("/")) or "user"
    prefix = f"{home}/home/{user}/"
    if p.startswith(prefix):
        p = f"{home}/" + p[len(prefix):]
    return p


# ---------------------------------------------------------------------------
# Subprocess runner
# ---------------------------------------------------------------------------

def run(cmd: Sequence[str], timeout: int = 30) -> str:
    """Execute *cmd* and return combined stdout+stderr, trimmed."""
    expanded = [expand_path(c) if isinstance(c, str) else c for c in cmd]
    try:
        result = subprocess.run(
            expanded, capture_output=True, text=True, timeout=timeout,
        )
        out = (result.stdout or "") + (result.stderr or "")
        return out.strip() or "(no output)"
    except FileNotFoundError:
        return f"error: '{expanded[0]}' is not installed or not on PATH"
    except subprocess.TimeoutExpired:
        return "error: command timed out"


def has(binary: str) -> bool:
    """Check whether *binary* is on PATH."""
    return shutil.which(binary) is not None


# ---------------------------------------------------------------------------
# Sub-agent spawning
# ---------------------------------------------------------------------------

def run_subagent(category: str, query: str, timeout: int = 60) -> str:
    """Spawn a specialist agent subprocess and return its stdout.

    The specialist script lives at ``needle_shell.agents.<category>`` and
    receives the original user query as its sole CLI argument.  The call is
    seamless — ``capture_output=True`` keeps all output inside this process.
    """
    module = f"needle_shell.agents.{category}"
    cmd = [sys.executable, "-m", module, query]
    try:
        result = subprocess.run(
            cmd, capture_output=True, text=True, timeout=timeout,
        )
        out = (result.stdout or "") + (result.stderr or "")
        return out.strip() or "(no output)"
    except FileNotFoundError:
        return f"error: agent module '{module}' not found"
    except subprocess.TimeoutExpired:
        return f"error: agent '{category}' timed out"

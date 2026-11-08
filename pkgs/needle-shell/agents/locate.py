"""locate agent — find files/directories by name using fd.

Run directly:  python -m needle_shell.agents.locate "find .py files in ~/Downloads"
"""

from __future__ import annotations

import sys
from typing import Annotated, Optional

import needle
from needle import tool, Field

from needle_shell.utils import run, has

# ---------------------------------------------------------------------------
# Tools
# ---------------------------------------------------------------------------

@tool
def fd_search(
    pattern: Annotated[str, Field(description="Regex or glob for the filename, e.g. 'Format' or '*.py'")],
    path: Annotated[str, Field(description="Directory to search in")] = ".",
    extension: Annotated[Optional[str], Field(description="File extension filter, e.g. 'py'")] = None,
    hidden: Annotated[bool, Field(description="Include hidden files")] = False,
) -> str:
    """Find files or directories by name using fd. Supports regex or glob patterns."""
    cmd = ["fd"]
    if extension:
        cmd += ["--extension", extension]
    if hidden:
        cmd += ["--hidden"]
    if any(c in pattern for c in "*?[{"):
        cmd += ["--glob", pattern, path]
    else:
        cmd += [pattern, path]
    return run(cmd)


TOOLS = [fd_search]

SYSTEM = (
    "Map the user's request to exactly one tool call.\n"
    "Use fd_search for most file-finding tasks — it's fast and supports globs.\n"
    "Path rules: 'Downloads' → ~/Downloads. Absolute paths like '/home/mst/X' → use as-is."
)

# ---------------------------------------------------------------------------
# Agent (importable by router)
# ---------------------------------------------------------------------------

agent = needle.Needle(tools=TOOLS, system=SYSTEM)


def handle(query: str) -> None:
    response = agent.run(query)
    confidence = response.get("confidence")
    results = response.get("results") or []
    if not results:
        reason = response.get("reasoning") or response.get("text") or "no matching tool"
        conf_str = f" (conf: {confidence:.2f})" if confidence is not None else ""
        print(f"[locate] no result{conf_str}: {reason}", file=sys.stderr)
        return
    for result in results:
        print(result)


# ---------------------------------------------------------------------------
# Standalone entry point: python -m needle_shell.agents.locate "query"
# ---------------------------------------------------------------------------

if __name__ == "__main__":
    if len(sys.argv) > 1:
        handle(" ".join(sys.argv[1:]))
    else:
        print("usage: python -m needle_shell.agents.locate \"find .py files\"", file=sys.stderr)

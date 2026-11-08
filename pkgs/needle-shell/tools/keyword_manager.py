"""Keyword management tools for needle_shell.

These tools let users extend, query, and test the keyword system
without editing code. They are callable via:
    python -m needle_shell.tools.keyword_add <tool> <word>
    python -m needle_shell.tools.keyword_list [tool]
    python -m needle_shell.tools.keyword_remove <tool> <word>
    python -m needle_shell.tools.keyword_test <query>
"""
from __future__ import annotations

import json
import sys
from pathlib import Path

# Ensure the parent package is importable
sys.path.insert(0, str(Path(__file__).resolve().parent.parent.parent))

from needle_shell.core.config import load_config, save_config, get_config_path
from needle_shell.core.intent_engine import score_tools, pick_tool


# ─────────────────────────────────────────────────────────────────────
# keyword_add — add a signal word to a tool
# ─────────────────────────────────────────────────────────────────────

def keyword_add(tool: str, word: str) -> str:
    """Add a signal word to a tool's keyword list.

    Usage: keyword_add <tool> <word>
    Example: keyword_add locate "findpy"
    """
    config = load_config()

    if tool not in config["tools"]:
        valid = ", ".join(config["tools"].keys())
        return f"error: unknown tool '{tool}'. Valid tools: {valid}"

    if word in config["tools"][tool]["signals"]:
        return f"'{word}' is already a signal for {tool}"

    config["tools"][tool]["signals"].append(word)
    save_config(config)
    return f"added '{word}' as signal for {tool}"


# ─────────────────────────────────────────────────────────────────────
# keyword_remove — remove a signal word from a tool
# ─────────────────────────────────────────────────────────────────────

def keyword_remove(tool: str, word: str) -> str:
    """Remove a signal word from a tool's keyword list.

    Usage: keyword_remove <tool> <word>
    Example: keyword_remove locate "findpy"
    """
    config = load_config()

    if tool not in config["tools"]:
        valid = ", ".join(config["tools"].keys())
        return f"error: unknown tool '{tool}'. Valid tools: {valid}"

    signals = config["tools"][tool]["signals"]
    if word not in signals:
        return f"'{word}' is not a signal for {tool}"

    signals.remove(word)
    save_config(config)
    return f"removed '{word}' from {tool} signals"


# ─────────────────────────────────────────────────────────────────────
# keyword_list — show current keywords for a tool or all tools
# ─────────────────────────────────────────────────────────────────────

def keyword_list(tool: str | None = None) -> str:
    """List current signal words. If tool is specified, show only that tool.

    Usage: keyword_list [tool]
    Example: keyword_list search
    """
    config = load_config()
    lines = []

    if tool:
        if tool not in config["tools"]:
            valid = ", ".join(config["tools"].keys())
            return f"error: unknown tool '{tool}'. Valid tools: {valid}"
        tools = {tool: config["tools"][tool]}
    else:
        tools = config["tools"]

    for tname, tcfg in tools.items():
        signals = tcfg.get("signals", [])
        lines.append(f"\n{tname} ({len(signals)} signals):")
        for s in signals:
            lines.append(f"  - {s}")

    # Show non-CLI keywords too
    if not tool:
        non_cli = config.get("non_cli", {})
        kws = non_cli.get("keywords", [])
        lines.append(f"\nnon_cli ({len(kws)} keywords):")
        for k in kws:
            lines.append(f"  - {k}")

    return "\n".join(lines)


# ─────────────────────────────────────────────────────────────────────
# keyword_test — test a query against current config
# ─────────────────────────────────────────────────────────────────────

def keyword_test(query: str) -> str:
    """Test how a query is routed with current config.

    Shows the top 3 tool scores and the selected tool.

    Usage: keyword_test <query>
    Example: keyword_test "find py files in src/"
    """
    config = load_config()
    ranked = score_tools(query, config)

    lines = [f"Query: {query}", ""]
    lines.append("Tool scores:")
    for tool, score in ranked[:5]:
        marker = " <-- selected" if tool == ranked[0][0] and score > 0 else ""
        lines.append(f"  {tool:10s} {score:4d}{marker}")

    winner = ranked[0][0] if ranked else "locate"
    if ranked[0][1] <= 0:
        winner = "locate (fallback)"
    lines.append(f"\nSelected: {winner}")

    return "\n".join(lines)


# ─────────────────────────────────────────────────────────────────────
# keyword_help — show documentation
# ─────────────────────────────────────────────────────────────────────

def keyword_help() -> str:
    """Show help for keyword management."""
    config_path = get_config_path()
    return f"""needle_shell keyword management

Commands:
  keyword_add <tool> <word>     Add a signal word to a tool
  keyword_remove <tool> <word>  Remove a signal word from a tool
  keyword_list [tool]           Show current signal words
  keyword_test <query>          Test how a query is routed
  keyword_help                  Show this help message

Tools: locate, search, view, listdir, sysops, print, vram

Config file: {config_path}

Examples:
  keyword_add locate "findpy"
  keyword_add search "scan"
  keyword_list search
  keyword_test "find py files"
  keyword_remove locate "findpy"

Adding patterns (advanced):
  Edit the config file directly to add regex patterns:
    {config_path}

  Each tool has:
    signals:   - list of signal words (exact word match)
    patterns:  - list of regex patterns (substring match)
    weight:    - multiplier for scores (default 1.0)
"""


# ─────────────────────────────────────────────────────────────────────
# CLI entry point
# ─────────────────────────────────────────────────────────────────────

def main():
    if len(sys.argv) < 2:
        print(keyword_help())
        return

    cmd = sys.argv[1]

    if cmd == "add":
        if len(sys.argv) < 4:
            print("Usage: keyword_add <tool> <word>")
            return
        print(keyword_add(sys.argv[2], sys.argv[3]))

    elif cmd == "remove":
        if len(sys.argv) < 4:
            print("Usage: keyword_remove <tool> <word>")
            return
        print(keyword_remove(sys.argv[2], sys.argv[3]))

    elif cmd == "list":
        tool = sys.argv[2] if len(sys.argv) > 2 else None
        print(keyword_list(tool))

    elif cmd == "test":
        if len(sys.argv) < 3:
            print("Usage: keyword_test <query>")
            return
        print(keyword_test(" ".join(sys.argv[2:])))

    elif cmd == "help":
        print(keyword_help())

    else:
        print(f"Unknown command: {cmd}")
        print(keyword_help())


if __name__ == "__main__":
    main()

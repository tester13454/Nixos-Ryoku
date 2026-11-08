"""Config editor for needle_shell — modifies keywords.yaml with safety checks.

This is a REGULAR Python script (not a needle tool) that can be:
  1. Run standalone:   python -m needle_shell.tools.config_editor add locate "rust files"
  2. Called via subprocess by needle agents
 3. Used by the orchestrator to apply config changes safely

Every edit auto-creates a safety snapshot before modifying, so the revert
tool can restore if tests fail.
"""
from __future__ import annotations

import copy
import sys
from pathlib import Path
from typing import Any

import yaml

from needle_shell.core.config import CONFIG_DIR, CONFIG_FILE, DEFAULTS, deep_merge, save_config
from needle_shell.core.snapshot import SnapshotManager


def _load_user_config() -> dict[str, Any]:
    """Load the user's config file (not the merged config, just the overrides)."""
    if not CONFIG_FILE.exists():
        return {}
    try:
        with open(CONFIG_FILE, encoding="utf-8") as f:
            return yaml.safe_load(f) or {}
    except Exception:
        return {}


def _save_user_config(config: dict[str, Any]) -> None:
    """Save the user's config file."""
    CONFIG_DIR.mkdir(parents=True, exist_ok=True)
    with open(CONFIG_FILE, "w", encoding="utf-8") as f:
        yaml.dump(config, f, default_flow_style=False, sort_keys=False)


def _snapshot_before_edit(label: str = "") -> str:
    """Create a safety snapshot before editing. Returns snap_id."""
    mgr = SnapshotManager()
    return mgr.create(label=label or "pre-edit snapshot")


# ── Tool keyword management ──────────────────────────────────────────

def add_signal(
    tool_name: str,
    signal: str,
    snapshot: bool = True,
) -> dict[str, Any]:
    """Add a signal word to a tool."""
    if snapshot:
        _snapshot_before_edit(f"add signal '{signal}' to {tool_name}")

    user_cfg = _load_user_config()
    tools = user_cfg.setdefault("tools", {})
    tool_cfg = tools.setdefault(tool_name, {})
    signals = tool_cfg.setdefault("signals", [])

    if signal in signals:
        return {"success": True, "action": "already_exists", "tool": tool_name, "signal": signal}

    signals.append(signal)
    _save_user_config(user_cfg)

    return {"success": True, "action": "added", "tool": tool_name, "signal": signal}


def remove_signal(
    tool_name: str,
    signal: str,
    snapshot: bool = True,
) -> dict[str, Any]:
    """Remove a signal word from a tool."""
    if snapshot:
        _snapshot_before_edit(f"remove signal '{signal}' from {tool_name}")

    user_cfg = _load_user_config()
    tools = user_cfg.get("tools", {})
    tool_cfg = tools.get(tool_name, {})
    signals = tool_cfg.get("signals", [])

    if signal not in signals:
        return {"success": False, "action": "not_found", "tool": tool_name, "signal": signal}

    signals.remove(signal)
    _save_user_config(user_cfg)

    return {"success": True, "action": "removed", "tool": tool_name, "signal": signal}


def add_pattern(
    tool_name: str,
    pattern: str,
    snapshot: bool = True,
) -> dict[str, Any]:
    """Add a regex pattern to a tool."""
    if snapshot:
        _snapshot_before_edit(f"add pattern to {tool_name}")

    import re
    try:
        re.compile(pattern)
    except re.error as exc:
        return {"success": False, "error": f"invalid regex: {exc}"}

    user_cfg = _load_user_config()
    tools = user_cfg.setdefault("tools", {})
    tool_cfg = tools.setdefault(tool_name, {})
    patterns = tool_cfg.setdefault("patterns", [])

    if pattern in patterns:
        return {"success": True, "action": "already_exists", "tool": tool_name}

    patterns.append(pattern)
    _save_user_config(user_cfg)

    return {"success": True, "action": "added", "tool": tool_name, "pattern": pattern}


def remove_pattern(
    tool_name: str,
    pattern: str,
    snapshot: bool = True,
) -> dict[str, Any]:
    """Remove a regex pattern from a tool."""
    if snapshot:
        _snapshot_before_edit(f"remove pattern from {tool_name}")

    user_cfg = _load_user_config()
    tools = user_cfg.get("tools", {})
    tool_cfg = tools.get(tool_name, {})
    patterns = tool_cfg.get("patterns", [])

    if pattern not in patterns:
        return {"success": False, "action": "not_found", "tool": tool_name}

    patterns.remove(pattern)
    _save_user_config(user_cfg)

    return {"success": True, "action": "removed", "tool": tool_name, "pattern": pattern}


def set_weight(
    tool_name: str,
    weight: float,
    snapshot: bool = True,
) -> dict[str, Any]:
    """Set the weight multiplier for a tool."""
    if snapshot:
        _snapshot_before_edit(f"set weight for {tool_name} to {weight}")

    if weight < 0 or weight > 10:
        return {"success": False, "error": "weight must be between 0 and 10"}

    user_cfg = _load_user_config()
    tools = user_cfg.setdefault("tools", {})
    tool_cfg = tools.setdefault(tool_name, {})
    tool_cfg["weight"] = weight
    _save_user_config(user_cfg)

    return {"success": True, "action": "set", "tool": tool_name, "weight": weight}


# ── Non-CLI pattern management ───────────────────────────────────────

def add_non_cli_pattern(
    pattern: str,
    snapshot: bool = True,
) -> dict[str, Any]:
    """Add a regex pattern to the non-CLI detection list."""
    if snapshot:
        _snapshot_before_edit(f"add non-CLI pattern")

    import re
    try:
        re.compile(pattern)
    except re.error as exc:
        return {"success": False, "error": f"invalid regex: {exc}"}

    user_cfg = _load_user_config()
    non_cli = user_cfg.setdefault("non_cli", {})
    patterns = non_cli.setdefault("patterns", [])

    if pattern in patterns:
        return {"success": True, "action": "already_exists"}

    patterns.append(pattern)
    _save_user_config(user_cfg)

    return {"success": True, "action": "added", "pattern": pattern}


def add_non_cli_keyword(
    keyword: str,
    snapshot: bool = True,
) -> dict[str, Any]:
    """Add an exact-match keyword to the non-CLI list."""
    if snapshot:
        _snapshot_before_edit(f"add non-CLI keyword '{keyword}'")

    user_cfg = _load_user_config()
    non_cli = user_cfg.setdefault("non_cli", {})
    keywords = non_cli.setdefault("keywords", [])

    if keyword in keywords:
        return {"success": True, "action": "already_exists"}

    keywords.append(keyword)
    _save_user_config(user_cfg)

    return {"success": True, "action": "added", "keyword": keyword}


# ── Disambiguation management ────────────────────────────────────────

def add_file_extension(
    ext: str,
    snapshot: bool = True,
) -> dict[str, Any]:
    """Add a file extension to the disambiguation list."""
    if snapshot:
        _snapshot_before_edit(f"add file extension '{ext}'")

    user_cfg = _load_user_config()
    disamb = user_cfg.setdefault("disambiguation", {})
    exts = disamb.setdefault("file_extensions", [])

    if ext in exts:
        return {"success": True, "action": "already_exists"}

    exts.append(ext)
    _save_user_config(user_cfg)

    return {"success": True, "action": "added", "extension": ext}


# ── Bulk operations ──────────────────────────────────────────────────

def reset_to_defaults(snapshot: bool = True) -> dict[str, Any]:
    """Reset config to built-in defaults (removes user overrides)."""
    if snapshot:
        _snapshot_before_edit("reset to defaults")

    # Save a copy of current user config
    old_config = _load_user_config()

    # Clear user config file
    _save_user_config({})

    return {"success": True, "action": "reset", "previous_config": old_config}


def get_current_config() -> dict[str, Any]:
    """Return the fully merged config (defaults + user overrides)."""
    from needle_shell.core.config import load_config
    return load_config()


def get_user_overrides() -> dict[str, Any]:
    """Return only the user's config overrides."""
    return _load_user_config()


def get_defaults() -> dict[str, Any]:
    """Return the built-in defaults."""
    return copy.deepcopy(DEFAULTS)


# ── CLI entry point ───────────────────────────────────────────────────

def main() -> None:
    import argparse

    parser = argparse.ArgumentParser(description="needle_shell config editor")
    sub = parser.add_subparsers(dest="cmd")

    add_sig = sub.add_parser("add-signal", help="Add signal word to tool")
    add_sig.add_argument("tool", help="Tool name (locate, search, view, etc.)")
    add_sig.add_argument("signal", help="Signal word to add")
    add_sig.add_argument("--no-snapshot", action="store_true")

    rm_sig = sub.add_parser("remove-signal", help="Remove signal word from tool")
    rm_sig.add_argument("tool", help="Tool name")
    rm_sig.add_argument("signal", help="Signal word to remove")
    rm_sig.add_argument("--no-snapshot", action="store_true")

    add_pat = sub.add_parser("add-pattern", help="Add regex pattern to tool")
    add_pat.add_argument("tool", help="Tool name")
    add_pat.add_argument("pattern", help="Regex pattern")
    add_pat.add_argument("--no-snapshot", action="store_true")

    rm_pat = sub.add_parser("remove-pattern", help="Remove pattern from tool")
    rm_pat.add_argument("tool", help="Tool name")
    rm_pat.add_argument("pattern", help="Pattern to remove")
    rm_pat.add_argument("--no-snapshot", action="store_true")

    weight_p = sub.add_parser("set-weight", help="Set tool weight")
    weight_p.add_argument("tool", help="Tool name")
    weight_p.add_argument("weight", type=float, help="Weight (0-10)")
    weight_p.add_argument("--no-snapshot", action="store_true")

    sub.add_parser("show", help="Show current config")
    sub.add_parser("show-user", help="Show user overrides only")
    sub.add_parser("show-defaults", help="Show built-in defaults")
    sub.add_parser("reset", help="Reset to defaults")

    args = parser.parse_args()
    snap = not getattr(args, "no_snapshot", False)

    if args.cmd == "add-signal":
        r = add_signal(args.tool, args.signal, snapshot=snap)
    elif args.cmd == "remove-signal":
        r = remove_signal(args.tool, args.signal, snapshot=snap)
    elif args.cmd == "add-pattern":
        r = add_pattern(args.tool, args.pattern, snapshot=snap)
    elif args.cmd == "remove-pattern":
        r = remove_pattern(args.tool, args.pattern, snapshot=snap)
    elif args.cmd == "set-weight":
        r = set_weight(args.tool, args.weight, snapshot=snap)
    elif args.cmd == "show":
        import json
        print(json.dumps(get_current_config(), indent=2))
        return
    elif args.cmd == "show-user":
        import json
        print(json.dumps(get_user_overrides(), indent=2))
        return
    elif args.cmd == "show-defaults":
        import json
        print(json.dumps(get_defaults(), indent=2))
        return
    elif args.cmd == "reset":
        r = reset_to_defaults(snapshot=snap)
    else:
        parser.print_help()
        return

    import json
    print(json.dumps(r, indent=2))
    if not r.get("success"):
        sys.exit(1)


if __name__ == "__main__":
    main()

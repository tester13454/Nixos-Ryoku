"""Configuration loader for needle_shell keyword system.

Users can customize routing keywords via ~/.config/needle_shell/keywords.yaml.
Built-in defaults are always available and can be overridden or extended.
"""
from __future__ import annotations

import copy
import re
from pathlib import Path
from typing import Any

CONFIG_DIR = Path.home() / ".config" / "needle_shell"
CONFIG_FILE = CONFIG_DIR / "keywords.yaml"

# ─────────────────────────────────────────────────────────────────────
# Built-in defaults
# ─────────────────────────────────────────────────────────────────────

DEFAULTS: dict[str, Any] = {
    "tools": {
        "locate": {
            "signals": [
                "find", "files", "file", "where", "locate", "search for files",
                "look for", "find all", "find every", "py files", "js files",
                "rs files", "go files", "ts files", "java files",
            ],
            "patterns": [
                r"\b(find|locate|where)\s+(all\s+)?(the\s+)?",
                r"\bfiles?\b",
                r"\b(py|js|ts|rs|go|c|cpp|java|rb|sh|yaml|json|toml)\s+files?\b",
                r"\bfind\s+all\b",
            ],
            "weight": 1.0,
        },
        "search": {
            "signals": [
                "grep", "search", "text", "string", "contains", "pattern",
                "find text", "find string", "search for", "search in",
                "look inside", "find in files", "search the codebase",
                "case insensitive", "TODO", "FIXME", "HACK", "XXX",
            ],
            "patterns": [
                r"\b(grep|search)\s+for\b",
                r"\bsearch\s+(in|inside|through|within)\b",
                r"\b(text|string|pattern|contains?|matching)\b",
                r"\bfind\s+(text|string|words?)\b",
                r"\bcase\s+insensitive\b",
            ],
            "weight": 1.0,
        },
        "view": {
            "signals": [
                "cat", "head", "tail", "show", "read", "display", "open",
                "view", "contents", "less", "more", "bat",
                "show me", "show the", "i need to see", "i want to see",
                "let me see", "let me view", "display the",
            ],
            "patterns": [
                r"\b(cat|head|tail|bat|less|more|show|read|display|open|view)\s+",
                r"\b(contents?|lines?|bytes?)\s+(of|in)\b",
                r"\b(last|first|top|bottom)\s+\d+\s+lines?\b",
                r"\bshow\s+(me|the)\s+(contents?|file|first|last)\b",
                r"\bi\s+(need|want)\s+to\s+see\b",
                r"\blet\s+me\s+(see|view|read)\b",
            ],
            "weight": 1.0,
        },
        "listdir": {
            "signals": [
                "list", "ls", "tree", "recent", "latest", "newest",
                "directory", "folder", "du", "df", "disk usage", "disk space",
                "last modified", "how much space", "how big", "what is in",
                "what's in", "what's inside", "project structure",
                "show me the directory", "show me what",
            ],
            "patterns": [
                r"\b(ls|list|tree|dir)\s*$",
                r"\b(ls|list|tree|dir)\s+/",
                r"\b(ls|list|tree|dir)\s+\w",
                r"\b(recent|latest|newest|last\s+modified)\b",
                r"\b(disk\s+usage|space|size|du|df)\b",
                r"\b(directory|folder|structure)\b",
                r"\bwhat\s+(is|are|'s)\s+in\b",
                r"\bshow\s+me\s+(what|the\s+(directory|folder|contents))\b",
            ],
            "weight": 1.0,
        },
        "sysops": {
            "signals": [
                "run", "ps", "free", "uptime", "uname", "ping", "curl",
                "wget", "process", "memory", "system", "network",
                "execute", "what processes", "process list",
            ],
            "patterns": [
                r"\b(run|execute|exec)\s+\w+",
                r"\b(ps|free|uptime|uname|df|ss|ip|ping|curl|wget)\b",
                r"\b(what\s+processes|process\s+list|memory\s+usage)\b",
            ],
            "weight": 1.0,
        },
        "vram": {
            "signals": [
                "vram", "ai-vram", "ai vram", "gpu memory", "video memory",
                "resident model", "resident models", "unload model", "unload models",
                "clear vram", "evict", "evict model", "llama status", "llama stop",
                "tts status", "tts stop", "free vram", "used vram",
            ],
            "patterns": [
                r"\bai[- ]?vram\b",
                r"\bvram\b",
                r"\bunload\s+(?:model|models)\b",
                r"\b(?:clear|free)\s+vram\b",
                r"\bevict\b",
                r"\bllama\s+(?:status|stop)\b",
                r"\btts\s+(?:status|stop)\b",
                r"\bresident\s+model",
            ],
            "weight": 1.0,
        },
        "print": {
            "signals": [
                "print", "lp", "printer", "copies", "landscape", "duplex",
                "send to printer", "printing", "print this", "print the",
                "hard copy", "paper",
            ],
            "patterns": [
                r"\b(print|lp)\s+",
                r"\b(send\s+to|printer|copies)\b",
                r"\b(landscape|portrait|duplex|double.sided)\b",
                r"\bprint\s+(this|the|that|file|document)\b",
            ],
            "weight": 1.0,
        },
    },
    "non_cli": {
        "patterns": [
            r"\b(what|who|how|why|when|where)\s+(is|are|was|were)\s+(the|a|an|your|my)\b",
            r"\b(who|how)\s+(do|does|did|can|could|would|should)\s+\w+\b",
            r"\b(tell me|explain|translate|write me|summarize|describe)\b",
            r"^(?:hello|hi|hey|thanks|thank you|good morning|good evening|good night)$",
            r"\b(what time|what day|what date|what year)\b",
            r"\b(how do I|how to|how can I)\b.*\b(learn|study|make|build|create)\b",
            r"^\s*\d+\s*[\+\-\*\/]\s*\d+\s*$",
            r"\b(weather|temperature|forecast|rain|sunny|cloudy|is it raining)\b",
            r"\b(boiling point|speed of light|capital of|largest planet|meaning of life)\b",
            r"\b(do fish|is the sky|color of)\b",
            r"\bwrite\s+(me\s+)?(a\s+)?(poem|story|song|joke)\b",
            r"\b(2|one)\s*\+\s*(2|one)\b",
        ],
        "keywords": [
            "hello", "hi", "hey", "thanks", "thank you", "goodbye", "bye",
            "yes", "no", "please", "good morning", "good evening", "good night",
            "how are you", "what's up", "sup", "cool", "nice", "great",
            "ok", "okay", "sure", "alright", "sounds good",
        ],
    },
    "disambiguation": {
        "file_extensions": [
            "py", "js", "ts", "rs", "go", "c", "cpp", "h", "hpp",
            "java", "rb", "sh", "bash", "zsh", "fish",
            "yaml", "yml", "json", "toml", "ini", "cfg", "conf",
            "md", "txt", "rst", "html", "css", "scss", "less",
            "xml", "sql", "csv", "log",
        ],
        "directory_hints": ["/"],
        "uppercase_is_search": True,
        "bare_command_is_sysops": [
            "ps", "free", "uptime", "uname", "df", "ss", "ip", "ping",
            "curl", "wget", "ls", "cat", "grep",
        ],
    },
}


# ─────────────────────────────────────────────────────────────────────
# Config loader
# ─────────────────────────────────────────────────────────────────────

def deep_merge(base: dict, override: dict) -> dict:
    """Deep merge override into base. Lists are extended, not replaced."""
    result = copy.deepcopy(base)
    for key, value in override.items():
        if key in result and isinstance(result[key], dict) and isinstance(value, dict):
            result[key] = deep_merge(result[key], value)
        elif key in result and isinstance(result[key], list) and isinstance(value, list):
            # Extend lists, avoiding duplicates
            for item in value:
                if item not in result[key]:
                    result[key].append(item)
        else:
            result[key] = copy.deepcopy(value)
    return result


def load_config() -> dict:
    """Load user config, merging with built-in defaults."""
    config = copy.deepcopy(DEFAULTS)
    if CONFIG_FILE.exists():
        try:
            import yaml
            with open(CONFIG_FILE) as f:
                user_config = yaml.safe_load(f)
            if user_config:
                config = deep_merge(config, user_config)
        except Exception:
            pass  # Fall back to defaults on parse error
    return config


def save_config(config: dict) -> None:
    """Save config to user's file."""
    import yaml
    CONFIG_DIR.mkdir(parents=True, exist_ok=True)
    with open(CONFIG_FILE, "w") as f:
        yaml.dump(config, f, default_flow_style=False, sort_keys=False)


def get_config_path() -> Path:
    """Return the path to the user config file."""
    return CONFIG_FILE

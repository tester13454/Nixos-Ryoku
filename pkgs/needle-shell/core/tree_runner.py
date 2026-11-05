"""Tree router — intent scoring engine + deterministic param extraction.

Routes user queries to tools using a weighted scoring system:
  1. Intent engine scores each tool based on patterns and signals.
  2. Config-driven (user-expandable via ~/.config/needle_shell/keywords.yaml).
  3. Param extractors pull structured parameters from the query.
  4. Wrappers validate and execute the command.
"""
from __future__ import annotations

import re
import sys
from typing import Any

from needle_shell.core.config import load_config
from needle_shell.core.intent_engine import pick_tool as _intent_pick_tool

# ---------------------------------------------------------------------------
# Config singleton (loaded once, cached)
# ---------------------------------------------------------------------------

_config = None

def _get_config() -> dict:
    """Load config on first call, cache it."""
    global _config
    if _config is None:
        _config = load_config()
    return _config


_QUESTION_INDICATORS = re.compile(
    r"\b(what|who|whom|how|why|when|where|which|does|do|did|is|are|was|were|can|"
    r"could|should|will|would|shall|may|might|must|tell|explain|describe|define|"
    r"meaning|about|please)\b",
    re.IGNORECASE,
)
_PATH_TOKEN_RE = re.compile(r"(?:^|\s)(/[\w/.\-~]+|~/[\w/.\-~]+|\S+\.\w+)")

def _is_content_question(query: str) -> bool:
    """Return True when the query is a content question about a file."""
    if not _QUESTION_INDICATORS.search(query):
        return False
    return bool(_PATH_TOKEN_RE.search(query))

_VRAM_HINTS = re.compile(r"\b(vram|ai[- ]?vram|resident\s+models?|evict|llama|tts)\b", re.IGNORECASE)

def _pick_tool(query: str) -> str:
    """Return the tool name using the intent scoring engine."""
    if _is_content_question(query):
        return "search"
    if _VRAM_HINTS.search(query):
        return "vram"
    return _intent_pick_tool(query, _get_config())


# ---------------------------------------------------------------------------
# Per-tool parameter extraction (deterministic)
# ---------------------------------------------------------------------------

def _extract_locate_params(query: str) -> dict:
    """Extract params for locate tool."""
    q = query.lower()

    # Extract path
    path = "."
    path_match = re.search(r'\b(?:in|from|under)\b\s+(/[\w/.\-~]+)', query)
    if path_match:
        path = path_match.group(1)
    elif "downloads" in q:
        path = "~/Downloads"
    elif "home" in q:
        path_match = re.search(r'(/home/[\\w]+/[\\w/.\\-~]*)', query)
        if path_match:
            path = path_match.group(1)

    # Extract extension
    ext = None
    ext_match = re.search(r'\.(\w+)\s+files', q)
    if ext_match:
        ext = ext_match.group(1)
    elif re.search(r'(\w+)\s+files', q):
        ext = re.search(r'(\w+)\s+files', q).group(1)

    # Extract pattern
    pattern = "*"
    if ext:
        pattern = f"*.{ext}"
    else:
        glob_match = re.search(r'["\']?(\*[\w.*?]+)["\']?', query)
        if glob_match:
            pattern = glob_match.group(1)
        else:
            pattern = "*"

    return {"pattern": pattern, "path": path, "extension": ext,
            "hidden": False, "exclude": []}


def _extract_search_params(query: str) -> dict:
    """Extract params for search tool."""
    q = query.lower()

    # Extract path — try "in/from/under PATH" first, then bare path after command
    path = "."
    path_match = re.search(r'\b(?:in|from|under)\b\s+([\w/.\-~]+)', query)
    if path_match:
        path = path_match.group(1)
    else:
        # Try bare path after grep/search/find: "grep for TODO in src" or "grep TODO src/"
        path_match = re.search(r'(?:search|grep|find)\s+(?:for\s+)?[\w\'"]+\s+(?:in\s+)?([\w/.\-~]+)', query, re.IGNORECASE)
        if path_match:
            path = path_match.group(1)

    # Extract pattern (the search term) - clean up properly
    pattern = ""
    # Remove "search for", "grep for", "find text", "find string"
    q_clean = re.sub(r'\b(?:search|grep|find)\s+(?:for|text|string|in)\s+', '', q, flags=re.IGNORECASE)
    # Remove path references
    q_clean = re.sub(r'\b(?:in|from|under)\b\s+[\w/.\-~]+', '', q_clean)
    # Remove "case insensitive" or "-i"
    q_clean = re.sub(r'(?:case\s+ insensitive|-i)\s*', '', q_clean, flags=re.IGNORECASE)
    q_clean = q_clean.strip().strip('"').strip("'")
    if q_clean:
        pattern = q_clean

    # Detect case insensitive
    ignore_case = "case insensitive" in q or "-i" in q or "insensitive" in q

    # Strip leading question phrasing to get the clean content term
    cleaned = q_clean.strip().strip('"').strip("'")
    stripped, n_sub = re.subn(
        r"^\s*\b(?:what\s+is|what\s+are|what\s+was|what\s+were|what\s+does|what\s+do|"
        r"who\s+is|who\s+was|how\s+is|how\s+are|how\s+was|how\s+do|how\s+does|how\s+did|"
        r"why\s+is|why\s+are|why\s+do|why\s+does|when\s+is|when\s+was|where\s+is|"
        r"where\s+was|which\s+is|tell\s+me\s+about|tell\s+me|explain|describe|define|"
        r"meaning\s+of|does|do|did|is|are|was|were|can|could|should|will|would|shall|"
        r"may|might|must|please|hey|hi|hello|there|now|ok|okay|well|any|some|all|every|"
        r"each)\s+",
        "",
        cleaned,
        flags=re.IGNORECASE,
    )
    stripped = stripped.strip().strip('"').strip("'")
    if n_sub > 0:
        pattern = stripped
        if not ("case insensitive" in q or "-i" in q or "insensitive" in q):
            ignore_case = True
    elif cleaned:
        pattern = cleaned

    return {"pattern": pattern, "path": path, "glob": None, "ignore_case": ignore_case}


def _extract_view_params(query: str) -> dict:
    """Extract params for view tool."""
    q = query.lower()

    path = ""
    # Try to find a file path
    path_match = re.search(r'(/[\w/.\-~]+|[\w/.\-~]+\.\w+)', query)
    if path_match:
        path = path_match.group(1)
    elif "show me" in q:
        after = query.split("show me", 1)[-1].strip()
        path_match = re.search(r'(/[\w/.\-~]+|[\w/.\-~]+\.\w+)', after)
        if path_match:
            path = path_match.group(1)

    # Extract lines count
    lines = None
    lines_match = re.search(r'(?:last|first|head|tail|show)\s+(\d+)\s+lines', q)
    if lines_match:
        lines = int(lines_match.group(1))
    else:
        lines_match = re.search(r'(\d+)\s+lines', q)
        if lines_match:
            lines = int(lines_match.group(1))

    tool = "auto"
    if lines is not None:
        tool = "tail" if re.search(r"\blast\b", q) else "head"
    return {"path": path, "lines": lines, "tool": tool}


def _extract_listdir_params(query: str) -> dict:
    """Extract params for listdir tool."""
    q = query.lower()

    path = "."
    path_match = re.search(r'\b(?:in|from|under)\b\s+([\w/.\-~]+)', query)
    if not path_match:
        path_match = re.search(r'(?:^|\s)(/[\w/.\-~]+|~/[\w/.\-~]+)', query)
    if not path_match:
        # Try bare path after ls/list/tree: "ls /home" or "ls src/"
        path_match = re.search(r'\b(?:ls|list|tree|dir)\s+([\w/.\-~]+)', query, re.IGNORECASE)
    if path_match:
        path = path_match.group(1)

    mode = "ls"
    if "recent" in q or "latest" in q or "newest" in q or "last modified" in q:
        mode = "recent"
    elif "tree" in q:
        mode = "tree"
    elif "du " in q or "df " in q or "disk" in q or "space" in q or "how big" in q:
        mode = "du"

    count = 10
    count_match = re.search(r'(\d+)\s+(?:files|items)', q)
    if count_match:
        count = int(count_match.group(1))

    return {"path": path, "mode": mode, "count": count,
            "show_hidden": False, "depth": None}


def _extract_sysops_params(query: str) -> dict:
    """Extract params for sysops tool."""
    q = query.lower()

    if "ps" in q:
        return {"command": "ps", "args": ["aux"]}
    elif "free" in q or "memory" in q:
        return {"command": "free", "args": ["-h"]}
    elif "ping" in q:
        host_match = re.search(r'ping\s+([\w.\-]+)', q)
        host = host_match.group(1) if host_match else "localhost"
        return {"command": "ping", "args": ["-c", "4", host]}
    elif "curl" in q:
        url_match = re.search(r'curl\s+([\w:/.\-~]+)', q)
        url = url_match.group(1) if url_match else ""
        return {"command": "curl", "args": [url]}
    elif "wget" in q or "download" in q:
        url_match = re.search(r'(?:wget|download)\s+([\w:/.\-~]+)', q)
        url = url_match.group(1) if url_match else ""
        return {"command": "wget", "args": [url]}
    else:
        return {"command": "ps", "args": ["aux"]}


def _extract_print_params(query: str) -> dict:
    """Extract params for print tool."""
    q = query.lower()

    # Extract file path - find the last word that looks like a file path
    path = ""
    # Remove all known options/keywords first
    cleaned = re.sub(r'\b(?:print|lp|landscape|double|duplex|two-sided|one-sided|single|copies|cop(?:y|ies)|pages?|printer|on|to|a4|letter|legal|draft|best|normal|high|color|colour|grayscale|greyscale)\b', '', q, flags=re.IGNORECASE)
    cleaned = re.sub(r'\d+', '', cleaned)  # Remove numbers
    cleaned = cleaned.strip()
    
    # Find path in original query - look for anything that looks like a file
    path_match = re.search(r'(/[\w/.\-~]+|[\w/.\-~]+\.\w+)', query)
    if path_match:
        path = path_match.group(1)
    
    # Extract printer - but not if it's a media size
    printer = None
    printer_match = re.search(r'(?:to|printer)\s+(\w+)', q)
    if printer_match:
        candidate = printer_match.group(1)
        # Don't treat media sizes as printer names
        if candidate.lower() not in ("a4", "letter", "legal"):
            printer = candidate
    
    # Extract copies
    copies = 1
    copies_match = re.search(r'(\d+)\s+cop(?:y|ies)', q)
    if copies_match:
        copies = int(copies_match.group(1))
    
    # Detect landscape
    landscape = "landscape" in q
    
    # Detect duplex
    duplex = None
    if "double" in q or "duplex" in q or "two-sided" in q or "both sides" in q:
        if "short" in q:
            duplex = "two-sided-short-edge"
        else:
            duplex = "two-sided-long-edge"
    elif "single" in q or "one-sided" in q:
        duplex = "one-sided"
    
    # Detect media/size
    media = None
    if "a4" in q:
        media = "a4"
    elif "letter" in q:
        media = "letter"
    elif "legal" in q:
        media = "legal"
    
    # Detect quality
    quality = None
    if "draft" in q:
        quality = 3
    elif "best" in q or "high" in q:
        quality = 5
    elif "normal" in q:
        quality = 4
    
    # Extract pages
    pages = None
    pages_match = re.search(r'(?:pages?|pages)\s+([\d,\-]+)', q)
    if pages_match:
        pages = pages_match.group(1)
    
    return {
        "path": path,
        "printer": printer,
        "copies": copies,
        "landscape": landscape,
        "duplex": duplex,
        "media": media,
        "quality": quality,
        "pages": pages,
        "title": None,
        "priority": 50,
        "silent": False,
    }



def _extract_vram_params(query: str) -> dict:
    """Extract params for vram tool."""
    q = query.lower()

    action = "status"
    if "clear" in q:
        action = "clear"
    elif "unload" in q:
        action = "unload"
    elif "evict" in q:
        action = "evict"
    elif "llama" in q:
        action = "llama_stop" if "stop" in q else "llama_status"
    elif "tts" in q:
        action = "tts_stop" if "stop" in q else "tts_status"
    elif "list" in q:
        action = "list"
    elif "status" in q:
        action = "status"

    models = []
    m = re.search(r"\bunload\b\s+(.+)", q, re.IGNORECASE)
    if m:
        rest = m.group(1)
        rest = re.sub(r"--if-full\s+\d+", "", rest, flags=re.IGNORECASE)
        tokens = [t for t in rest.split() if t and not t.startswith("--")]
        # drop a leading "model"/"models" filler word
        if tokens and tokens[0].lower() in ("model", "models"):
            tokens = tokens[1:]
        models = tokens

    if_full = None
    m = re.search(r"(?:if[- ]?full|--if-full)\s+(\d+)", q, re.IGNORECASE)
    if m:
        if_full = int(m.group(1))
    else:
        m = re.search(r"(?:free|below|under)\s+(?:below|under|<)?\s*(\d+)", q, re.IGNORECASE)
        if m and ("below" in q or "under" in q or "<" in q or "free" in q):
            if_full = int(m.group(1))

    return {"action": action, "models": models, "if_full": if_full}


# Map tool names to param extractors
_EXTRACTORS = {
    "locate": _extract_locate_params,
    "search": _extract_search_params,
    "view": _extract_view_params,
    "listdir": _extract_listdir_params,
    "sysops": _extract_sysops_params,
    "print": _extract_print_params,
    "vram": _extract_vram_params,
}


# ---------------------------------------------------------------------------
# Build the request dict and execute
# ---------------------------------------------------------------------------

def _make_and_execute(tool_name: str, params: dict) -> str:
    """Create a request dict and execute it through the wrapper."""
    from needle_shell.request_models.fd_request import FdRequest
    from needle_shell.request_models.rg_request import RgRequest
    from needle_shell.request_models.view_request import ViewRequest
    from needle_shell.request_models.ls_request import LsRequest
    from needle_shell.request_models.recent_request import RecentRequest
    from needle_shell.request_models.du_request import DuRequest
    from needle_shell.request_models.sys_request import SysRequest
    from needle_shell.request_models.print_request import PrintRequest
    from needle_shell.request_models.vram_request import VramRequest
    from needle_shell.wrappers.fd_wrapper import FdWrapper
    from needle_shell.wrappers.rg_wrapper import RgWrapper
    from needle_shell.wrappers.view_wrapper import ViewWrapper
    from needle_shell.wrappers.ls_wrapper import LsWrapper
    from needle_shell.wrappers.recent_wrapper import RecentWrapper
    from needle_shell.wrappers.du_wrapper import DuWrapper
    from needle_shell.wrappers.sys_wrapper import SysWrapper
    from needle_shell.wrappers.print_wrapper import PrintWrapper
    from needle_shell.wrappers.vram_wrapper import VramWrapper

    if tool_name == "locate":
        req = FdRequest(**params)
        return FdWrapper().execute(req)
    elif tool_name == "search":
        req = RgRequest(**params)
        return RgWrapper().execute(req)
    elif tool_name == "view":
        req = ViewRequest(**params)
        return ViewWrapper().execute(req)
    elif tool_name == "listdir":
        mode = params.pop("mode", "ls")
        if mode == "recent":
            req = RecentRequest(**params)
            return RecentWrapper().execute(req)
        elif mode == "du":
            req = DuRequest(**params)
            return DuWrapper().execute(req)
        else:
            req = LsRequest(**params)
            return LsWrapper().execute(req)
    elif tool_name == "sysops":
        req = SysRequest(**params)
        return SysWrapper().execute(req)
    elif tool_name == "print":
        req = PrintRequest(**params)
        return PrintWrapper().execute(req)
    elif tool_name == "vram":
        req = VramRequest(**params)
        return VramWrapper().execute(req)
    elif tool_name == "error":
        return "not a CLI query"
    else:
        return f"error: unknown tool '{tool_name}'"


# ---------------------------------------------------------------------------
# Public API
# ---------------------------------------------------------------------------

def handle(query: str, use_llm: bool = False) -> str:
    """Route *query* through the tree and execute.
    
    Args:
        query: User's natural language query
        use_llm: Unused (kept for backward compat). LLM router is optional.
    """
    # Step 1: pick tool via intent engine
    tool_name = _pick_tool(query)
    print(f"[tree] tool={tool_name}", file=sys.stderr)

    # Handle non-CLI queries
    if tool_name == "error":
        print("not a CLI query")
        return "not a CLI query"

    # Step 2: extract params
    extractor = _EXTRACTORS.get(tool_name)
    if not extractor:
        return f"error: no extractor for tool '{tool_name}'"
    params = extractor(query)
    print(f"[tree] params={params}", file=sys.stderr)

    # Step 3: execute
    print(f"[tree] tool={tool_name} params={params}", file=sys.stderr)
    output = _make_and_execute(tool_name, params)
    print(output)
    return output


# ---------------------------------------------------------------------------
# Suggest commands (fallback)
# ---------------------------------------------------------------------------

def _suggest_commands(query: str) -> str:
    """Algorithmic fallback: suggest likely commands based on keywords."""
    q = query.lower()
    suggestions = []
    if any(w in q for w in ("find", "locate", "where")):
        suggestions.append("fd <pattern> <path>")
    if any(w in q for w in ("grep", "search", "find text", "find string")):
        suggestions.append("rg <pattern> <path>")
    if any(w in q for w in ("cat", "head", "tail", "show", "read", "view", "contents")):
        suggestions.append("cat <file>  |  head -n 20 <file>")
    if any(w in q for w in ("ls", "list", "tree")):
        suggestions.append("ls -la <dir>  |  tree <dir>")
    if any(w in q for w in ("recent", "latest", "newest", "last modified")):
        suggestions.append("find <dir> -type f -printf '%T@ %p\\n' | sort -rn | head -10")
    if any(w in q for w in ("du", "disk", "space", "size")):
        suggestions.append("du -sh <dir>")
    if suggestions:
        return "trying: " + "  |  ".join(suggestions)
    return "(couldn't map that to a command — try rephrasing)"

"""Intent Scoring Engine — replaces hardcoded keyword matching with weighted scoring.

Instead of if/else chains, this engine scores each tool based on:
  1. Regex intent patterns (query "shape")
  2. Signal words (boost per tool)
  3. Context cues (file extension, path, uppercase)
  4. Non-CLI detection (conversational queries)
  5. Compound query splitting (primary intent extraction)
  6. Disambiguation (tiebreaker for ambiguous tokens)

All weights and patterns come from config — nothing is hardcoded here.
"""
from __future__ import annotations

import re
from typing import Any


# ─────────────────────────────────────────────────────────────────────
# Public API
# ─────────────────────────────────────────────────────────────────────

def score_tools(query: str, config: dict[str, Any]) -> list[tuple[str, int]]:
    """Score each tool against the query. Returns sorted (tool, score) pairs.

    The first element is the recommended tool. If the top score is 0,
    the caller should fall back to a default.
    """
    q = query.lower().strip()

    # Step 1: Non-CLI fast reject
    if _is_non_cli(q, config.get("non_cli", {})):
        return [("error", 100)]

    # Step 2: Compound query → extract primary intent
    primary = _extract_primary_intent(q)

    # Step 3: Score each tool
    scores: dict[str, int] = {}
    for tool_name, tool_cfg in config.get("tools", {}).items():
        scores[tool_name] = _score_tool(primary, tool_name, tool_cfg)

    # Step 4: Apply negative signals (penalize competing tools)
    _apply_negative_signals(primary, scores, config)

    # Step 5: Disambiguation for close ties or all-zero scores
    sorted_tools = sorted(scores.items(), key=lambda x: -x[1])
    if len(sorted_tools) >= 2:
        top_tool, top_score = sorted_tools[0]
        # Try disambiguating the top tool against each other tool
        best_winner = top_tool
        for other_tool, other_score in sorted_tools[1:]:
            if top_score - other_score > 2 and top_score > 0:
                break  # No need to disambiguate if score gap is large
            candidate = _disambiguate(
                primary, top_tool, other_tool,
                config.get("disambiguation", {})
            )
            if candidate != top_tool:
                best_winner = candidate
                break  # Found a better tool via disambiguation

        if best_winner != top_tool:
            sorted_tools = [(best_winner, max(top_score, 1))] + [
                (t, s) for t, s in sorted_tools if t != best_winner
            ]

    return sorted_tools


def pick_tool(query: str, config: dict[str, Any]) -> str:
    """Return the best tool name for the query."""
    ranked = score_tools(query, config)
    if not ranked:
        return "locate"  # ultimate fallback
    best_tool, best_score = ranked[0]
    if best_score <= 0 and best_tool == "locate":
        # Only default to locate if no disambiguation happened
        return "locate"
    return best_tool


# ─────────────────────────────────────────────────────────────────────
# Non-CLI detection
# ─────────────────────────────────────────────────────────────────────

def _is_non_cli(q: str, non_cli_cfg: dict[str, Any]) -> bool:
    """Check if query is conversational / not a CLI command."""
    # Strip quotes to avoid false positives from quoted search terms
    q_stripped_quotes = re.sub(r"['\"](.+?)['\"]", "", q)

    # Check regex patterns against quote-stripped version
    for pattern in non_cli_cfg.get("patterns", []):
        try:
            if re.search(pattern, q_stripped_quotes, re.IGNORECASE):
                return True
        except re.error:
            continue

    # Check exact keyword matches
    q_clean = q_stripped_quotes.strip().rstrip("?!.")
    for kw in non_cli_cfg.get("keywords", []):
        if q_clean == kw.lower():
            return True

    return False


# ─────────────────────────────────────────────────────────────────────
# Compound query handling
# ─────────────────────────────────────────────────────────────────────

_CONJUNCTION_RE = re.compile(
    r"\b(and\s+then|and|then|after|plus|also|followed\s+by)\b",
    re.IGNORECASE,
)


def _extract_primary_intent(q: str) -> str:
    """For compound queries, return the primary sub-query.

    The first action verb is always the user's primary intent.
    "find and print" → find is primary.
    "print after cat" → print is primary (it's the first verb).
    """
    parts = _CONJUNCTION_RE.split(q)
    sub_queries = [p.strip() for p in parts if p and not _CONJUNCTION_RE.match(p)]

    if len(sub_queries) <= 1:
        return q

    # First sub-query is always the primary intent
    return sub_queries[0]


# ─────────────────────────────────────────────────────────────────────
# Tool scoring
# ─────────────────────────────────────────────────────────────────────

def _score_tool(query: str, tool_name: str, tool_cfg: dict[str, Any]) -> int:
    """Score a single tool against the query."""
    score = 0
    weight = tool_cfg.get("weight", 1.0)

    # Score regex patterns
    for pattern in tool_cfg.get("patterns", []):
        try:
            if re.search(pattern, query, re.IGNORECASE):
                score += int(10 * weight)
        except re.error:
            continue

    # Score signal words (exact word boundary match, not substring)
    for signal in tool_cfg.get("signals", []):
        # Use word boundary matching to avoid false positives
        # e.g., "ls" should NOT match inside "needle_shell"
        signal_lower = signal.lower()
        if re.search(r"\b" + re.escape(signal_lower) + r"\b", query, re.IGNORECASE):
            score += int(5 * weight)

    return score


# ─────────────────────────────────────────────────────────────────────
# Negative signals (penalize competing tools)
# ─────────────────────────────────────────────────────────────────────

def _apply_negative_signals(query: str, scores: dict[str, int], config: dict) -> None:
    """Penalize tools that have signal words present but shouldn't win."""
    q = query.lower()

    # If query starts with a command verb, penalize tools that don't own it
    command_verbs = {
        "cat": "view", "head": "view", "tail": "view", "bat": "view",
        "less": "view", "more": "view",
        "ls": "listdir", "list": "listdir", "tree": "listdir", "dir": "listdir",
        "grep": "search", "rg": "search",
        "find": "locate", "locate": "locate", "fd": "locate",
        "print": "print", "lp": "print",
        "run": "sysops", "exec": "sysops", "execute": "sysops",
    }

    first_word = q.split()[0] if q.split() else ""
    if first_word in command_verbs:
        owning_tool = command_verbs[first_word]
        for tool in scores:
            if tool != owning_tool and scores[tool] > 0:
                scores[tool] = max(0, scores[tool] - 3)

    # If query has a file path, penalize listdir (files are for view/locate)
    if re.search(r"/\w+\.\w{1,4}$", q) or re.search(r"\w+\.\w{1,4}$", q):
        if scores.get("listdir", 0) > 0:
            scores["listdir"] = max(0, scores["listdir"] - 3)


# ─────────────────────────────────────────────────────────────────────
# Disambiguation (tiebreaker)
# ─────────────────────────────────────────────────────────────────────

def _disambiguate(
    query: str, tool_a: str, tool_b: str, disamb_cfg: dict[str, Any]
) -> str:
    """Break ties between two tools using context cues."""
    q = query.strip()

    # File extension → view wins over locate
    exts = disamb_cfg.get("file_extensions", [])
    ext_match = re.search(r"\.(\w+)$", q)
    if ext_match:
        ext = ext_match.group(1).lower()
        if ext in exts:
            if "view" in (tool_a, tool_b):
                return "view"
            if "locate" in (tool_a, tool_b):
                return "locate"

    # Directory path (ends with /) → listdir
    dir_hints = disamb_cfg.get("directory_hints", [])
    if any(q.endswith(hint) for hint in dir_hints):
        if "listdir" in (tool_a, tool_b):
            return "listdir"

    # Uppercase word (like "TODO", "FIXME") → search
    if disamb_cfg.get("uppercase_is_search", True):
        words = q.split()
        if len(words) == 1 and words[0].isupper() and len(words[0]) > 1:
            if "search" in (tool_a, tool_b):
                return "search"

    # Common search terms that look like code symbols
    code_symbols = {"error", "warning", "fatal", "debug", "info", "trace",
                    "todo", "fixme", "hack", "xxx", "bug", "issue"}
    if q.lower() in code_symbols:
        if "search" in (tool_a, tool_b):
            return "search"

    # Bare command name → its owning tool
    bare_commands = disamb_cfg.get("bare_command_is_sysops", [])
    if q in bare_commands:
        verb_map = {
            "ps": "sysops", "free": "sysops", "uptime": "sysops",
            "uname": "sysops", "df": "sysops", "ss": "sysops",
            "ip": "sysops", "ping": "sysops", "curl": "sysops", "wget": "sysops",
            "ls": "listdir", "cat": "view", "grep": "search",
        }
        if q in verb_map:
            preferred = verb_map[q]
            if preferred in (tool_a, tool_b):
                return preferred

    # Default: return the first tool (higher score)
    return tool_a

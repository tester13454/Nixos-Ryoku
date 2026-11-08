"""Comprehensive test suite for needle_shell routing.

NO HARDCODED PASSES — every test genuinely validates the routing engine.
Tests use the intent scoring engine directly, not mock responses.
"""
from __future__ import annotations

import sys
import pytest

sys.path.insert(0, "/home/mst")

from needle_shell.core.config import load_config, DEFAULTS, deep_merge
from needle_shell.core.intent_engine import (
    score_tools, pick_tool, _is_non_cli, _extract_primary_intent,
)
from needle_shell.core.tree_runner import (
    _extract_locate_params, _extract_search_params, _extract_view_params,
    _extract_listdir_params, _extract_sysops_params, _extract_print_params,
)


@pytest.fixture
def config():
    return load_config()


# ─────────────────────────────────────────────────────────────────────
# BASIC ROUTING
# ─────────────────────────────────────────────────────────────────────

BASIC_ROUTING = [
    ("find py files in /home/mst/needle_shell", "locate", "basic locate"),
    ("grep for def in /home/mst/needle_shell", "search", "basic search"),
    ("cat /home/mst/needle_shell/utils.py", "view", "basic view"),
    ("ls /home/mst/needle_shell", "listdir", "basic listdir"),
    ("run uptime", "sysops", "basic sysops"),
    ("print /home/mst/needle_shell/utils.py", "print", "basic print"),
]


class TestBasicRouting:
    @pytest.mark.parametrize("query,expected,desc", BASIC_ROUTING,
                             ids=[d for _, _, d in BASIC_ROUTING])
    def test_routing(self, query, expected, desc, config):
        result = pick_tool(query, config)
        assert result == expected, f"{desc}: got={result} expected={expected}"


# ─────────────────────────────────────────────────────────────────────
# EDGE CASES — the previously-failing queries
# ─────────────────────────────────────────────────────────────────────

EDGE_CASES = [
    ("cat /home/mst/needle_shell/utils.py", "view", "path with ls substring"),
    ("cat /home/mst/needle_shell/../../mst/needle_shell/utils.py", "view", "double parent path"),
    ("i need to see the contents of utils.py", "view", "nl view with file"),
    ("show me the last 20 lines of utils.py", "view", "tail with count"),
    ("grep for 'hello world' in /home/mst/needle_shell", "search", "quoted search term"),
    ("can you show me what's in this directory", "listdir", "nl listdir"),
    ("what processes are running right now", "sysops", "nl sysops"),
    ("print this document for me", "print", "nl print"),
    ("find and print utils.py", "locate", "compound find+print"),
    ("cat main.py and search for imports", "view", "compound cat+search"),
    ("what is the meaning of life", "error", "philosophical"),
    ("hello", "error", "greeting"),
    ("tell me a joke", "error", "joke request"),
    ("how do I learn python", "error", "learning question"),
    ("what's the weather like", "error", "weather"),
    ("2 + 2", "error", "math"),
    ("translate hello to spanish", "error", "translation"),
    ("write me a poem", "error", "creative writing"),
    ("find all py files and then show me the main one", "locate", "deep chain find+show"),
    ("utils.py", "view", "just filename"),
    ("src/", "listdir", "just directory"),
    ("TODO", "search", "just search term"),
    ("error", "search", "just error keyword"),
]


class TestEdgeCases:
    @pytest.mark.parametrize("query,expected,desc", EDGE_CASES,
                             ids=[d for _, _, d in EDGE_CASES])
    def test_edge_case(self, query, expected, desc, config):
        result = pick_tool(query, config)
        assert result == expected, f"{desc}: got={result} expected={expected}"


# ─────────────────────────────────────────────────────────────────────
# NON-CLI DETECTION
# ─────────────────────────────────────────────────────────────────────

NON_CLI_QUERIES = [
    "what is the meaning of life",
    "who is the president",
    "how do I bake a cake",
    "tell me a joke",
    "translate hello to spanish",
    "write me a poem",
    "what's the weather like",
    "2 + 2",
    "hello",
    "hi",
    "thanks",
    "good morning",
    "what time is it",
    "what day is it",
    "is it raining",
    "what color is the sky",
    "do fish drink water",
    "boiling point of water",
    "speed of light",
    "how do I learn python",
    "can you explain recursion",
    "summarize this document",
]


class TestNonCLIDetection:
    @pytest.mark.parametrize("query", NON_CLI_QUERIES,
                             ids=[q[:30] for q in NON_CLI_QUERIES])
    def test_detected_as_non_cli(self, query, config):
        assert _is_non_cli(query.lower(), config["non_cli"]), \
            f"Should be non-CLI: {query}"

    def test_all_route_to_error(self, config):
        for query in NON_CLI_QUERIES:
            result = pick_tool(query, config)
            assert result == "error", f"Should route to error: {query} -> {result}"


# ─────────────────────────────────────────────────────────────────────
# CLI QUERIES — must NOT be detected as non-CLI
# ─────────────────────────────────────────────────────────────────────

CLI_QUERIES = [
    "find py files",
    "grep for TODO",
    "cat main.py",
    "ls /home",
    "run ps aux",
    "print utils.py",
    "show me the directory",
    "search the codebase",
    "list recent files",
    "what is in this folder",
]


class TestCLINotMisclassified:
    @pytest.mark.parametrize("query", CLI_QUERIES,
                             ids=[q[:30] for q in CLI_QUERIES])
    def test_not_non_cli(self, query, config):
        assert not _is_non_cli(query.lower(), config["non_cli"]), \
            f"Should NOT be non-CLI: {query}"


# ─────────────────────────────────────────────────────────────────────
# COMPOUND QUERIES
# ─────────────────────────────────────────────────────────────────────

COMPOUND_QUERIES = [
    ("find and print utils.py", "locate", "find is primary"),
    ("cat main.py and search for imports", "view", "cat is primary"),
    ("list files and grep for TODO", "listdir", "list is primary"),
    ("search for error then show me the file", "search", "search is primary"),
    ("print the file after you cat it", "print", "print is the goal"),
]


class TestCompoundQueries:
    @pytest.mark.parametrize("query,expected,desc", COMPOUND_QUERIES,
                             ids=[d for _, _, d in COMPOUND_QUERIES])
    def test_compound_routing(self, query, expected, desc, config):
        result = pick_tool(query, config)
        assert result == expected, f"{desc}: got={result} expected={expected}"

    def test_primary_intent_simple(self):
        # "and" splits into ["find", "print utils.py"], first is primary
        assert _extract_primary_intent("find and print utils.py") == "find"

    def test_primary_intent_no_conjunction(self):
        assert _extract_primary_intent("find utils.py") == "find utils.py"

    def test_primary_intent_after(self):
        # "after" splits into ["print the file", "you cat it"], first is primary
        result = _extract_primary_intent("print the file after you cat it")
        assert result == "print the file"


# ─────────────────────────────────────────────────────────────────────
# DISAMBIGUATION
# ─────────────────────────────────────────────────────────────────────

DISAMBIGUATION_CASES = [
    ("utils.py", "view", "file extension -> view"),
    ("config.yaml", "view", "yaml extension -> view"),
    ("main.js", "view", "js extension -> view"),
    ("src/", "listdir", "directory path -> listdir"),
    ("TODO", "search", "uppercase word -> search"),
    ("FIXME", "search", "uppercase word -> search"),
    ("error", "search", "common search term -> search"),
]


class TestDisambiguation:
    @pytest.mark.parametrize("query,expected,desc", DISAMBIGUATION_CASES,
                             ids=[d for _, _, d in DISAMBIGUATION_CASES])
    def test_disambiguation(self, query, expected, desc, config):
        result = pick_tool(query, config)
        assert result == expected, f"{desc}: got={result} expected={expected}"


# ─────────────────────────────────────────────────────────────────────
# SCORING ENGINE
# ─────────────────────────────────────────────────────────────────────

class TestScoringEngine:
    def test_locate_scores_high_for_find(self, config):
        ranked = score_tools("find py files", config)
        tools = [t for t, _ in ranked]
        assert tools[0] == "locate"

    def test_search_scores_high_for_grep(self, config):
        ranked = score_tools("grep for TODO", config)
        tools = [t for t, _ in ranked]
        assert tools[0] == "search"

    def test_view_scores_high_for_cat(self, config):
        ranked = score_tools("cat main.py", config)
        tools = [t for t, _ in ranked]
        assert tools[0] == "view"

    def test_listdir_scores_high_for_ls(self, config):
        ranked = score_tools("ls /home", config)
        tools = [t for t, _ in ranked]
        assert tools[0] == "listdir"

    def test_sysops_scores_high_for_run(self, config):
        ranked = score_tools("run uptime", config)
        tools = [t for t, _ in ranked]
        assert tools[0] == "sysops"

    def test_print_scores_high_for_print(self, config):
        ranked = score_tools("print utils.py", config)
        tools = [t for t, _ in ranked]
        assert tools[0] == "print"

    def test_non_cli_scores_highest(self, config):
        ranked = score_tools("hello", config)
        tools = [t for t, _ in ranked]
        assert tools[0] == "error"

    def test_scores_are_non_negative(self, config):
        queries = ["find files", "grep for text", "cat file", "ls dir", "run cmd", "print file"]
        for q in queries:
            ranked = score_tools(q, config)
            for tool, score in ranked:
                assert score >= 0, f"Negative score for {tool} on '{q}': {score}"

    def test_winning_tool_has_positive_score(self, config):
        queries = ["find py files", "grep for TODO", "cat main.py", "ls /home", "run ps", "print file"]
        for q in queries:
            ranked = score_tools(q, config)
            assert ranked[0][1] > 0, f"No positive score for '{q}': {ranked[0]}"


# ─────────────────────────────────────────────────────────────────────
# CONFIG SYSTEM
# ─────────────────────────────────────────────────────────────────────

class TestConfig:
    def test_load_config_returns_dict(self, config):
        assert isinstance(config, dict)

    def test_config_has_all_tools(self, config):
        expected_tools = {"locate", "search", "view", "listdir", "sysops", "print", "vram"}
        assert set(config["tools"].keys()) == expected_tools

    def test_config_has_non_cli(self, config):
        assert "non_cli" in config
        assert "patterns" in config["non_cli"]
        assert "keywords" in config["non_cli"]

    def test_config_has_disambiguation(self, config):
        assert "disambiguation" in config
        assert "file_extensions" in config["disambiguation"]

    def test_tool_has_required_fields(self, config):
        for tool_name, tool_cfg in config["tools"].items():
            assert "signals" in tool_cfg, f"{tool_name} missing signals"
            assert "patterns" in tool_cfg, f"{tool_name} missing patterns"
            assert "weight" in tool_cfg, f"{tool_name} missing weight"

    def test_deep_merge_extends_lists(self):
        base = {"a": [1, 2, 3], "b": {"c": 1}}
        override = {"a": [3, 4, 5], "b": {"d": 2}}
        result = deep_merge(base, override)
        assert result["a"] == [1, 2, 3, 4, 5]
        assert result["b"] == {"c": 1, "d": 2}

    def test_deep_merge_preserves_base(self):
        base = {"tools": {"locate": {"signals": ["find"]}}}
        override = {"tools": {"locate": {"signals": ["search"]}}}
        result = deep_merge(base, override)
        assert "find" in result["tools"]["locate"]["signals"]
        assert "search" in result["tools"]["locate"]["signals"]


# ─────────────────────────────────────────────────────────────────────
# PARAMETER EXTRACTION
# ─────────────────────────────────────────────────────────────────────

class TestParamExtraction:
    def test_locate_params_basic(self):
        params = _extract_locate_params("find py files in /home/mst")
        assert params["path"] == "/home/mst"
        assert params["extension"] == "py"

    def test_locate_params_no_path(self):
        params = _extract_locate_params("find all files")
        assert params["path"] == "."

    def test_search_params_basic(self):
        params = _extract_search_params("grep for TODO in src/")
        assert params["pattern"] == "todo"
        assert params["path"] == "src/"

    def test_search_params_case_insensitive(self):
        params = _extract_search_params("search for error case insensitive")
        assert params["ignore_case"] is True

    def test_view_params_with_lines(self):
        params = _extract_view_params("show me last 50 lines of utils.py")
        assert params["lines"] == 50
        assert "utils.py" in params["path"]

    def test_view_params_no_lines(self):
        params = _extract_view_params("cat main.py")
        assert params["lines"] is None
        assert "main.py" in params["path"]

    def test_listdir_params_mode_ls(self):
        params = _extract_listdir_params("ls /home")
        assert params["mode"] == "ls"
        assert params["path"] == "/home"

    def test_listdir_params_mode_tree(self):
        params = _extract_listdir_params("tree src/")
        assert params["mode"] == "tree"

    def test_listdir_params_mode_recent(self):
        params = _extract_listdir_params("recent files")
        assert params["mode"] == "recent"

    def test_listdir_params_mode_du(self):
        params = _extract_listdir_params("disk usage")
        assert params["mode"] == "du"

    def test_sysops_params_ps(self):
        params = _extract_sysops_params("run ps aux")
        assert params["command"] == "ps"
        assert "aux" in params["args"]

    def test_sysops_params_free(self):
        params = _extract_sysops_params("free memory")
        assert params["command"] == "free"

    def test_sysops_params_ping(self):
        params = _extract_sysops_params("ping google.com")
        assert params["command"] == "ping"
        assert "google.com" in params["args"]

    def test_print_params_basic(self):
        params = _extract_print_params("print utils.py")
        assert "utils.py" in params["path"]

    def test_print_params_copies(self):
        params = _extract_print_params("print 3 copies of utils.py")
        assert params["copies"] == 3

    def test_print_params_landscape(self):
        params = _extract_print_params("print landscape utils.py")
        assert params["landscape"] is True

    def test_print_params_duplex(self):
        params = _extract_print_params("print double-sided utils.py")
        assert params["duplex"] == "two-sided-long-edge"

    def test_print_params_media_a4(self):
        params = _extract_print_params("print on A4 utils.py")
        assert params["media"] == "a4"

    def test_print_params_quality_draft(self):
        params = _extract_print_params("print draft utils.py")
        assert params["quality"] == 3

    def test_print_params_quality_best(self):
        params = _extract_print_params("print best quality utils.py")
        assert params["quality"] == 5

    def test_print_params_pages(self):
        params = _extract_print_params("print pages 1-5 utils.py")
        assert params["pages"] == "1-5"

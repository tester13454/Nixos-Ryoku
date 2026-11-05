"""Test runner for needle_shell — runs user-defined test suites against the intent engine.

Test cases live in ~/.config/needle_shell/tests/custom_tests.yaml.
Each test is a (query, expected_tool) pair. The runner feeds each query
through pick_tool() and compares the result.

Can be run standalone:  python -m needle_shell.tools.test_runner
Or imported and called:  from needle_shell.tools.test_runner import run_suite
"""
from __future__ import annotations

import json
import sys
from pathlib import Path
from typing import Any

import yaml

from needle_shell.core.config import load_config
from needle_shell.core.intent_engine import pick_tool

CONFIG_DIR = Path.home() / ".config" / "needle_shell"
TESTS_DIR = CONFIG_DIR / "tests"
DEFAULT_TEST_FILE = TESTS_DIR / "custom_tests.yaml"


def _load_test_cases(path: Path | None = None) -> list[dict[str, Any]]:
    """Load test cases from YAML file."""
    test_file = path or DEFAULT_TEST_FILE
    if not test_file.exists():
        return []
    try:
        with open(test_file, encoding="utf-8") as f:
            data = yaml.safe_load(f)
        if not data or "tests" not in data:
            return []
        cases = data["tests"]
        if not isinstance(cases, list):
            return []
        return cases
    except Exception:
        return []


def _validate_test_case(case: dict) -> str | None:
    """Validate a single test case. Returns error message or None."""
    if not isinstance(case, dict):
        return "test case must be a dict"
    if "query" not in case:
        return "missing 'query' field"
    if "expected_tool" not in case:
        return "missing 'expected_tool' field"
    if not isinstance(case["query"], str) or not case["query"].strip():
        return "'query' must be a non-empty string"
    if not isinstance(case["expected_tool"], str) or not case["expected_tool"].strip():
        return "'expected_tool' must be a non-empty string"
    return None


def run_suite(
    test_cases: list[dict[str, Any]] | None = None,
    config: dict | None = None,
    verbose: bool = False,
) -> dict[str, Any]:
    """Run a test suite against the intent engine.

    Args:
        test_cases: List of test case dicts. If None, loads from default file.
        config: Loaded config dict. If None, loads fresh config.
        verbose: If True, include per-test details in output.

    Returns:
        {
            "passed": int,
            "failed": int,
            "total": int,
            "errors": int,
            "results": [{"query", "expected", "actual", "pass", "error"?}, ...]
        }
    """
    if test_cases is None:
        test_cases = _load_test_cases()
    if config is None:
        config = load_config()

    results = []
    passed = 0
    failed = 0
    errors = 0

    for case in test_cases:
        err = _validate_test_case(case)
        if err:
            results.append({
                "query": str(case),
                "expected": "?",
                "actual": "?",
                "pass": False,
                "error": err,
            })
            errors += 1
            continue

        query = case["query"]
        expected = case["expected_tool"]
        desc = case.get("description", query)

        try:
            actual = pick_tool(query, config)
        except Exception as exc:
            results.append({
                "query": query,
                "expected": expected,
                "actual": f"EXCEPTION: {exc}",
                "pass": False,
                "error": str(exc),
            })
            errors += 1
            continue

        ok = actual == expected
        if ok:
            passed += 1
        else:
            failed += 1

        entry = {
            "query": query,
            "expected": expected,
            "actual": actual,
            "pass": ok,
        }
        if not ok:
            entry["description"] = desc
        if verbose or not ok:
            results.append(entry)

    return {
        "passed": passed,
        "failed": failed,
        "total": passed + failed + errors,
        "errors": errors,
        "results": results,
    }


def format_report(result: dict, verbose: bool = False) -> str:
    """Format test results as a human-readable report."""
    lines = []
    total = result["total"]
    passed = result["passed"]
    failed = result["failed"]
    errors = result["errors"]

    if total == 0:
        return "No test cases found."

    pct = (passed / total * 100) if total > 0 else 0
    status = "PASS" if failed == 0 and errors == 0 else "FAIL"
    lines.append(f"[{status}] {passed}/{total} passed ({pct:.0f}%)")
    if errors:
        lines.append(f"  {errors} error(s)")

    for r in result.get("results", []):
        mark = "OK" if r["pass"] else "FAIL"
        if "error" in r:
            mark = "ERR"
        lines.append(f"  [{mark}] {r['query']!r} -> {r['actual']} (expected {r['expected']})")

    return "\n".join(lines)


def add_test_case(
    query: str,
    expected_tool: str,
    description: str = "",
    path: Path | None = None,
) -> dict[str, Any]:
    """Add a test case to the user's test suite. Returns the updated test list."""
    test_file = path or DEFAULT_TEST_FILE
    test_file.parent.mkdir(parents=True, exist_ok=True)

    existing = _load_test_cases(test_file)
    case = {
        "query": query,
        "expected_tool": expected_tool,
    }
    if description:
        case["description"] = description

    # Check for duplicates
    for c in existing:
        if c.get("query") == query and c.get("expected_tool") == expected_tool:
            return existing  # already exists

    existing.append(case)
    data = {"tests": existing}
    with open(test_file, "w", encoding="utf-8") as f:
        yaml.dump(data, f, default_flow_style=False, sort_keys=False)

    return existing


def remove_test_case(
    query: str,
    expected_tool: str | None = None,
    path: Path | None = None,
) -> list[dict[str, Any]]:
    """Remove test case(s) matching query (and optionally expected_tool)."""
    test_file = path or DEFAULT_TEST_FILE
    if not test_file.exists():
        return []

    existing = _load_test_cases(test_file)
    filtered = []
    for c in existing:
        if c.get("query") == query:
            if expected_tool is None or c.get("expected_tool") == expected_tool:
                continue  # skip this one (remove it)
        filtered.append(c)

    data = {"tests": filtered}
    with open(test_file, "w", encoding="utf-8") as f:
        yaml.dump(data, f, default_flow_style=False, sort_keys=False)

    return filtered


def list_test_cases(path: Path | None = None) -> list[dict[str, Any]]:
    """List all test cases."""
    return _load_test_cases(path)


# ── CLI entry point ───────────────────────────────────────────────────

def main() -> None:
    import argparse

    parser = argparse.ArgumentParser(description="needle_shell test runner")
    sub = parser.add_subparsers(dest="cmd")

    run_p = sub.add_parser("run", help="Run test suite")
    run_p.add_argument("--verbose", "-v", action="store_true")
    run_p.add_argument("--file", "-f", help="Test file path")

    add_p = sub.add_parser("add", help="Add a test case")
    add_p.add_argument("query", help="Natural language query")
    add_p.add_argument("expected_tool", help="Expected tool name")
    add_p.add_argument("--description", "-d", default="")

    rm_p = sub.add_parser("remove", help="Remove test case(s)")
    rm_p.add_argument("query", help="Query to remove")
    rm_p.add_argument("--expected-tool", "-e", help="Also match expected tool")

    list_p = sub.add_parser("list", help="List test cases")

    args = parser.parse_args()

    if args.cmd == "run":
        path = Path(args.file) if args.file else None
        cases = _load_test_cases(path)
        result = run_suite(cases, verbose=args.verbose)
        print(format_report(result, verbose=args.verbose))
        sys.exit(0 if result["failed"] == 0 and result["errors"] == 0 else 1)

    elif args.cmd == "add":
        path = None
        add_test_case(args.query, args.expected_tool, args.description, path)
        print(f"Added: {args.query!r} -> {args.expected_tool}")

    elif args.cmd == "remove":
        remaining = remove_test_case(args.query, args.expected_tool)
        print(f"Removed. {len(remaining)} test case(s) remaining.")

    elif args.cmd == "list":
        cases = list_test_cases()
        if not cases:
            print("No test cases defined.")
        for i, c in enumerate(cases, 1):
            desc = c.get("description", "")
            print(f"  {i}. {c['query']!r} -> {c['expected_tool']}" +
                  (f" ({desc})" if desc else ""))

    else:
        parser.print_help()


if __name__ == "__main__":
    main()

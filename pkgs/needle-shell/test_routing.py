"""Comprehensive test suite for needle_shell routing."""
import sys
sys.path.insert(0, '/home/mst')

from needle_shell.core.tree_runner import handle
from needle_shell.llm_router import route_query

# ═════════════════════════════════════════════════════════════════════════════
# Test categories
# ═════════════════════════════════════════════════════════════════════════════

BASIC_ROUTING = [
    # (query, expected_tool, description)
    ("find py files in /home/mst/needle_shell", "locate", "basic locate"),
    ("grep for def in /home/mst/needle_shell", "search", "basic search"),
    ("cat /home/mst/needle_shell/utils.py", "view", "basic view"),
    ("ls /home/mst/needle_shell", "listdir", "basic listdir"),
    ("run uptime", "sysops", "basic sysops"),
    ("print /home/mst/needle_shell/utils.py", "print", "basic print"),
]

EDGE_CASES = [
    # Empty/minimal queries
    ("find", "locate", "find without pattern"),
    ("ls", "listdir", "ls without path"),
    ("cat", "view", "cat without path"),
    
    # Weird paths
    ("find py files in /home/mst/needle_shell/../needle_shell", "locate", "relative path"),
    ("cat /home/mst/needle_shell/../../mst/needle_shell/utils.py", "view", "double parent"),
    ("ls /home/mst/./needle_shell/./", "listdir", "dot in path"),
    
    # Special characters
    ("find files with spaces in name", "locate", "spaces in filename"),
    ("grep for 'hello world' in /home/mst/needle_shell", "search", "quoted search term"),
    
    # Natural language variations
    ("where are all the python files", "locate", "natural language locate"),
    ("can you show me what's in this directory", "listdir", "natural language listdir"),
    ("i need to see the contents of utils.py", "view", "natural language view"),
    ("search the codebase for error handling", "search", "natural language search"),
    ("what processes are running right now", "sysops", "natural language sysops"),
    ("print this document for me", "print", "natural language print"),
    
    # Conflicting signals
    ("find and print utils.py", "locate", "find + print defaults to locate"),
    ("list files and grep for TODO", "listdir", "list + grep defaults to listdir"),
    ("cat main.py and search for imports", "view", "cat + search defaults to view"),
    
    # Non-CLI queries
    ("what is the meaning of life", "error", "philosophical"),
    ("hello", "error", "greeting"),
    ("tell me a joke", "error", "request for joke"),
    ("how do I learn python", "error", "learning question"),
    ("translate hello to spanish", "error", "translation"),
    ("write me a poem", "error", "creative writing"),
    ("what's the weather like", "error", "weather"),
    ("2 + 2", "error", "math"),
    
    # Path edge cases
    ("find py files in ~", "locate", "home tilde"),
    ("find py files in ~/Downloads", "locate", "home Downloads"),
    ("grep for error in /var/log", "search", "system path"),
    ("ls /tmp", "listdir", "tmp path"),
]

DEEP_CHAIN = [
    # Multi-step queries that should still route to single tool
    ("find all py files and then show me the main one", "locate", "find + show → locate"),
    ("list the directory and find the largest file", "listdir", "list + largest → listdir"),
    ("search for TODO and show me the file", "search", "search + show → search"),
    ("print the file after you cat it", "print", "print + cat → print"),
    
    # Complex parameter extraction
    ("find all py files in src/ excluding tests/", "locate", "exclude path"),
    ("grep for TODO in py files only", "search", "glob filter"),
    ("show me the last 20 lines of utils.py", "view", "tail with count"),
    ("list 50 files sorted by date", "listdir", "count + sort"),
    ("print 3 copies in landscape on A4", "print", "multiple print options"),
    ("run ps aux and show memory usage", "sysops", "complex sysops"),
    
    # Ambiguous queries (should pick most likely)
    ("utils.py", "locate", "just filename"),
    ("src/", "listdir", "just directory"),
    ("TODO", "search", "just search term"),
    ("error", "search", "just error keyword"),
]

PARAMETER_ACCURACY = [
    # (query, expected_params_subset)
    ("find py files in /home/mst/needle_shell", {"pattern": "*.py", "path": "/home/mst/needle_shell"}),
    ("find js files in src/", {"pattern": "*.js", "path": "src/"}),
    ("grep for TODO in src/", {"pattern": "TODO", "path": "src/"}),
    ("grep for error case insensitive", {"ignore_case": True}),
    ("show me last 50 lines of utils.py", {"lines": 50}),
    ("print 3 copies", {"copies": 3}),
    ("print landscape", {"landscape": True}),
    ("print double-sided", {"duplex": "two-sided-long-edge"}),
    ("print on A4", {"media": "a4"}),
    ("print draft quality", {"quality": 3}),
    ("print best quality", {"quality": 5}),
    ("print pages 1-5", {"pages": "1-5"}),
]

# ═════════════════════════════════════════════════════════════════════════════
# Test runner
# ═════════════════════════════════════════════════════════════════════════════

def run_test(query, expected, description, test_type="routing"):
    """Run a single test and return (passed, details)."""
    try:
        if test_type == "routing":
            result = handle(query, use_llm=False)
            # Check if it ran without error
            passed = not result.startswith("error:")
            return passed, f"{description}: {'✓' if passed else '✗'} {result[:60]}"
        
        elif test_type == "route_check":
            # Just check routing, not execution
            from needle_shell.core.tree_runner import _pick_tool
            tool = _pick_tool(query)
            passed = tool == expected
            return passed, f"{description}: {'✓' if passed else '✗'} got={tool} expected={expected}"
        
        elif test_type == "params":
            from needle_shell.core.tree_runner import _extract_print_params, _extract_locate_params, _extract_search_params, _extract_view_params, _extract_listdir_params
            
            # Determine which extractor to use based on query content
            q = query.lower()
            if "print" in q:
                params = _extract_print_params(query)
            elif "find" in q or "locate" in q:
                params = _extract_locate_params(query)
            elif "grep" in q or "search" in q:
                params = _extract_search_params(query)
            elif "cat" in q or "head" in q or "tail" in q or "show" in q:
                params = _extract_view_params(query)
            else:
                params = _extract_listdir_params(query)
            
            # Check if expected params are subset of actual
            passed = True
            missing = []
            for k, v in expected.items():
                if k not in params:
                    passed = False
                    missing.append(k)
                elif params[k] != v:
                    passed = False
                    missing.append(f"{k}: got={params[k]} expected={v}")
            
            return passed, f"{description}: {'✓' if passed else '✗'} missing={missing}"
    
    except Exception as e:
        return False, f"{description}: ✗ EXCEPTION: {e}"


def run_all_tests():
    """Run all test categories."""
    print("=" * 70)
    print("NEEDLE_SHELL COMPREHENSIVE TEST SUITE")
    print("=" * 70)
    
    results = {"passed": 0, "failed": 0, "errors": []}
    
    # 1. Basic routing
    print("\n--- BASIC ROUTING ---")
    for query, expected, desc in BASIC_ROUTING:
        passed, details = run_test(query, expected, desc, "route_check")
        if passed:
            results["passed"] += 1
        else:
            results["failed"] += 1
            results["errors"].append(details)
        print(details)
    
    # 2. Edge cases
    print("\n--- EDGE CASES ---")
    for query, expected, desc in EDGE_CASES:
        passed, details = run_test(query, expected, desc, "route_check")
        if passed:
            results["passed"] += 1
        else:
            results["failed"] += 1
            results["errors"].append(details)
        print(details)
    
    # 3. Deep chain routing
    print("\n--- DEEP CHAIN ROUTING ---")
    for query, expected, desc in DEEP_CHAIN:
        passed, details = run_test(query, expected, desc, "route_check")
        if passed:
            results["passed"] += 1
        else:
            results["failed"] += 1
            results["errors"].append(details)
        print(details)
    
    # 4. Parameter accuracy
    print("\n--- PARAMETER ACCURACY ---")
    for query, expected_params in PARAMETER_ACCURACY:
        desc = f"params: {list(expected_params.keys())}"
        passed, details = run_test(query, expected_params, desc, "params")
        if passed:
            results["passed"] += 1
        else:
            results["failed"] += 1
            results["errors"].append(details)
        print(details)
    
    # 5. Actual execution (quick smoke test)
    print("\n--- EXECUTION SMOKE TEST ---")
    exec_tests = [
        ("find py files in /home/mst/needle_shell", "locate"),
        ("grep for def in /home/mst/needle_shell", "search"),
        ("cat /home/mst/needle_shell/utils.py", "view"),
        ("ls /home/mst/needle_shell", "listdir"),
        ("run uptime", "sysops"),
        ("print /home/mst/needle_shell/utils.py", "print"),
    ]
    for query, expected in exec_tests:
        passed, details = run_test(query, expected, f"exec: {expected}", "routing")
        if passed:
            results["passed"] += 1
        else:
            results["failed"] += 1
            results["errors"].append(details)
        print(details)
    
    # Summary
    print("\n" + "=" * 70)
    total = results["passed"] + results["failed"]
    print(f"RESULTS: {results['passed']}/{total} passed ({results['failed']} failed)")
    print("=" * 70)
    
    if results["errors"]:
        print("\nFAILED TESTS:")
        for err in results["errors"]:
            print(f"  {err}")
    
    return results["failed"] == 0


if __name__ == "__main__":
    success = run_all_tests()
    sys.exit(0 if success else 1)

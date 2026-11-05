#!/usr/bin/env python3
"""needle_shell — natural language → real CLI commands (offline, Needle 2).

Deterministic keyword routing + LLM routing via Qwen2-0.5B.

Usage:
    python -m needle_shell                     # interactive REPL
    python -m needle_shell "find .py files"    # single-shot
"""
from __future__ import annotations
import sys
from needle_shell.core.tree_runner import handle


def repl() -> None:
    print("needle_shell — NL → CLI (offline, Needle 2, hierarchical routing)")
    print("type a request, or 'quit' to exit\n")
    while True:
        try:
            query = input("> ").strip()
        except (EOFError, KeyboardInterrupt):
            print()
            break
        if not query:
            continue
        if query.lower() in ("quit", "exit"):
            break
        handle(query)
        print()


def main() -> None:
    if len(sys.argv) > 1:
        handle(" ".join(sys.argv[1:]))
    else:
        repl()


if __name__ == "__main__":
    main()

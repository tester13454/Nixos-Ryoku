#!/usr/bin/env python3
"""MCP stdio server exposing the delta-local math engine.

Wraps a COPY of solver_server.py (original left untouched). Exposes one tool:
  solve_math(expr, kind?, prompt?) -> {answer, display, engine, ...}

Protocol: JSON-RPC 2.0 over stdin/stdout, one message per line.
"""
import json
import os
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, HERE)
import solver_server as solver  # noqa: E402

def send(obj):
    sys.stdout.write(json.dumps(obj) + "\n")
    sys.stdout.flush()

def handle(msg):
    mid = msg.get("id")
    method = msg.get("method")
    params = msg.get("params") or {}

    if method == "initialize":
        return {"jsonrpc": "2.0", "id": mid, "result": {
            "protocolVersion": "2024-11-05",
            "capabilities": {"tools": {}},
            "serverInfo": {"name": "delta-math", "version": "1.0.0"},
        }}
    if method == "notifications/initialized":
        return None
    if method == "tools/list":
        return {"jsonrpc": "2.0", "id": mid, "result": {"tools": [{
            "name": "solve_math",
            "description": "Solve/evaluate/simplify a math expression using SymPy.",
            "inputSchema": {
                "type": "object",
                "properties": {
                    "expr": {"type": "string", "description": "expression or equation"},
                    "kind": {"type": "string", "description": "auto|arithmetic|equation|system|polynomial|simplify|complex|..."},
                    "prompt": {"type": "string", "description": "optional question text"},
                },
                "required": ["expr"],
            },
        }]}}
    if method == "tools/call":
        name = params.get("name")
        args = params.get("arguments") or {}
        if name != "solve_math":
            return {"jsonrpc": "2.0", "id": mid, "error": {"code": -32601, "message": "unknown tool"}}
        expr = str(args.get("expr") or "").strip()
        if not expr:
            return {"jsonrpc": "2.0", "id": mid, "result": {"content": [{"type": "text", "text": json.dumps({"ok": False, "error": "empty expression"})}], "isError": True}}
        if len(expr) > 500:
            return {"jsonrpc": "2.0", "id": mid, "result": {"content": [{"type": "text", "text": json.dumps({"ok": False, "error": "expr too long"})}], "isError": True}}
        kind = str(args.get("kind") or "auto")
        if kind not in ("auto","arithmetic","equation","system","polynomial","simplify","complex","inequality","completesquare","squareconstant","quadprops","division","factor","binomial","endbehavior","transform","regression","magicnumber","coordinate_plane","solution_count","consistency"):
            return {"jsonrpc": "2.0", "id": mid, "result": {"content": [{"type": "text", "text": json.dumps({"ok": False, "error": "unknown kind"})}], "isError": True}}
        prompt = str(args.get("prompt") or "")
        if len(prompt) > 2000:
            return {"jsonrpc": "2.0", "id": mid, "result": {"content": [{"type": "text", "text": json.dumps({"ok": False, "error": "prompt too long"})}], "isError": True}}
        payload = {"expr": expr, "kind": kind, "prompt": prompt}
        try:
            res = solver.do_solve(payload)
            text = json.dumps({"ok": True, **res})
        except Exception as e:
            text = json.dumps({"ok": False, "error": str(e)})
        return {"jsonrpc": "2.0", "id": mid, "result": {"content": [{"type": "text", "text": text}], "isError": False}}
    return {"jsonrpc": "2.0", "id": mid, "error": {"code": -32601, "message": "method not found"}}

def main():
    for line in sys.stdin:
        line = line.strip()
        if not line:
            continue
        try:
            msg = json.loads(line)
        except Exception:
            continue
        resp = handle(msg)
        if resp is not None:
            send(resp)

if __name__ == "__main__":
    main()

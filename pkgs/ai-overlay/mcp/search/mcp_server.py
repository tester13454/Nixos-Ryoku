#!/usr/bin/env python3
import json, os, sys, subprocess, time
HERE = os.path.dirname(os.path.abspath(__file__))

def send(obj):
    sys.stdout.write(json.dumps(obj) + "\n"); sys.stdout.flush()

def handle(msg):
    mid = msg.get("id"); method = msg.get("method"); params = msg.get("params") or {}
    if method == "initialize":
        return {"jsonrpc":"2.0","id":mid,"result":{"protocolVersion":"2024-11-05","capabilities":{"tools":{}},"serverInfo":{"name":"web-search","version":"1.0.0"}}}
    if method == "notifications/initialized":
        return None
    if method == "tools/list":
        return {"jsonrpc":"2.0","id":mid,"result":{"tools":[
            {"name":"web_search","description":"Search the web (DuckDuckGo). Returns title/url/snippet.",
             "inputSchema":{"type":"object","properties":{"query":{"type":"string"},"max_results":{"type":"integer","default":8}},"required":["query"]}},
        ]}}
    if method == "tools/call":
        args = (params.get("arguments") or {})
        query = str(args.get("query") or "")
        if not query:
            return {"jsonrpc":"2.0","id":mid,"error":{"code":-32602,"message":"query required"}}
        maxr = int(args.get("max_results") or 8)
        proc = subprocess.run([sys.executable, os.path.join(HERE,"search.py"), query, "--max", str(maxr)],
                              capture_output=True, text=True, timeout=30)
        try:
            data = json.loads(proc.stdout.strip().splitlines()[-1])
        except Exception:
            data = {"ok": False, "error": proc.stderr.strip()[:300]}
        return {"jsonrpc":"2.0","id":mid,"result":{"content":[{"type":"text","text":json.dumps(data)}],"isError": not data.get("ok", False)}}
    return {"jsonrpc":"2.0","id":mid,"error":{"code":-32601,"message":"method not found"}}

def main():
    for line in sys.stdin:
        line=line.strip()
        if not line: continue
        try: msg=json.loads(line)
        except Exception: continue
        r=handle(msg)
        if r is not None: send(r)

if __name__=="__main__":
    main()

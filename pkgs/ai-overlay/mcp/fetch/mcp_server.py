#!/usr/bin/env python3
import json, os, sys, subprocess

HERE = os.path.dirname(os.path.abspath(__file__))

def send(obj):
    sys.stdout.write(json.dumps(obj)+"\n"); sys.stdout.flush()

def handle(msg):
    mid=msg.get("id"); method=msg.get("method"); params=msg.get("params") or {}
    if method=="initialize":
        return {"jsonrpc":"2.0","id":mid,"result":{"protocolVersion":"2024-11-05","capabilities":{"tools":{}},"serverInfo":{"name":"fetch","version":"1.0.0"}}}
    if method=="notifications/initialized": return None
    if method=="tools/list":
        return {"jsonrpc":"2.0","id":mid,"result":{"tools":[
            {"name":"fetch_url","description":"Fetch a URL and return readable text.",
             "inputSchema":{"type":"object","properties":{"url":{"type":"string"},"max_chars":{"type":"integer","default":8000}},"required":["url"]}}]}}
    if method=="tools/call":
        args=params.get("arguments") or {}
        url=str(args.get("url") or "")
        if not url:
            return {"jsonrpc":"2.0","id":mid,"error":{"code":-32602,"message":"url required"}}
        mc=int(args.get("max_chars") or 8000)
        proc=subprocess.run([sys.executable, os.path.join(HERE,"fetch.py"), url, "--max-chars", str(mc)],
                            capture_output=True, text=True, timeout=30)
        try:
            data=json.loads(proc.stdout.strip().splitlines()[-1])
        except Exception:
            data={"ok":False,"error":proc.stderr.strip()[:300]}
        return {"jsonrpc":"2.0","id":mid,"result":{"content":[{"type":"text","text":json.dumps(data)}],"isError": not data.get("ok",False)}}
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

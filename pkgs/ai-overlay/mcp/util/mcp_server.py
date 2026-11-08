#!/usr/bin/env python3
import json, sys, time, datetime

def send(obj):
    sys.stdout.write(json.dumps(obj)+"\n"); sys.stdout.flush()

def handle(msg):
    mid=msg.get("id"); method=msg.get("method"); params=msg.get("params") or {}
    if method=="initialize":
        return {"jsonrpc":"2.0","id":mid,"result":{"protocolVersion":"2024-11-05","capabilities":{"tools":{}},"serverInfo":{"name":"util","version":"1.0.0"}}}
    if method=="notifications/initialized": return None
    if method=="tools/list":
        return {"jsonrpc":"2.0","id":mid,"result":{"tools":[
            {"name":"current_time","description":"Current local time and UTC.",
             "inputSchema":{"type":"object","properties":{}}}]}}
    if method=="tools/call":
        n=datetime.datetime.now()
        u=datetime.datetime.utcnow()
        return {"jsonrpc":"2.0","id":mid,"result":{"content":[{"type":"text","text":json.dumps({"local":n.isoformat(),"utc":u.isoformat()+"Z","unix":int(time.time())})}],"isError":False}}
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

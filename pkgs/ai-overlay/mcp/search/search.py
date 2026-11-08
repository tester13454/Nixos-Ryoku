#!/usr/bin/env python3
"""Unified web search tool.

Tries DuckDuckGo HTML (no API key) and returns structured results:
  [{"title", "url", "snippet", "source", "retrieved_at"}]
"""
import argparse
import json
import re
import sys
import time
import urllib.parse
import urllib.request

UA = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36"

def ddg_html(query, max_results=8, timeout=15):
    data = urllib.parse.urlencode({"q": query}).encode()
    req = urllib.request.Request("https://html.duckduckgo.com/html/", data=data,
                                headers={"User-Agent": UA, "Accept-Language": "en",
                                         "Content-Type": "application/x-www-form-urlencoded"})
    try:
        with urllib.request.urlopen(req, timeout=timeout) as r:
            html = r.read().decode("utf-8", "replace")
    except Exception as e:
        return [], f"duckduckgo request failed: {e}"
    # parse result blocks
    results = []
    # Each result: <a class="result__a" href="...">title</a> ... <a class="result__snippet" ...>snippet</a>
    for m in re.finditer(r'<a[^>]*class="result__a"[^>]*href="([^"]*)"[^>]*>(.*?)</a>', html, re.S):
        href = m.group(1)
        title = re.sub(r"<.*?>", "", m.group(2)).strip()
        # decode redirect
        if "uddg=" in href:
            parsed = urllib.parse.parse_qs(urllib.parse.urlparse(href).query)
            if "uddg" in parsed:
                href = parsed["uddg"][0]
        # find snippet nearby
        snippet = ""
        # search in the rest of html after this match
        tail = html[m.end():m.end()+1200]
        sm = re.search(r'class="result__snippet"[^>]*>(.*?)</a>', tail, re.S)
        if sm:
            snippet = re.sub(r"<.*?>", "", sm.group(1)).strip()
        if title and href:
            results.append({
                "title": title,
                "url": href,
                "snippet": snippet,
                "source": "duckduckgo",
                "retrieved_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
            })
        if len(results) >= max_results:
            break
    return results, None

def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("query")
    ap.add_argument("--max", type=int, default=8)
    ap.add_argument("--timeout", type=int, default=15)
    args = ap.parse_args()
    results, err = ddg_html(args.query, args.max, args.timeout)
    out = {"ok": err is None, "query": args.query, "results": results}
    if err:
        out["error"] = err
    print(json.dumps(out))

if __name__ == "__main__":
    main()

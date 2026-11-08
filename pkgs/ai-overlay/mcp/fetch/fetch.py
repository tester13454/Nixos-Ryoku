#!/usr/bin/env python3
"""Fetch a URL and return readable text (stripped HTML)."""
import argparse, json, re, sys, time, urllib.request

UA = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36"

def fetch(url, timeout=20, max_chars=8000):
    req = urllib.request.Request(url, headers={"User-Agent": UA})
    try:
        with urllib.request.urlopen(req, timeout=timeout) as r:
            data = r.read()
            ctype = r.headers.get("Content-Type", "")
    except Exception as e:
        return {"ok": False, "error": str(e), "url": url}
    text = data.decode("utf-8", "replace") if "text" in ctype or "html" in ctype or "json" in ctype else data.decode("latin-1", "replace")
    # strip tags
    if "<" in text and ">" in text:
        text = re.sub(r"<script.*?</script>", " ", text, flags=re.S|re.I)
        text = re.sub(r"<style.*?</style>", " ", text, flags=re.S|re.I)
        text = re.sub(r"<[^>]+>", " ", text)
    text = re.sub(r"\s+", " ", text).strip()
    if len(text) > max_chars:
        text = text[:max_chars] + "…"
    return {"ok": True, "url": url, "content_type": ctype, "text": text,
            "retrieved_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
            "length": len(text)}

def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("url")
    ap.add_argument("--timeout", type=int, default=20)
    ap.add_argument("--max-chars", type=int, default=8000)
    args = ap.parse_args()
    print(json.dumps(fetch(args.url, args.timeout, args.max_chars)))

if __name__ == "__main__":
    main()

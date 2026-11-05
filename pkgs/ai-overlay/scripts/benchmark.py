#!/usr/bin/env python3
"""Benchmark Saluki text + vision latency. Requires running llama-server."""
import json, time, urllib.request, base64, statistics, sys

BASE = "http://127.0.0.1:8080"
N = 5

def chat(payload):
    t0 = time.perf_counter()
    req = urllib.request.Request(BASE + "/v1/chat/completions", data=json.dumps(payload).encode(),
                                headers={"Content-Type": "application/json"})
    with urllib.request.urlopen(req, timeout=300) as r:
        d = json.loads(r.read())
    t1 = time.perf_counter()
    content = d["choices"][0]["message"].get("content", "")
    usage = d.get("usage", {})
    return (t1 - t0) * 1000, usage, content

def main():
    text_lat = []
    for i in range(N):
        ms, usage, content = chat({"model": "saluki", "messages": [{"role": "user", "content": "Say hello in 8 words."}],
                                   "stream": False, "max_tokens": 32})
        text_lat.append(ms)
        print(f"text run {i+1}: {ms:.0f} ms, tokens={usage.get('completion_tokens')}")
    # vision
    import os
    img = "/tmp/vision_small.png"
    if not os.path.exists(img):
        os.system("grim /tmp/vision_small.png >/dev/null 2>&1")
        os.system("convert /tmp/vision_small.png -resize 640x360 /tmp/vision_small.png >/dev/null 2>&1")
    b64 = base64.b64encode(open(img, "rb").read()).decode()
    vis_lat = []
    for i in range(3):
        ms, usage, content = chat({"model": "saluki", "messages": [{"role": "user", "content": [
            {"type": "text", "text": "Describe in 6 words."},
            {"type": "image_url", "image_url": {"url": "data:image/png;base64," + b64}}]}],
            "stream": False, "max_tokens": 64})
        vis_lat.append(ms)
        print(f"vision run {i+1}: {ms:.0f} ms, tokens={usage.get('completion_tokens')}")
    def stats(vals):
        s = sorted(vals)
        med = statistics.median(s)
        p95 = s[min(len(s)-1, int(0.95*len(s)))] if s else None
        return med, p95, min(s), max(s)
    tm, tp, tmin, tmax = stats(text_lat)
    vm, vp, vmin, vmax = stats(vis_lat)
    print("\n=== Results (RX 9060 XT, 16GB VRAM, Vulkan) ===")
    print(f"text:   median={tm:.0f}ms p95={tp:.0f}ms min={tmin:.0f}ms max={tmax:.0f}ms n={len(text_lat)}")
    print(f"vision: median={vm:.0f}ms p95={vp:.0f}ms min={vmin:.0f}ms max={vmax:.0f}ms n={len(vis_lat)}")
    # VRAM
    try:
        used = int(open("/sys/class/drm/card0/device/mem_info_vram_used").read())
        total = int(open("/sys/class/drm/card0/device/mem_info_vram_total").read())
        print(f"VRAM: {used/1e9:.2f} / {total/1e9:.2f} GB")
    except Exception:
        pass

if __name__ == "__main__":
    main()

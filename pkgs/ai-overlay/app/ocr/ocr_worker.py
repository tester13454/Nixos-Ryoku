#!/usr/bin/env python3
"""Local OCR worker for ai-overlay.

Uses tesseract 5 (LSTM engine) to extract text with bounding boxes from a
screenshot. Outputs a single JSON object on stdout:

    {"ok": true, "text": "...", "blocks": [{"text": "...", "x":..,"y":..,"w":..,"h":..,"conf":..}], "lang": "eng"}

Exit codes: 0 success, 1 bad input, 2 tesseract failure.
"""
import argparse
import json
import os
import subprocess
import sys

def run_tesseract(image, lang="eng", psm=6):
    # tsv output gives per-word boxes
    cmd = ["tesseract", image, "stdout", "--psm", str(psm), "-l", lang, "tsv"]
    try:
        proc = subprocess.run(cmd, capture_output=True, text=True, timeout=30)
    except Exception as e:
        return None, f"tesseract exec failed: {e}"
    if proc.returncode != 0:
        return None, (proc.stderr or "tesseract failed").strip()[:300]
    lines = proc.stdout.splitlines()
    blocks = []
    # tsv columns: level page_num block_num par_num line_num word_num left top width height conf text
    for row in lines[1:]:
        cols = row.split("\t")
        if len(cols) < 12:
            continue
        try:
            level = int(cols[0])
        except ValueError:
            continue
        if level != 5:  # word level
            continue
        text = cols[11].strip() if len(cols) > 11 else ""
        if not text:
            continue
        try:
            conf = float(cols[10])
        except ValueError:
            conf = -1.0
        try:
            x, y, w, h = int(cols[6]), int(cols[7]), int(cols[8]), int(cols[9])
        except ValueError:
            continue
        blocks.append({"text": text, "x": x, "y": y, "w": w, "h": h, "conf": conf})
    # merge words into lines by (block,par,line) approximated by y proximity
    full_text = " ".join(b["text"] for b in blocks)
    return {"text": full_text, "blocks": blocks}, None

def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("image")
    ap.add_argument("--lang", default="eng")
    ap.add_argument("--psm", type=int, default=6)
    args = ap.parse_args()
    if not os.path.isfile(args.image):
        print(json.dumps({"ok": False, "error": "image not found"}))
        sys.exit(1)
    res, err = run_tesseract(args.image, args.lang, args.psm)
    if err:
        print(json.dumps({"ok": False, "error": err}))
        sys.exit(2)
    out = {"ok": True, "text": res["text"], "blocks": res["blocks"], "lang": args.lang}
    print(json.dumps(out))

if __name__ == "__main__":
    main()

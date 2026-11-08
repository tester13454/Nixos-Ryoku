#!/usr/bin/env python3
"""Tone/emotion detection worker.

Tries emotion2vec (via funasr, if available) on the input audio; falls back to
a lightweight heuristic (energy + zero-crossing rate) otherwise.

Usage: python3 emotion_worker.py --file <wav>
Output: {"ok": true, "emotion": "...", "score": 0..1, "backend": "emotion2vec|heuristic"}
"""
import argparse, json, os, sys, wave, math, array

def heuristic(wav_path):
    try:
        with wave.open(wav_path, "rb") as w:
            n = w.getnframes()
            sw = w.getsampwidth()
            raw = w.readframes(n)
    except Exception as e:
        return {"ok": False, "error": str(e)}
    if sw != 2:
        return {"ok": False, "error": "expected 16-bit PCM"}
    samples = array.array("h")
    samples.frombytes(raw)
    if not samples:
        return {"ok": False, "error": "empty audio"}
    energy = sum(abs(s) for s in samples) / len(samples)
    zc = 0
    for i in range(1, len(samples)):
        if (samples[i] >= 0) != (samples[i-1] >= 0):
            zc += 1
    zcr = zc / max(1, len(samples) - 1)
    if energy < 200:
        emotion = "neutral"
    elif zcr > 0.12:
        emotion = "excited"
    elif energy > 1500:
        emotion = "emphatic"
    else:
        emotion = "calm"
    return {"ok": True, "emotion": emotion, "score": round(min(1.0, energy / 3000.0), 4),
            "backend": "heuristic", "features": {"energy": round(energy, 2), "zcr": round(zcr, 4)}}

def normalize_label(label):
    # labels like "开心/happy" -> "happy"
    if "/" in label:
        return label.split("/")[-1].strip().lower()
    return str(label).strip().lower()

def try_emotion2vec(wav_path):
    import contextlib, io
    # Suppress noisy model-loading logs on stdout.
    _orig_stdout = sys.stdout
    sys.stdout = sys.stderr
    try:
        import torch  # noqa
    except Exception:
        sys.stdout = _orig_stdout
        return None
    try:
        from funasr import AutoModel
    except Exception:
        sys.stdout = _orig_stdout
        return None
    try:
        model = AutoModel(model="iic/emotion2vec_plus_base", device="cpu", disable_update=True)
        res = model.generate(wav_path, granularity="utterance")
        sys.stdout = _orig_stdout
        if isinstance(res, list) and res:
            r = res[0]
            labels = r.get("labels") or []
            scores = r.get("scores") or []
            if labels and scores:
                idx = max(range(len(scores)), key=lambda i: scores[i])
                return {"ok": True, "emotion": normalize_label(labels[idx]),
                        "score": round(float(scores[idx]), 4), "backend": "emotion2vec",
                        "all": {normalize_label(l): round(float(s), 4) for l, s in zip(labels, scores)}}
    except Exception as e:
        sys.stdout = _orig_stdout
        return {"ok": False, "error": str(e), "backend": "emotion2vec"}
    sys.stdout = _orig_stdout
    return None

def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--file", required=True)
    args = ap.parse_args()
    if not os.path.isfile(args.file):
        print(json.dumps({"ok": False, "error": "file not found"})); sys.exit(2)
    r = try_emotion2vec(args.file)
    if r is not None:
        print(json.dumps(r)); return
    print(json.dumps(heuristic(args.file)))

if __name__ == "__main__":
    main()

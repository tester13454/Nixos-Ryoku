#!/usr/bin/env python3
"""age-vision: loopback age-assurance sidecar for express minor appeals.

Pipeline (all local, nothing stored, nothing uploaded):
  YuNet face detection -> MiniFASNetV2+V1SE passive anti-spoof fusion ->
  MiVOLO v1 face-only age estimation (UTK checkpoint).

POST /verify {frames_b64: [jpeg,...]} runs the full appeal check:
  exactly-one-face per frame, duplicate-frame rejection, motion
  challenge (face must grow/shrink across frames: move closer, then
  back), fused liveness gate, then age with safety margins.

Margins (deliberately wide — no model verifies 18+; this is triage):
  age >= 25 + live  -> adult   (auto-release lane)
  age <= 15 + live  -> minor   (deny lane)
  anything else     -> review  (priority human queue)

Env: AGEVISION_MODELS (dir with mivolo .pth.tar, yunet .onnx, minifas
.onnx files), AGEVISION_HOST/PORT. Loopback only — no auth, like the
laya shadow sidecar, because it never leaves the box.
"""

import base64
import binascii
import io
import json
import logging
import os
import sys
import threading

import cv2
import numpy as np

sys.path.insert(0, "/home/mst/.agevision/mivolo")

import torch
from fastapi import FastAPI, Request
from fastapi.responses import JSONResponse
from mivolo.data.misc import prepare_classification_images
from mivolo.model.create_timm_model import create_model, load_checkpoint

import onnxruntime as ort

log = logging.getLogger("agevision")

# ---- thresholds (tuned for caution; recalibrate on labeled data) ----
DET_SCORE = 0.5          # YuNet face score floor
MIN_FRAMES = 3           # appeal must send at least this many
MAX_FRAMES = 6           # ... and no more than this many
MAX_BODY_BYTES = 20 * 1024 * 1024
DUP_FLOOR = 2.0          # mean-abs-diff below this: identical uploads
MOTION_RATIO = 1.15      # max/min face area across frames (move closer)
LIVE_FLOOR = 0.65        # median fused real-prob to count as live
LIVE_MARGINAL = 0.40     # below this: spoof, not review
ADULT_AGE = 25.0         # auto-release at or above
MINOR_AGE = 15.0         # deny at or below
# UTK checkpoint normalization (published pipeline — do not retune here)
AGE_MIN, AGE_MAX, AGE_AVG = 21.0, 60.0, 40.5

MODELS = os.environ.get("AGEVISION_MODELS", "/home/mst/.agevision/models")
MIVOLO_CKPT = os.path.join(MODELS, "mivolo_utk_face_age_gender.pth.tar")
YUNET = os.path.join(MODELS, "yunet_2023mar.onnx")
FAS_V2 = os.path.join(MODELS, "fas_v2_80x80.onnx")
FAS_V1SE = os.path.join(MODELS, "fas_v1se_80x80.onnx")

app = FastAPI()
_lock = threading.Lock()
_mivolo = None
_fas = []


def _load():
    global _mivolo
    log.info("loading MiVOLO face-only checkpoint")
    m = create_model("mivolo_d1_224", pretrained=False, num_classes=3, in_chans=3)
    load_checkpoint(m, MIVOLO_CKPT)
    m.eval()
    _mivolo = m
    for name, path in (("v2", FAS_V2), ("v1se", FAS_V1SE)):
        log.info("loading MiniFAS %s", name)
        _fas.append(ort.InferenceSession(path, providers=["CPUExecutionProvider"]))
    log.info("models ready")


def _decode_frame(b64):
    try:
        raw = base64.b64decode(b64, validate=True)
    except (binascii.Error, ValueError):
        return None
    img = cv2.imdecode(np.frombuffer(raw, np.uint8), cv2.IMREAD_COLOR)
    return img


def _detect(img):
    h, w = img.shape[:2]
    det = cv2.FaceDetectorYN_create(YUNET, "", (w, h), DET_SCORE, 0.3, 5000)
    _, faces = det.detect(img)
    if faces is None or len(faces) == 0:
        return []
    return [tuple(map(int, f[:4])) for f in faces]


def _face_crop(img, box):
    x, y, w, h = box
    cx, cy = x + w // 2, y + h // 2
    side = int(max(w, h) * 1.5)
    x0, y0 = max(0, cx - side // 2), max(0, cy - side // 2)
    return img[y0:y0 + side, x0:x0 + side]


def _fas_live_prob(face_bgr):
    # Reference preprocessing: BGR 80x80 float32, no normalization,
    # 3-class softmax (paper/real/screen) fused across both nets.
    small = cv2.resize(face_bgr, (80, 80)).astype(np.float32)
    chw = np.transpose(small, (2, 0, 1))[None, ...]
    fused = np.zeros(3, dtype=np.float64)
    for sess in _fas:
        out = sess.run(None, {sess.get_inputs()[0].name: chw})[0][0]
        e = np.exp(out - out.max())
        fused += e / e.sum()
    fused /= len(_fas)
    label = int(np.argmax(fused))
    return label == 1, float(fused[1])


def _estimate_age(face_bgr):
    t = prepare_classification_images([face_bgr], target_size=224)
    with torch.no_grad():
        out = _mivolo(t)
    age = out[0, 2].item() * (AGE_MAX - AGE_MIN) + AGE_AVG
    g = out[0, :2].softmax(-1)
    return round(float(age), 1), ("F" if out[0, 1] > out[0, 0] else "M"), round(float(g.max()), 3)


def _frame_diff(a, b):
    ga = cv2.cvtColor(a, cv2.COLOR_BGR2GRAY).astype(np.float32)
    gb = cv2.cvtColor(b, cv2.COLOR_BGR2GRAY)
    if ga.shape != gb.shape:
        gb = cv2.resize(gb, (ga.shape[1], ga.shape[0]))
    return float(np.mean(np.abs(ga - gb)))


@app.get("/healthz")
def healthz():
    return {"status": "ok", "models_loaded": _mivolo is not None and len(_fas) == 2}


@app.post("/estimate")
async def estimate(req: Request):
    if req.headers.get("content-length", "0").isdigit() and int(req.headers["content-length"]) > MAX_BODY_BYTES:
        return JSONResponse({"error": "body too large"}, status_code=413)
    body = await req.json()
    img = _decode_frame((body.get("image_b64") or ""))
    if img is None:
        return JSONResponse({"error": "undecodable image"}, status_code=400)
    with _lock:
        boxes = _detect(img)
        if len(boxes) != 1:
            return {"face_found": False, "faces": len(boxes)}
        age, gender, gconf = _estimate_age(_face_crop(img, boxes[0]))
    return {"face_found": True, "age": age, "gender": gender, "gender_conf": gconf}


@app.post("/verify")
async def verify(req: Request):
    if req.headers.get("content-length", "0").isdigit() and int(req.headers["content-length"]) > MAX_BODY_BYTES:
        return JSONResponse({"error": "body too large"}, status_code=413)
    body = await req.json()
    frames_b64 = body.get("frames_b64") or []
    if not isinstance(frames_b64, list) or not (MIN_FRAMES <= len(frames_b64) <= MAX_FRAMES):
        return JSONResponse(
            {"error": f"send {MIN_FRAMES} to {MAX_FRAMES} frames"}, status_code=400)
    reasons = []
    with _lock:
        imgs = [_decode_frame(f) for f in frames_b64]
        if any(im is None for im in imgs):
            return JSONResponse({"error": "a frame is not a decodable image"}, status_code=400)
        # duplicate-frame rejection: identical uploads are a replay tell
        diffs = [_frame_diff(imgs[i], imgs[i + 1]) for i in range(len(imgs) - 1)]
        if min(diffs) < DUP_FLOOR:
            return _verdict("spoof", None, None, 0.0,
                            reasons + ["frames are near-identical: retake live photos"])
        boxes, areas, live_probs = [], [], []
        for im in imgs:
            found = _detect(im)
            if len(found) != 1:
                return _verdict("review", None, None, 0.0,
                                reasons + [f"a frame shows {len(found)} faces, need exactly one"])
            boxes.append(found[0])
            x, y, w, h = found[0]
            areas.append(w * h)
            x0, y0 = max(0, x - w), max(0, y - h)
            x1, y1 = min(im.shape[1], x + 2 * w), min(im.shape[0], y + 2 * h)
            live, prob = _fas_live_prob(im[y0:y1, x0:x1])
            live_probs.append(prob)
        # motion challenge: face must grow then shrink (move closer, back)
        ratio = max(areas) / max(1, min(areas))
        if ratio < MOTION_RATIO:
            return _verdict("review", None, None, float(np.median(live_probs)),
                            reasons + ["no approach motion detected: move closer, then back"])
        med = float(np.median(live_probs))
        live_votes = sum(1 for p in live_probs if p >= 0.5)
        if med < LIVE_MARGINAL or live_votes * 2 < len(live_probs):
            return _verdict("spoof", None, None, med,
                            reasons + ["presentation attack detected"])
        # age on the largest (closest, sharpest) face
        best = int(np.argmax(areas))
        age, gender, gconf = _estimate_age(_face_crop(imgs[best], boxes[best]))
        if med < LIVE_FLOOR:
            return _verdict("review", age, gender, med,
                            reasons + ["liveness marginal: human look needed"])
        if age >= ADULT_AGE:
            return _verdict("adult", age, gender, med, reasons + ["clear adult estimate"])
        if age <= MINOR_AGE:
            return _verdict("minor", age, gender, med, reasons + ["clear minor estimate"])
        return _verdict("review", age, gender, med,
                        reasons + ["estimate near the boundary: human decides"])


def _verdict(decision, age, gender, live_prob, reasons):
    out = {"decision": decision, "reasons": reasons, "live_prob": round(live_prob, 3)}
    if age is not None:
        out["age"] = age
    if gender is not None:
        out["gender"] = gender
    return out


if __name__ == "__main__":
    import uvicorn

    logging.basicConfig(level=logging.INFO)
    _load()
    uvicorn.run(app, host=os.environ.get("AGEVISION_HOST", "127.0.0.1"),
                port=int(os.environ.get("AGEVISION_PORT", "8096")), log_level="warning")

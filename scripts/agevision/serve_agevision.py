#!/usr/bin/env python3
"""age-vision: loopback age-assurance sidecar for express minor appeals.

Pipeline (all local, nothing stored, nothing uploaded):
  YuNet face detection -> MiniFASNetV2+V1SE passive anti-spoof fusion ->
  FaceAge ClientScan age estimation (DINOv3-ViT-L + CORAL, ONNX, face-only).

FaceAge ClientScan (LAGENDA 84k): MAE 3.555 overall, 2.845 on ages 13-17,
beating MiVOLO v2 (3.650 paper / 3.365 measured on 13-17) with face-only
input. License obtained by the operator; model file is gated on Hugging
Face and lives outside the store alongside the other sidecar weights.

POST /verify {frames_b64: [jpeg,...]} runs the full appeal check:
  exactly-one-face per frame, duplicate-frame rejection, motion
  challenge (face must grow/shrink across frames: move closer, then
  back), fused liveness gate, then age with safety margins.

Margins (deliberately wide — no model verifies 18+; this is triage):
  age >= 25 + live  -> adult   (auto-release lane)
  age <= 15 + live  -> minor   (deny lane)
  anything else     -> review  (priority human queue)

Env: AGEVISION_MODELS (dir with faceage .onnx, yunet .onnx, minifas
.onnx files), AGEVISION_HOST/PORT. Loopback only — no auth, like the
laya shadow sidecar, because it never leaves the box.
"""

import base64
import binascii
import io
import json
import logging
import os
import threading

import cv2
import numpy as np

from fastapi import FastAPI, Request
from fastapi.responses import JSONResponse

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
# FaceAge reference preprocessing (do not retune here): 10% proportional
# bbox padding is REQUIRED — without it MAE degrades from 3.555 to ~3.76.
FACE_PAD = 0.10
IMG_SIZE = 224
_MEAN = np.array([0.485, 0.456, 0.406], dtype=np.float32)
_STD = np.array([0.229, 0.224, 0.225], dtype=np.float32)

MODELS = os.environ.get("AGEVISION_MODELS", os.path.expanduser("~/.agevision/models"))
FACEAGE = os.path.join(MODELS, "faceage_dino_fp32.onnx")
YUNET = os.path.join(MODELS, "yunet_2023mar.onnx")
FAS_V2 = os.path.join(MODELS, "fas_v2_80x80.onnx")
FAS_V1SE = os.path.join(MODELS, "fas_v1se_80x80.onnx")

app = FastAPI()
_lock = threading.Lock()
_faceage = None
_fas = []


def _load():
    global _faceage
    if not os.path.isfile(FACEAGE):
        raise FileNotFoundError(
            f"FaceAge ONNX model missing at {FACEAGE}: download "
            "faceage_dino_fp32.onnx from the (gated) Hugging Face repo "
            "TrungTran/faceage_ClientScan after accepting its conditions."
        )
    log.info("loading FaceAge ClientScan ONNX")
    opts = ort.SessionOptions()
    opts.graph_optimization_level = ort.GraphOptimizationLevel.ORT_ENABLE_ALL
    opts.intra_op_num_threads = 0  # all cores
    _faceage = ort.InferenceSession(
        FACEAGE, sess_options=opts, providers=["CPUExecutionProvider"])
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


def _padded_face_rgb(img_bgr, box):
    # FaceAge reference crop: bbox + 10% proportional padding, RGB.
    h, w = img_bgr.shape[:2]
    x, y, bw, bh = box
    pw, ph = bw * FACE_PAD, bh * FACE_PAD
    x0, y0 = max(0, int(x - pw)), max(0, int(y - ph))
    x1, y1 = min(w, int(x + bw + pw)), min(h, int(y + bh + ph))
    if x1 <= x0 or y1 <= y0:
        return None
    return cv2.cvtColor(img_bgr[y0:y1, x0:x0 + (x1 - x0)], cv2.COLOR_BGR2RGB)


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


def _estimate_age(face_rgb):
    if face_rgb is None:
        return None, None, None
    # [H,W,3] uint8 RGB -> [1,3,224,224] float32, ImageNet-normalized.
    # cv2 bicubic matches the reference PIL bicubic resize.
    img = cv2.resize(face_rgb, (IMG_SIZE, IMG_SIZE), interpolation=cv2.INTER_CUBIC)
    arr = img.astype(np.float32) / 255.0
    arr = (arr - _MEAN) / _STD
    x = np.ascontiguousarray(arr.transpose(2, 0, 1)[np.newaxis])
    age_logits, gender_logits = _faceage.run(None, {_faceage.get_inputs()[0].name: x})
    # CORAL ordinal regression: age = sum of sigmoids over 100 logits.
    clipped = np.clip(age_logits[0], -88.0, 88.0)
    age = float((1.0 / (1.0 + np.exp(-clipped))).sum())
    ex = np.exp(gender_logits[0] - gender_logits[0].max())
    g = ex / ex.sum()
    gidx = int(np.argmax(g))
    # API keeps the sidecar's historical F/M vocabulary (0=female, 1=male).
    return round(age, 1), ("F" if gidx == 0 else "M"), round(float(g[gidx]), 3)


def _frame_diff(a, b):
    ga = cv2.cvtColor(a, cv2.COLOR_BGR2GRAY).astype(np.float32)
    gb = cv2.cvtColor(b, cv2.COLOR_BGR2GRAY)
    if ga.shape != gb.shape:
        gb = cv2.resize(gb, (ga.shape[1], ga.shape[0]))
    return float(np.mean(np.abs(ga - gb)))


@app.get("/healthz")
def healthz():
    return {"status": "ok", "models_loaded": _faceage is not None and len(_fas) == 2}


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
        age, gender, gconf = _estimate_age(_padded_face_rgb(img, boxes[0]))
        if age is None:
            return JSONResponse({"error": "degenerate face crop"}, status_code=400)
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
        age, gender, gconf = _estimate_age(_padded_face_rgb(imgs[best], boxes[best]))
        if age is None:
            return _verdict("review", None, None, med,
                            reasons + ["degenerate face crop: retake"])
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

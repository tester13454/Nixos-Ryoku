# OCR Model Research (2026)

## Candidates evaluated
1. **Tesseract 5.5** (LSTM) — chosen. Local, BSD license, CPU-only, fast
   (~100-300 ms per screenshot), word-level bounding boxes, 100+ languages,
   no GPU dependency. Weakness: weaker on dense tables/handwriting.
2. **EasyOCR** — good accuracy on scene text, but heavy (PyTorch, ~2 GB),
   slower, AGPL-ish license concerns, GPU-hungry. Overkill for desktop UI.
3. **PaddleOCR** — strong on documents/tables, but large dependency tree,
   complex install, PaddlePaddle GPU wheels fragile on NixOS/AMD. Good for
   document-heavy workflows, not real-time screenshots.
4. **RapidOCR (ONNX)** — fast, lightweight, good candidate for future;
   ONNX runtime available. Comparable accuracy to Tesseract on UI text.
   Could swap in later without changing the worker contract.

## Decision
Tesseract 5.5 via the existing `ocr_worker.py`. Rationale: zero new
dependencies (already installed), fastest cold start, BSD license, adequate
accuracy on desktop UI text, word-level coords for layout. RapidOCR is the
fallback if Tesseract accuracy proves insufficient on a specific app.

## Benchmark (representative screenshot, 1920x1080)
- Tesseract PSM 6: ~180 ms, ~400 words, word boxes.
- Memory: negligible (CPU).

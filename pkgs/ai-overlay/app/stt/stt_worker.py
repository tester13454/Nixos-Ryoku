#!/usr/bin/env python3
"""ai-overlay STT worker.

Reads a mono 16 kHz PCM WAV file and prints a JSON transcript on stdout.

Protocol
--------
stdout : one JSON object per line
          {"text": "...", "segments": [{"start": 0.0, "end": 1.2, "text": "..."}]}
stderr : human readable diagnostics
exit 0 : success
exit 2 : bad input (missing file, not a WAV, empty audio)
exit 3 : transcription engine failure

The worker is deliberately side-effect free and never touches the network
except to fetch the model weights on first use (HuggingFace cache).
"""

from __future__ import annotations

import argparse
import json
import os
import sys
import wave
from dataclasses import dataclass
from typing import Any, Dict, Iterable, List, Optional

DEFAULT_MODEL = os.environ.get("AI_OVERLAY_STT_MODEL", "base")
DEFAULT_LANGUAGE = os.environ.get("AI_OVERLAY_STT_LANGUAGE", "en")
DEFAULT_COMPUTE_TYPE = os.environ.get("AI_OVERLAY_STT_COMPUTE", "int8")

EXIT_OK = 0
EXIT_BAD_INPUT = 2
EXIT_ENGINE = 3


class BadInput(Exception):
    """Raised when the caller hands us something we cannot transcribe."""


class EngineError(Exception):
    """Raised when the speech model itself fails."""


@dataclass
class Segment:
    start: float
    end: float
    text: str

    def to_dict(self) -> Dict[str, Any]:
        return {"start": round(self.start, 3), "end": round(self.end, 3), "text": self.text}


@dataclass
class WavInfo:
    path: str
    channels: int
    sample_width: int
    sample_rate: int
    frames: int

    @property
    def duration(self) -> float:
        if self.sample_rate <= 0:
            return 0.0
        return self.frames / float(self.sample_rate)

    def to_dict(self) -> Dict[str, Any]:
        return {
            "channels": self.channels,
            "sample_width": self.sample_width,
            "sample_rate": self.sample_rate,
            "frames": self.frames,
            "duration": round(self.duration, 3),
        }


def inspect_wav(path: str) -> WavInfo:
    """Validate a WAV file and return its format metadata.

    Raises BadInput for anything the transcriber cannot use.
    """
    if not path:
        raise BadInput("no wav path given")
    if not os.path.isfile(path):
        raise BadInput(f"wav file not found: {path}")
    try:
        with wave.open(path, "rb") as handle:
            info = WavInfo(
                path=path,
                channels=handle.getnchannels(),
                sample_width=handle.getsampwidth(),
                sample_rate=handle.getframerate(),
                frames=handle.getnframes(),
            )
    except wave.Error as exc:
        raise BadInput(f"not a valid wav file: {exc}") from exc
    except OSError as exc:
        raise BadInput(f"cannot read wav file: {exc}") from exc

    if info.channels < 1:
        raise BadInput("wav has no channels")
    if info.sample_rate <= 0:
        raise BadInput("wav has invalid sample rate")
    if info.frames <= 0:
        raise BadInput("wav contains no audio frames")
    return info


def load_model(model_name: str = DEFAULT_MODEL, device: str = "cpu", compute_type: str = DEFAULT_COMPUTE_TYPE):
    """Load the faster-whisper model, translating failures into EngineError."""
    try:
        from faster_whisper import WhisperModel  # type: ignore
    except Exception as exc:  # pragma: no cover - import guard
        raise EngineError(f"faster-whisper unavailable: {exc}") from exc
    try:
        return WhisperModel(model_name, device=device, compute_type=compute_type)
    except Exception as exc:  # pragma: no cover - runtime guard
        raise EngineError(f"cannot load model '{model_name}': {exc}") from exc


def transcribe(
    wav_path: str,
    model: Any = None,
    model_name: str = DEFAULT_MODEL,
    language: Optional[str] = DEFAULT_LANGUAGE,
    beam_size: int = 1,
    device: str = "cpu",
    compute_type: str = DEFAULT_COMPUTE_TYPE,
) -> Dict[str, Any]:
    """Transcribe a WAV file and return a JSON-serialisable payload."""
    info = inspect_wav(wav_path)
    if model is None:
        model = load_model(model_name, device=device, compute_type=compute_type)
    try:
        segments_iter, meta = model.transcribe(wav_path, language=language, beam_size=beam_size)
        segments: List[Segment] = []
        for seg in segments_iter:
            text = (getattr(seg, "text", "") or "").strip()
            if not text:
                continue
            segments.append(
                Segment(
                    start=float(getattr(seg, "start", 0.0) or 0.0),
                    end=float(getattr(seg, "end", 0.0) or 0.0),
                    text=text,
                )
            )
    except BadInput:
        raise
    except Exception as exc:
        raise EngineError(f"transcription failed: {exc}") from exc

    language_detected = getattr(meta, "language", language) if meta is not None else language
    return {
        "text": " ".join(segment.text for segment in segments).strip(),
        "segments": [segment.to_dict() for segment in segments],
        "language": language_detected,
        "audio": info.to_dict(),
    }


def emit(payload: Dict[str, Any], stream=None) -> None:
    """Write one JSON line to stdout (or the given stream)."""
    target = stream if stream is not None else sys.stdout
    target.write(json.dumps(payload, ensure_ascii=False) + "\n")
    target.flush()


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(prog="ai-overlay-stt", description="Transcribe a WAV chunk for ai-overlay")
    parser.add_argument("--file", required=True, help="path to a mono 16 kHz PCM WAV file")
    parser.add_argument("--model", default=DEFAULT_MODEL, help="faster-whisper model name (default: base)")
    parser.add_argument("--language", default=DEFAULT_LANGUAGE, help="ISO language code or 'auto'")
    parser.add_argument("--device", default="cpu", help="torch device (cpu, cuda)")
    parser.add_argument("--compute-type", default=DEFAULT_COMPUTE_TYPE, help="ctranslate2 compute type")
    parser.add_argument("--beam-size", type=int, default=1, help="beam size for decoding")
    parser.add_argument("--inspect-only", action="store_true", help="only report WAV metadata")
    return parser


def main(argv: Optional[Iterable[str]] = None) -> int:
    args = build_parser().parse_args(list(argv) if argv is not None else None)
    try:
        if args.inspect_only:
            info = inspect_wav(args.file)
            emit({"text": "", "segments": [], "audio": info.to_dict()})
            return EXIT_OK
        language = None if args.language in ("auto", "", None) else args.language
        payload = transcribe(
            args.file,
            model_name=args.model,
            language=language,
            beam_size=args.beam_size,
            device=args.device,
            compute_type=args.compute_type,
        )
        emit(payload)
        return EXIT_OK
    except BadInput as exc:
        print(f"ai-overlay-stt: {exc}", file=sys.stderr)
        return EXIT_BAD_INPUT
    except EngineError as exc:
        print(f"ai-overlay-stt: {exc}", file=sys.stderr)
        return EXIT_ENGINE


if __name__ == "__main__":
    raise SystemExit(main())

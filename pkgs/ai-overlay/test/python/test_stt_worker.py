"""Tests for the ai-overlay STT worker."""

from __future__ import annotations

import io
import json
import os
import sys
import wave
from pathlib import Path

import pytest

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "app" / "stt"))

import stt_worker  # noqa: E402


def write_wav(path: Path, frames: int = 16000, rate: int = 16000, channels: int = 1, width: int = 2) -> Path:
    with wave.open(str(path), "wb") as handle:
        handle.setnchannels(channels)
        handle.setsampwidth(width)
        handle.setframerate(rate)
        handle.writeframes(b"\x00" * (frames * channels * width))
    return path


# --------------------------- inspect_wav ---------------------------


def test_inspect_wav_reports_format(tmp_path):
    path = write_wav(tmp_path / "chunk.wav", frames=16000, rate=16000)
    info = stt_worker.inspect_wav(str(path))
    assert info.channels == 1
    assert info.sample_rate == 16000
    assert info.sample_width == 2
    assert info.frames == 16000
    assert info.duration == pytest.approx(1.0)
    assert info.to_dict()["duration"] == pytest.approx(1.0)


def test_inspect_wav_rejects_missing_file(tmp_path):
    with pytest.raises(stt_worker.BadInput):
        stt_worker.inspect_wav(str(tmp_path / "nope.wav"))


def test_inspect_wav_rejects_non_wav(tmp_path):
    path = tmp_path / "bad.wav"
    path.write_bytes(b"this is not a wav file at all")
    with pytest.raises(stt_worker.BadInput):
        stt_worker.inspect_wav(str(path))


def test_inspect_wav_rejects_empty_audio(tmp_path):
    path = write_wav(tmp_path / "empty.wav", frames=0)
    with pytest.raises(stt_worker.BadInput):
        stt_worker.inspect_wav(str(path))


def test_inspect_wav_rejects_missing_path_argument():
    with pytest.raises(stt_worker.BadInput):
        stt_worker.inspect_wav("")


# ---------------------------- transcribe ----------------------------


class FakeSegment:
    def __init__(self, start, end, text):
        self.start = start
        self.end = end
        self.text = text


class FakeMeta:
    language = "en"


class FakeModel:
    """Stand-in for faster-whisper's WhisperModel."""

    def __init__(self, segments=None, raises=False):
        self._segments = segments if segments is not None else [FakeSegment(0.0, 1.5, " hello ")]
        self._raises = raises
        self.calls = []

    def transcribe(self, path, language=None, beam_size=1):
        self.calls.append({"path": path, "language": language, "beam_size": beam_size})
        if self._raises:
            raise RuntimeError("engine exploded")
        return iter(self._segments), FakeMeta()


def test_transcribe_returns_text_and_segments(tmp_path):
    path = write_wav(tmp_path / "chunk.wav")
    model = FakeModel([FakeSegment(0.0, 1.0, "hello"), FakeSegment(1.0, 2.0, "world")])
    payload = stt_worker.transcribe(str(path), model=model)
    assert payload["text"] == "hello world"
    assert len(payload["segments"]) == 2
    assert payload["segments"][0] == {"start": 0.0, "end": 1.0, "text": "hello"}
    assert payload["language"] == "en"
    assert payload["audio"]["sample_rate"] == 16000


def test_transcribe_drops_empty_segments(tmp_path):
    path = write_wav(tmp_path / "chunk.wav")
    model = FakeModel([FakeSegment(0.0, 1.0, "  "), FakeSegment(1.0, 2.0, "kept")])
    payload = stt_worker.transcribe(str(path), model=model)
    assert payload["text"] == "kept"


def test_transcribe_passes_language_and_beam_size(tmp_path):
    path = write_wav(tmp_path / "chunk.wav")
    model = FakeModel()
    stt_worker.transcribe(str(path), model=model, language="de", beam_size=3)
    assert model.calls[0]["language"] == "de"
    assert model.calls[0]["beam_size"] == 3


def test_transcribe_wraps_engine_failures(tmp_path):
    path = write_wav(tmp_path / "chunk.wav")
    model = FakeModel(raises=True)
    with pytest.raises(stt_worker.EngineError):
        stt_worker.transcribe(str(path), model=model)


def test_transcribe_validates_before_touching_the_model(tmp_path):
    model = FakeModel()
    with pytest.raises(stt_worker.BadInput):
        stt_worker.transcribe(str(tmp_path / "missing.wav"), model=model)
    assert model.calls == []


# ------------------------------ emit ------------------------------


def test_emit_writes_single_json_line():
    buffer = io.StringIO()
    stt_worker.emit({"text": "hi", "segments": []}, stream=buffer)
    value = buffer.getvalue()
    assert value.endswith("\n")
    assert len(value.strip().split("\n")) == 1
    assert json.loads(value)["text"] == "hi"


# ------------------------------ CLI ------------------------------


def test_cli_inspect_only(tmp_path, capsys):
    path = write_wav(tmp_path / "chunk.wav")
    code = stt_worker.main(["--file", str(path), "--inspect-only"])
    assert code == stt_worker.EXIT_OK
    payload = json.loads(capsys.readouterr().out.strip())
    assert payload["text"] == ""
    assert payload["audio"]["sample_rate"] == 16000


def test_cli_reports_bad_input(tmp_path, capsys):
    code = stt_worker.main(["--file", str(tmp_path / "missing.wav")])
    assert code == stt_worker.EXIT_BAD_INPUT
    assert "not found" in capsys.readouterr().err


def test_cli_requires_file_argument():
    with pytest.raises(SystemExit):
        stt_worker.main([])


def test_cli_auto_language_is_translated_to_none():
    args = stt_worker.build_parser().parse_args(["--file", "x.wav", "--language", "auto"])
    assert args.language == "auto"


def test_parser_defaults_match_environment_contract():
    args = stt_worker.build_parser().parse_args(["--file", "x.wav"])
    assert args.model == stt_worker.DEFAULT_MODEL
    assert args.language == stt_worker.DEFAULT_LANGUAGE
    assert args.compute_type == stt_worker.DEFAULT_COMPUTE_TYPE
    assert args.beam_size == 1

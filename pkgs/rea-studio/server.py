#!/usr/bin/env python3
"""Rea Studio: local, loopback-only web UI for REA + OmniRoute + opencode."""

from __future__ import annotations

import argparse
import atexit
import hashlib
import html
import json
import os
import re
import secrets
import shutil
import signal
import stat
import subprocess
import sys
import threading
import time
import urllib.error
import urllib.request
from datetime import datetime, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import parse_qs, urlparse

VERSION = "0.1.0"
MAX_BODY = 64 * 1024
MAX_FOCUS = 8000

AGENT_PROMPT = """You are REA, a precise reverse-engineering agent.

The user message is an analysis brief. Follow it exactly.
Use the REA MCP server (`rea`) and the `reverse-engineer-anything` skill.
The analysis provider is Ghidra. Static analysis is the default; only perform
runtime capture when the brief explicitly says runtime capture is ENABLED.
Never use shell commands, never modify the target, and never write outside the
current run directory. Cite concrete evidence (addresses, offsets, function
names, tool output) for every material claim. Write `report.md` in the current
directory before finishing."""


def now_iso() -> str:
    return datetime.now(timezone.utc).isoformat(timespec="seconds")


def program(name: str) -> str:
    return shutil.which(name) or name


def env_path(name: str, default: str) -> str:
    return os.environ.get(name, default)


class Config:
    def __init__(self) -> None:
        here = Path(__file__).resolve().parent
        self.home = Path.home()
        self.state_dir = Path(
            env_path("REA_STUDIO_STATE_DIR", str(self.home / ".local/state/rea-studio"))
        ).expanduser()
        self.runs_dir = self.state_dir / "runs"
        self.opencode_config_dir = self.state_dir / "opencode"
        self.static_dir = Path(env_path("REA_STUDIO_STATIC", str(here / "static")))
        self.prompt_template = Path(
            env_path("REA_STUDIO_PROMPT_TEMPLATE", str(here / "prompt.md"))
        )
        self.rea_bin = env_path("REA_STUDIO_REA_BIN", program("rea"))
        self.opencode_bin = env_path("REA_STUDIO_OPENCODE_BIN", program("opencode"))
        self.opencode_export_bin = env_path(
            "REA_STUDIO_OPENCODE_EXPORT_BIN", self.opencode_bin
        )
        self.ghidra_dir = env_path("REA_STUDIO_GHIDRA_DIR", "")
        self.java_home = env_path("REA_STUDIO_JAVA_HOME", "")
        self.skills_dir = env_path("REA_STUDIO_SKILLS_DIR", "")
        self.omniroute_url = env_path(
            "OMNIROUTE_URL", "http://127.0.0.1:20128/v1"
        ).rstrip("/")
        self.provider = env_path("REA_STUDIO_PROVIDER", "omniroute")
        self.default_model = env_path("REA_STUDIO_MODEL", "kr/claude-sonnet-4.5")
        self.job_timeout = int(env_path("REA_STUDIO_JOB_TIMEOUT", "3600"))
        self.host = env_path("REA_STUDIO_HOST", "127.0.0.1")
        self.port = int(env_path("REA_STUDIO_PORT", "8733"))
        self.key_file = Path(
            env_path(
                "REA_STUDIO_OMNIROUTE_KEY_FILE",
                str(self.home / ".config/rea-studio/omniroute.key"),
            )
        ).expanduser()
        self.api_key = self.load_api_key()
        self.token = secrets.token_urlsafe(32)
        self.started = time.time()


    def load_api_key(self) -> str:
        env_key = os.environ.get("OMNIROUTE_API_KEY", "").strip()
        if env_key:
            return env_key
        try:
            return self.key_file.read_text(encoding="utf-8").strip()
        except OSError:
            return ""

    @staticmethod
    def _make_writable(path: Path) -> None:
        for root, _dirs, files in os.walk(path):
            os.chmod(root, os.stat(root).st_mode | stat.S_IWUSR | stat.S_IXUSR)
            for name in files:
                item = Path(root) / name
                os.chmod(item, os.stat(item).st_mode | stat.S_IWUSR)

    def prepare_skills(self) -> None:
        if not self.skills_dir:
            return
        src = Path(self.skills_dir)
        if not src.is_dir():
            return
        dest = self.opencode_config_dir / "skills"
        if dest.exists():
            self._make_writable(dest)
            shutil.rmtree(dest)
        shutil.copytree(src, dest)
        self._make_writable(dest)


CFG = Config()


def iso_from_ms(ms: int | float | None) -> str | None:
    if not ms:
        return None
    return datetime.fromtimestamp(float(ms) / 1000, timezone.utc).isoformat(
        timespec="seconds"
    )


def read_json_file(path: Path, fallback):
    try:
        return json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return fallback


def write_json_atomic(path: Path, data, mode: int | None = None) -> None:
    tmp = path.with_suffix(path.suffix + ".tmp")
    tmp.write_text(json.dumps(data, indent=2) + "\n", encoding="utf-8")
    if mode is not None:
        os.chmod(tmp, mode)
    os.replace(tmp, path)


def run_version(binary: str) -> tuple[bool, str]:
    if not binary:
        return False, "not configured"
    try:
        proc = subprocess.run(
            [binary, "--version"],
            capture_output=True,
            text=True,
            timeout=8,
            check=False,
        )
        text = (proc.stdout or proc.stderr).strip().splitlines()
        return proc.returncode == 0, (text[0] if text else "unknown")
    except (OSError, subprocess.TimeoutExpired) as exc:
        return False, str(exc)


def probe_models(timeout: float = 4.0) -> tuple[bool, list[str], str | None]:
    url = f"{CFG.omniroute_url}/models"
    headers = {"Accept": "application/json"}
    if CFG.api_key:
        headers["Authorization"] = f"Bearer {CFG.api_key}"
        headers["x-api-key"] = CFG.api_key
    try:
        req = urllib.request.Request(url, headers=headers)
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            payload = json.loads(resp.read().decode("utf-8"))
        data = payload.get("data") if isinstance(payload, dict) else payload
        ids = []
        if isinstance(data, list):
            for item in data:
                if isinstance(item, dict) and isinstance(item.get("id"), str):
                    ids.append(item["id"])
        return True, sorted(set(ids)), None
    except urllib.error.HTTPError as exc:
        if exc.code == 401:
            return False, [], "authentication required — add the OmniRoute API key in Setup"
        return False, [], f"HTTP {exc.code}"
    except (OSError, ValueError) as exc:
        return False, [], str(exc)


health_cache_lock = threading.Lock()
health_cache: tuple[float, dict] | None = None


def health() -> dict:
    global health_cache
    with health_cache_lock:
        if health_cache and time.time() - health_cache[0] < 5:
            return health_cache[1]

    rea_ok, rea_version = run_version(CFG.rea_bin)
    oc_ok, oc_version = run_version(CFG.opencode_bin)
    ghidra = Path(CFG.ghidra_dir) if CFG.ghidra_dir else None
    ghidra_ok = bool(
        ghidra
        and (ghidra / "support" / "analyzeHeadless").is_file()
        and os.access(ghidra / "support" / "analyzeHeadless", os.X_OK)
    )
    java_ok = bool(CFG.java_home and (Path(CFG.java_home) / "bin" / "java").is_file())
    omni_ok, models, omni_error = probe_models()

    result = {
        "ok": rea_ok and oc_ok and ghidra_ok and java_ok,
        "version": VERSION,
        "uptime": int(time.time() - CFG.started),
        "checks": {
            "rea": {"ok": rea_ok, "detail": rea_version},
            "opencode": {"ok": oc_ok, "detail": oc_version},
            "ghidra": {"ok": ghidra_ok, "detail": CFG.ghidra_dir or "not configured"},
            "java": {"ok": java_ok, "detail": CFG.java_home or "not configured"},
            "omniroute": {
                "ok": omni_ok,
                "detail": omni_error or f"{len(models)} models",
            },
        },
        "models": models[:300],
        "omniroute_url": CFG.omniroute_url,
        "default_model": CFG.default_model,
        "provider": CFG.provider,
    }
    with health_cache_lock:
        health_cache = (time.time(), result)
    return result


def target_info(path: Path) -> dict:
    if path.is_file():
        digest = hashlib.sha256()
        size = 0
        with path.open("rb") as handle:
            for chunk in iter(lambda: handle.read(1024 * 1024), b""):
                digest.update(chunk)
                size += len(chunk)
        return {
            "path": str(path),
            "name": path.name,
            "kind": "file",
            "size": size,
            "size_human": human_size(size),
            "sha256": digest.hexdigest(),
        }
    return {
        "path": str(path),
        "name": path.name or str(path),
        "kind": "directory",
        "size": None,
        "size_human": "directory",
        "sha256": None,
    }


def human_size(size: int) -> str:
    value = float(size)
    for unit in ("B", "KiB", "MiB", "GiB", "TiB"):
        if value < 1024 or unit == "TiB":
            return f"{value:.0f} {unit}" if unit == "B" else f"{value:.1f} {unit}"
        value /= 1024
    return f"{size} B"


def validate_target(raw: str) -> Path:
    if not isinstance(raw, str) or not raw.strip():
        raise ValueError("target path is required")
    path = Path(os.path.expanduser(raw.strip()))
    if not path.is_absolute():
        path = Path.cwd() / path
    try:
        path = path.resolve(strict=True)
    except OSError as exc:
        raise ValueError(f"target does not exist: {exc}") from exc
    if not (path.is_file() or path.is_dir()):
        raise ValueError("target must be a regular file or a directory")
    if not os.access(path, os.R_OK):
        raise ValueError("target is not readable")
    if "\n" in str(path) or "\r" in str(path):
        raise ValueError("target path contains a newline")
    return path


_working_model_cache: dict[str, str] = {}


def _first_working_model() -> str:
    """Return the first model from the gateway that answers a chat request."""
    if "value" in _working_model_cache:
        return _working_model_cache["value"]
    ok, models, _ = probe_models()
    if not ok:
        return CFG.default_model or ""
    for candidate in models:
        try:
            body = json.dumps(
                {"model": candidate, "messages": [{"role": "user", "content": "ok"}], "max_tokens": 1}
            ).encode()
            req = urllib.request.Request(
                f"{CFG.omniroute_url}/chat/completions",
                data=body,
                headers={
                    "Authorization": f"Bearer {CFG.api_key}",
                    "Content-Type": "application/json",
                },
            )
            with urllib.request.urlopen(req, timeout=10):
                _working_model_cache["value"] = candidate
                return candidate
        except Exception:
            continue
    fallback = models[0] if models else (CFG.default_model or "")
    _working_model_cache["value"] = fallback
    return fallback


def resolve_model(raw: str | None = None) -> str:
    """Resolve a requested model id to one the gateway actually serves.

    ``auto`` (and an empty/missing value) is not a real model on OmniRoute
    for this key, so fall back to the first model that answers a chat
    request. A requested id that the gateway rejects is also replaced.
    """
    model = (raw if raw is not None else CFG.default_model or "").strip()
    if model.startswith(CFG.provider + "/"):
        model = model[len(CFG.provider) + 1 :]
    if model in ("", "auto"):
        model = _first_working_model()
    # Verify the chosen model actually answers; replace if not.
    try:
        body = json.dumps(
            {"model": model, "messages": [{"role": "user", "content": "ok"}], "max_tokens": 1}
        ).encode()
        req = urllib.request.Request(
            f"{CFG.omniroute_url}/chat/completions",
            data=body,
            headers={
                "Authorization": f"Bearer {CFG.api_key}",
                "Content-Type": "application/json",
            },
        )
        urllib.request.urlopen(req, timeout=10).read()
    except Exception:
        model = _first_working_model()
    if not re.fullmatch(r"[A-Za-z0-9._:/+@-]{1,200}", model):
        raise ValueError("invalid model id")
    return model


def validate_model(raw: str) -> str:
    return resolve_model(raw)


def render_prompt(info: dict, mode: str, focus: str, runtime: bool, model: str) -> str:
    template = CFG.prompt_template.read_text(encoding="utf-8")
    runtime_text = "ENABLED (the user explicitly allowed execution/capture)" if runtime else "DISABLED (static analysis only)"
    values = {
        "TARGET": info["path"],
        "TARGET_NAME": info["name"],
        "KIND": info["kind"],
        "SIZE": info["size_human"],
        "SHA256": info["sha256"] or "not computed for directories",
        "MODE": mode,
        "RUNTIME": runtime_text,
        "FOCUS": focus.strip() or "General reverse engineering: understand structure, behavior, and reconstruction path.",
        "DATE": now_iso(),
        "MODEL": model,
        "PROVIDER": CFG.provider,
    }
    template = re.sub(
        r"\{\{(\w+)\}\}",
        lambda match: str(values.get(match.group(1), match.group(0))),
        template,
    )
    template += (
        "\n\n---\n\nRuntime context for this run:\n"
        f"- Target: {info['path']}\n"
        f"- Run directory: {info['run_dir']}\n"
        f"- Provider: {CFG.provider} / {model}\n"
        f"- Ghidra: {CFG.ghidra_dir or 'not configured'}\n"
        f"- JDK: {CFG.java_home or 'not configured'}\n"
        "Use only the run directory for output. The target may be read-only.\n"
    )
    return template


def make_opencode_config(info: dict, model: str, run_dir: Path) -> dict:
    provider = CFG.provider
    model = resolve_model(model)
    target = Path(info["path"])
    allowed = {
        str(run_dir): "allow",
        str(run_dir) + "/**": "allow",
        str(target): "allow",
    }
    if target.is_dir():
        allowed[str(target) + "/**"] = "allow"

    permission = {
        "edit": "allow",
        "bash": "deny",
        "webfetch": "deny",
        "websearch": "deny",
        "question": "deny",
        "task": "deny",
        "external_directory": allowed,
    }

    mcp_env = {
        "REA_ANALYSIS_PROVIDER": "ghidra",
        "REA_MCP_INPUT_SCHEMA_PROFILE": "compact",
    }
    if CFG.ghidra_dir:
        mcp_env["GHIDRA_INSTALL_DIR"] = CFG.ghidra_dir
    if CFG.java_home:
        mcp_env["JAVA_HOME"] = CFG.java_home

    return {
        "$schema": "https://opencode.ai/config.json",
        "autoupdate": False,
        "share": "disabled",
        "model": f"{provider}/{model}",
        "small_model": f"{provider}/{model}",
        "provider": {
            provider: {
                "npm": "@ai-sdk/openai-compatible",
                "name": "OmniRoute",
                "options": {
                    "baseURL": CFG.omniroute_url,
                    "apiKey": CFG.api_key or "omniroute-local",
                },
                "models": {model: {"name": model}},
            }
        },
        "mcp": {
            "rea": {
                "type": "local",
                "command": [CFG.rea_bin, "mcp"],
                "enabled": True,
                "timeout": 600000,
                "environment": mcp_env,
            }
        },
        "agent": {
            "rea": {
                "description": "REA reverse-engineering agent (Ghidra provider)",
                "mode": "primary",
                "prompt": AGENT_PROMPT,
                "permission": permission,
            }
        },
        "permission": permission,
    }


def format_event(line: str) -> str:
    text = line.strip()
    if not text:
        return ""
    try:
        event = json.loads(text)
    except ValueError:
        return text
    if not isinstance(event, dict):
        return text

    etype = event.get("type") or event.get("event") or ""
    part = event.get("part")
    if isinstance(part, dict):
        if part.get("type") == "text" and part.get("text"):
            return str(part["text"])
        if part.get("type") == "tool":
            return f"[tool] {part.get('tool') or part.get('name') or 'unknown'}"
    if etype in ("text", "assistant_text") and event.get("text"):
        return str(event["text"])
    if etype in ("tool", "tool_use", "tool_call"):
        name = event.get("name") or event.get("tool") or "tool"
        return f"[tool] {name}"
    if etype in ("error", "session_error") and event.get("error"):
        error = event["error"]
        if isinstance(error, dict):
            data = error.get("data")
            if isinstance(data, dict) and data.get("message"):
                return f"[error] {data['message']}"
            if error.get("message"):
                return f"[error] {error['message']}"
            if error.get("name"):
                return f"[error] {error['name']}"
        return f"[error] {error}"
    if etype in ("step_start", "step_finish", "session", "status"):
        return ""
    if isinstance(event.get("message"), dict):
        content = event["message"].get("content")
        if isinstance(content, list):
            chunks = [
                str(item.get("text", ""))
                for item in content
                if isinstance(item, dict) and item.get("type") == "text"
            ]
            if chunks:
                return "".join(chunks)
    return ""


def find_session_id(value, depth: int = 0):
    if depth > 8:
        return None
    if isinstance(value, dict):
        for key in ("sessionID", "sessionId", "session_id"):
            candidate = value.get(key)
            if isinstance(candidate, str) and candidate.startswith("ses_"):
                return candidate
        for key in ("info", "properties", "message", "session"):
            found = find_session_id(value.get(key), depth + 1)
            if found:
                return found
    elif isinstance(value, list):
        for item in value:
            found = find_session_id(item, depth + 1)
            if found:
                return found
    return None


def extract_report(exported: dict) -> str:
    messages = exported.get("messages") if isinstance(exported, dict) else None
    if not isinstance(messages, list):
        return ""
    for msg in reversed(messages):
        if not isinstance(msg, dict):
            continue
        info = msg.get("info") or {}
        role = info.get("role") or msg.get("role")
        if role != "assistant":
            continue
        chunks = []
        for part in msg.get("parts") or []:
            if isinstance(part, dict) and part.get("type") == "text":
                chunk = part.get("text")
                if chunk:
                    chunks.append(str(chunk))
        if chunks:
            return "\n".join(chunks).strip()
    return ""


class Job:
    def __init__(
        self,
        target: Path,
        mode: str,
        model: str,
        focus: str,
        runtime: bool,
    ) -> None:
        stamp = datetime.now().strftime("%Y%m%d-%H%M%S")
        self.id = f"{stamp}-{secrets.token_hex(3)}"
        self.dir = CFG.runs_dir / self.id
        self.dir.mkdir(parents=True, exist_ok=False)
        self.target = target
        self.mode = mode
        self.model = model
        self.focus = focus
        self.runtime = runtime
        self.status = "queued"
        self.stage = "Queued"
        self.created = now_iso()
        self.started = None
        self.finished = None
        self.exit_code = None
        self.error = None
        self.session_id = None
        self.proc: subprocess.Popen | None = None
        self.cancel_requested = False
        self.lock = threading.Lock()
        self.init_paths()
        self.log_path.touch()
        self.events_path.touch()
        self.save()

    def init_paths(self) -> None:
        self.status_path = self.dir / "status.json"
        self.log_path = self.dir / "job.log"
        self.events_path = self.dir / "events.jsonl"
        self.report_path = self.dir / "report.md"
        self.prompt_path = self.dir / "prompt.md"
        self.config_path = self.dir / "opencode.json"
        self.session_path = self.dir / "session.json"
        self.meta_path = self.dir / "target.info.json"

    @classmethod
    def load(cls, job_dir: Path) -> "Job | None":
        data = read_json_file(job_dir / "status.json", {})
        job_id = data.get("id")
        if not isinstance(job_id, str):
            return None
        job = cls.__new__(cls)
        job.id = job_id
        job.dir = job_dir
        job.target = Path(str(data.get("target", "")))
        job.mode = str(data.get("mode", "auto"))
        job.model = str(data.get("model", CFG.default_model))
        job.focus = str(data.get("focus", ""))
        job.runtime = bool(data.get("runtime", False))
        job.status = str(data.get("status", "failed"))
        job.stage = str(data.get("stage", ""))
        job.created = data.get("created")
        job.started = data.get("started")
        job.finished = data.get("finished")
        job.exit_code = data.get("exit_code")
        job.error = data.get("error")
        job.session_id = data.get("session_id")
        job.proc = None
        job.cancel_requested = False
        job.lock = threading.Lock()
        job.init_paths()
        return job

    def update(self, **kwargs) -> None:
        with self.lock:
            for key, value in kwargs.items():
                setattr(self, key, value)
            self.save()

    def save(self) -> None:
        data = {
            "id": self.id,
            "target": str(self.target),
            "target_name": self.target.name,
            "mode": self.mode,
            "model": self.model,
            "provider": CFG.provider,
            "focus": self.focus,
            "runtime": self.runtime,
            "status": self.status,
            "stage": self.stage,
            "created": self.created,
            "started": self.started,
            "finished": self.finished,
            "exit_code": self.exit_code,
            "error": self.error,
            "session_id": self.session_id,
            "dir": str(self.dir),
            "has_report": self.report_path.exists(),
            "log_bytes": self.log_path.stat().st_size if self.log_path.exists() else 0,
        }
        write_json_atomic(self.status_path, data)

    def snapshot(self) -> dict:
        with self.lock:
            data = read_json_file(self.status_path, {})
        data["log_bytes"] = self.log_path.stat().st_size if self.log_path.exists() else 0
        data["has_report"] = self.report_path.exists()
        return data

    def kill(self) -> None:
        proc = self.proc
        if not proc or proc.poll() is not None:
            return
        try:
            os.killpg(os.getpgid(proc.pid), signal.SIGTERM)
        except OSError:
            try:
                proc.terminate()
            except OSError:
                pass
        for _ in range(20):
            if proc.poll() is not None:
                return
            time.sleep(0.1)
        try:
            os.killpg(os.getpgid(proc.pid), signal.SIGKILL)
        except OSError:
            try:
                proc.kill()
            except OSError:
                pass


class Manager:
    def __init__(self) -> None:
        self.jobs: dict[str, Job] = {}
        self.active: Job | None = None
        self.lock = threading.Lock()

    def load_existing(self) -> None:
        for status_file in sorted(CFG.runs_dir.glob("*/status.json"), reverse=True):
            data = read_json_file(status_file, {})
            job_id = data.get("id")
            if not isinstance(job_id, str):
                continue
            if data.get("status") in ("queued", "running", "hashing", "finalizing", "cancelling"):
                data["status"] = "failed"
                data["stage"] = "Interrupted by server restart"
                data["error"] = "server restarted before the job finished"
                data["finished"] = now_iso()
                write_json_atomic(status_file, data)
            job = Job.load(status_file.parent)
            if job:
                self.jobs[job.id] = job

    def create(self, target: Path, mode: str, model: str, focus: str, runtime: bool) -> Job:
        with self.lock:
            if self.active is not None:
                raise RuntimeError("another analysis is already running")
            job = Job(target, mode, model, focus, runtime)
            self.jobs[job.id] = job
            self.active = job
        thread = threading.Thread(target=self.run, args=(job,), daemon=True)
        thread.start()
        return job

    def run(self, job: Job) -> None:
        timer = None
        try:
            job.update(status="hashing", stage="Hashing target and preparing prompt")
            info = target_info(job.target)
            info["run_dir"] = str(job.dir)
            write_json_atomic(job.meta_path, info)

            prompt = render_prompt(info, job.mode, job.focus, job.runtime, job.model)
            job.prompt_path.write_text(prompt, encoding="utf-8")

            config = make_opencode_config(info, job.model, job.dir)
            write_json_atomic(job.config_path, config, mode=0o600)

            env = os.environ.copy()
            env.update(
                {
                    "OPENCODE_CONFIG": str(job.config_path),
                    "OPENCODE_CONFIG_DIR": str(CFG.opencode_config_dir),
                    "OMNIROUTE_URL": CFG.omniroute_url,
                }
            )
            if CFG.ghidra_dir:
                env["GHIDRA_INSTALL_DIR"] = CFG.ghidra_dir
            if CFG.java_home:
                env["JAVA_HOME"] = CFG.java_home
            env["REA_ANALYSIS_PROVIDER"] = "ghidra"

            title = f"REA: {info['name']} [{job.id}]"
            cmd = [
                CFG.opencode_bin,
                "run",
                "--format",
                "json",
                "--model",
                f"{CFG.provider}/{job.model}",
                "--agent",
                "rea",
                "--title",
                title,
                "--auto",
                prompt,
            ]

            job.update(
                status="running",
                stage="opencode is running the REA agent",
                started=now_iso(),
            )

            def on_timeout() -> None:
                if job.proc and job.proc.poll() is None:
                    job.update(status="cancelling", stage="Job timed out; stopping")
                    job.kill()

            timer = threading.Timer(CFG.job_timeout, on_timeout)
            timer.daemon = True
            timer.start()

            session_id = None
            with job.log_path.open("a", encoding="utf-8") as log_file, job.events_path.open(
                "a", encoding="utf-8"
            ) as events_file:
                proc = subprocess.Popen(
                    cmd,
                    cwd=job.dir,
                    env=env,
                    stdout=subprocess.PIPE,
                    stderr=subprocess.STDOUT,
                    text=True,
                    bufsize=1,
                    start_new_session=True,
                )
                job.proc = proc
                assert proc.stdout is not None
                for line in proc.stdout:
                    events_file.write(line)
                    events_file.flush()
                    if not session_id:
                        try:
                            session_id = find_session_id(json.loads(line))
                        except ValueError:
                            pass
                    formatted = format_event(line)
                    if formatted:
                        log_file.write(formatted)
                        if not formatted.endswith("\n"):
                            log_file.write("\n")
                        log_file.flush()
                    if job.cancel_requested and proc.poll() is None:
                        job.kill()
                exit_code = proc.wait()
                job.exit_code = exit_code

            if session_id:
                job.update(session_id=session_id)

            if job.cancel_requested:
                job.update(
                    status="cancelled",
                    stage="Cancelled",
                    finished=now_iso(),
                    error=job.error or "cancelled by user",
                )
                return

            job.update(status="finalizing", stage="Extracting report and evidence")
            report = ""
            if job.report_path.exists():
                report = job.report_path.read_text(encoding="utf-8", errors="replace").strip()

            if not session_id:
                session_id = self.find_session(title, job)
                if session_id:
                    job.update(session_id=session_id)

            if session_id:
                exported = self.export_session(session_id, job)
                if exported:
                    write_json_atomic(job.session_path, exported)
                    if not report:
                        report = extract_report(exported)

            if report:
                job.report_path.write_text(report.rstrip() + "\n", encoding="utf-8")
                job.update(
                    status="done" if job.exit_code == 0 else "failed",
                    stage="Complete" if job.exit_code == 0 else "Finished with errors",
                    finished=now_iso(),
                    error=None if job.exit_code == 0 else f"opencode exited with {job.exit_code}",
                )
            else:
                job.update(
                    status="failed",
                    stage="No report produced",
                    finished=now_iso(),
                    error="the agent did not produce report.md or an exportable assistant message",
                )
        except Exception as exc:  # noqa: BLE001 - surface any failure to the UI
            job.update(
                status="failed",
                stage="Failed",
                finished=now_iso(),
                error=str(exc),
            )
            with job.log_path.open("a", encoding="utf-8") as log_file:
                log_file.write(f"\n[fatal] {exc}\n")
        finally:
            if timer:
                timer.cancel()
            with self.lock:
                if self.active is job:
                    self.active = None

    def find_session(self, title: str, job: Job) -> str | None:
        try:
            proc = subprocess.run(
                [CFG.opencode_bin, "session", "list", "-n", "100", "--format", "json"],
                cwd=job.dir,
                capture_output=True,
                text=True,
                timeout=30,
                check=False,
            )
            sessions = json.loads(proc.stdout or "[]")
        except (OSError, subprocess.TimeoutExpired, ValueError):
            return None
        if not isinstance(sessions, list):
            return None
        for session in sessions:
            if isinstance(session, dict) and session.get("title") == title:
                sid = session.get("id")
                if isinstance(sid, str):
                    return sid
        for session in sessions:
            if isinstance(session, dict) and session.get("directory") == str(job.dir):
                sid = session.get("id")
                if isinstance(sid, str):
                    return sid
        return None

    def export_session(self, session_id: str, job: Job) -> dict | None:
        try:
            proc = subprocess.run(
                [CFG.opencode_export_bin, "export", session_id],
                cwd=job.dir,
                capture_output=True,
                text=True,
                timeout=120,
                check=False,
            )
            if proc.returncode != 0:
                return None
            data = json.loads(proc.stdout)
            return data if isinstance(data, dict) else None
        except (OSError, subprocess.TimeoutExpired, ValueError):
            return None

    def get(self, job_id: str) -> Job | None:
        with self.lock:
            return self.jobs.get(job_id)

    def list(self) -> list[dict]:
        rows = []
        for status_file in CFG.runs_dir.glob("*/status.json"):
            data = read_json_file(status_file, {})
            if data.get("id"):
                rows.append(data)
        rows.sort(key=lambda item: item.get("created", ""), reverse=True)
        return rows[:200]


MANAGER = Manager()


def check_origin(handler: BaseHTTPRequestHandler) -> bool:
    origin = handler.headers.get("Origin")
    if not origin:
        return True
    allowed = {
        f"http://127.0.0.1:{CFG.port}",
        f"http://localhost:{CFG.port}",
        f"http://[::1]:{CFG.port}",
    }
    return origin in allowed


class Handler(BaseHTTPRequestHandler):
    server_version = f"ReaStudio/{VERSION}"

    def log_message(self, fmt: str, *args) -> None:
        sys.stderr.write("%s - %s\n" % (self.address_string(), fmt % args))

    def send_json(self, code: int, payload) -> None:
        body = json.dumps(payload).encode("utf-8")
        self.send_response(code)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.send_header("Cache-Control", "no-store")
        self.end_headers()
        self.wfile.write(body)

    def send_text(self, code: int, text: str, content_type: str = "text/plain; charset=utf-8") -> None:
        body = text.encode("utf-8")
        self.send_response(code)
        self.send_header("Content-Type", content_type)
        self.send_header("Content-Length", str(len(body)))
        self.send_header("Cache-Control", "no-store")
        self.end_headers()
        self.wfile.write(body)

    def end_headers(self) -> None:
        self.send_header("X-Content-Type-Options", "nosniff")
        self.send_header("X-Frame-Options", "DENY")
        self.send_header("Referrer-Policy", "no-referrer")
        self.send_header(
            "Content-Security-Policy",
            "default-src 'self'; base-uri 'none'; frame-ancestors 'none'; "
            "form-action 'self'; img-src 'self' data:; script-src 'self'; "
            "style-src 'self' 'unsafe-inline'; connect-src 'self'; "
            "manifest-src 'self'; worker-src 'self'",
        )
        super().end_headers()

    def check_host(self) -> bool:
        host = self.headers.get("Host", "")
        allowed = {
            f"127.0.0.1:{CFG.port}",
            f"localhost:{CFG.port}",
            f"[::1]:{CFG.port}",
        }
        return host in allowed

    def send_file(self, path: Path, content_type: str) -> None:
        try:
            size = path.stat().st_size
        except OSError:
            self.send_error(404)
            return
        self.send_response(200)
        self.send_header("Content-Type", content_type)
        self.send_header("Content-Length", str(size))
        self.send_header("Cache-Control", "no-cache")
        self.end_headers()
        try:
            with path.open("rb") as handle:
                shutil.copyfileobj(handle, self.wfile, length=128 * 1024)
        except OSError:
            pass

    def body_json(self):
        length = self.headers.get("Content-Length")
        if not length:
            return {}
        try:
            size = int(length)
        except ValueError as exc:
            raise ValueError("invalid Content-Length") from exc
        if size > MAX_BODY:
            raise ValueError("request body too large")
        raw = self.rfile.read(size)
        if not raw:
            return {}
        content_type = self.headers.get("Content-Type", "")
        if "application/json" not in content_type:
            raise ValueError("Content-Type must be application/json")
        return json.loads(raw.decode("utf-8"))

    def require_token(self) -> None:
        supplied = self.headers.get("X-Rea-Token", "")
        if not secrets.compare_digest(supplied, CFG.token):
            raise PermissionError("invalid or missing X-Rea-Token")

    def do_GET(self) -> None:  # noqa: N802
        if not self.check_host():
            self.send_json(403, {"error": "host not allowed"})
            return
        parsed = urlparse(self.path)
        path = parsed.path
        query = parse_qs(parsed.query)

        if path == "/":
            index = CFG.static_dir / "index.html"
            try:
                body = index.read_text(encoding="utf-8")
            except OSError:
                self.send_error(500, "UI assets missing")
                return
            body = body.replace("__REA_TOKEN__", html.escape(CFG.token))
            body = body.replace("__DEFAULT_MODEL__", html.escape(CFG.default_model))
            body = body.replace("__DEFAULT_PROVIDER__", html.escape(CFG.provider))
            self.send_text(200, body, "text/html; charset=utf-8")
            return

        static_files = {
            "/static/app.css": ("app.css", "text/css; charset=utf-8"),
            "/static/app.js": ("app.js", "text/javascript; charset=utf-8"),
            "/static/icon.svg": ("icon.svg", "image/svg+xml"),
            "/manifest.webmanifest": ("manifest.webmanifest", "application/manifest+json"),
            "/sw.js": ("sw.js", "text/javascript; charset=utf-8"),
            "/icon.svg": ("icon.svg", "image/svg+xml"),
        }
        if path in static_files:
            name, ctype = static_files[path]
            self.send_file(CFG.static_dir / name, ctype)
            return

        if path == "/healthz":
            self.send_text(200, "ok\n")
            return

        if path.startswith("/api/"):
            try:
                self.require_token()
            except PermissionError as exc:
                self.send_json(403, {"error": str(exc)})
                return

        if path == "/api/health":
            self.send_json(200, health())
            return
        if path == "/api/models":
            ok, models, error = probe_models()
            self.send_json(200, {"ok": ok, "models": models, "error": error})
            return
        if path == "/api/runs":
            self.send_json(200, {"runs": MANAGER.list()})
            return
        if path == "/api/config":
            self.send_json(
                200,
                {
                    "default_model": CFG.default_model,
                    "provider": CFG.provider,
                    "omniroute_url": CFG.omniroute_url,
                    "job_timeout": CFG.job_timeout,
                    "has_api_key": bool(CFG.api_key),
                    "key_file": str(CFG.key_file),
                },
            )
            return

        match = re.fullmatch(r"/api/jobs/([A-Za-z0-9._-]+)", path)
        if match:
            job = MANAGER.get(match.group(1))
            if not job:
                self.send_json(404, {"error": "job not found"})
                return
            self.send_json(200, job.snapshot())
            return

        match = re.fullmatch(r"/api/jobs/([A-Za-z0-9._-]+)/log", path)
        if match:
            job = MANAGER.get(match.group(1))
            if not job:
                self.send_json(404, {"error": "job not found"})
                return
            try:
                offset = max(0, int(query.get("offset", ["0"])[0]))
            except ValueError:
                offset = 0
            data = b""
            if job.log_path.exists():
                with job.log_path.open("rb") as handle:
                    handle.seek(offset)
                    data = handle.read(256 * 1024)
            self.send_json(
                200,
                {
                    "offset": offset,
                    "next": offset + len(data),
                    "data": data.decode("utf-8", errors="replace"),
                    "status": job.snapshot().get("status"),
                },
            )
            return

        match = re.fullmatch(r"/api/jobs/([A-Za-z0-9._-]+)/(report|prompt|events|session)", path)
        if match:
            job = MANAGER.get(match.group(1))
            if not job:
                self.send_json(404, {"error": "job not found"})
                return
            kind = match.group(2)
            mapping = {
                "report": (job.report_path, "text/markdown; charset=utf-8"),
                "prompt": (job.prompt_path, "text/plain; charset=utf-8"),
                "events": (job.events_path, "application/x-ndjson; charset=utf-8"),
                "session": (job.session_path, "application/json; charset=utf-8"),
            }
            file_path, ctype = mapping[kind]
            if not file_path.exists():
                self.send_text(404, f"{kind} not available yet\n")
                return
            self.send_file(file_path, ctype)
            return

        self.send_error(404)

    def do_POST(self) -> None:  # noqa: N802
        if not self.check_host():
            self.send_json(403, {"error": "host not allowed"})
            return
        parsed = urlparse(self.path)
        path = parsed.path
        if not check_origin(self):
            self.send_json(403, {"error": "origin not allowed"})
            return
        try:
            self.require_token()
            payload = self.body_json()
        except PermissionError as exc:
            self.send_json(403, {"error": str(exc)})
            return
        except (ValueError, json.JSONDecodeError) as exc:
            self.send_json(400, {"error": str(exc)})
            return

        try:
            if path == "/api/pick":
                mode = str(payload.get("mode", "file"))
                if mode not in ("file", "directory"):
                    raise ValueError("invalid picker mode")
                zenity = shutil.which("zenity")
                if not zenity:
                    self.send_json(501, {"error": "zenity is not installed"})
                    return
                args = [zenity, "--file-selection", "--title=Select a target"]
                if mode == "directory":
                    args.append("--directory")
                proc = subprocess.run(args, capture_output=True, text=True, check=False)
                selected = proc.stdout.strip()
                self.send_json(200, {"path": selected if proc.returncode == 0 and selected else None})
                return

            if path == "/api/config/key":
                key = str(payload.get("key", "")).strip()
                if not key:
                    raise ValueError("API key is empty")
                CFG.key_file.parent.mkdir(parents=True, exist_ok=True)
                tmp = CFG.key_file.with_suffix(CFG.key_file.suffix + ".tmp")
                tmp.write_text(key + "\n", encoding="utf-8")
                os.chmod(tmp, 0o600)
                os.replace(tmp, CFG.key_file)
                CFG.api_key = key
                global health_cache
                health_cache = None
                self.send_json(200, {"ok": True, "has_api_key": True})
                return

            if path == "/api/config/key/clear":
                try:
                    CFG.key_file.unlink()
                except OSError:
                    pass
                CFG.api_key = ""
                health_cache = None
                self.send_json(200, {"ok": True, "has_api_key": False})
                return

            if path == "/api/jobs":
                raw_target = payload.get("target", "")
                target = validate_target(raw_target)
                mode = str(payload.get("mode", "auto"))
                if mode not in ("auto", "native", "javascript", "dotnet", "android", "firmware", "mixed"):
                    raise ValueError("invalid analysis mode")
                model = validate_model(str(payload.get("model", "")))
                focus = str(payload.get("focus", ""))[:MAX_FOCUS]
                runtime = bool(payload.get("runtime", False))
                job = MANAGER.create(target, mode, model, focus, runtime)
                self.send_json(202, job.snapshot())
                return

            match = re.fullmatch(r"/api/jobs/([A-Za-z0-9._-]+)/cancel", path)
            if match:
                job = MANAGER.get(match.group(1))
                if not job:
                    self.send_json(404, {"error": "job not found"})
                    return
                if job.proc and job.proc.poll() is None:
                    job.cancel_requested = True
                    job.update(status="cancelling", stage="Stopping")
                    job.kill()
                self.send_json(200, job.snapshot())
                return

            self.send_json(404, {"error": "not found"})
        except ValueError as exc:
            self.send_json(400, {"error": str(exc)})
        except RuntimeError as exc:
            self.send_json(409, {"error": str(exc)})
        except Exception as exc:  # noqa: BLE001
            self.send_json(500, {"error": str(exc)})


def parse_args() -> argparse.Namespace:
    parser = argparse.ArgumentParser(description="Rea Studio local web UI")
    parser.add_argument("--host", default=CFG.host)
    parser.add_argument("--port", type=int, default=CFG.port)
    parser.add_argument("--state-dir", default=str(CFG.state_dir))
    parser.add_argument("--model", default=CFG.default_model)
    parser.add_argument("--open", action="store_true", help="open the UI in a browser")
    return parser.parse_args()


def main() -> int:
    args = parse_args()
    if args.host not in ("127.0.0.1", "localhost", "::1"):
        print("Rea Studio refuses to bind to a non-loopback address", file=sys.stderr)
        return 2
    CFG.host = args.host
    CFG.port = args.port
    CFG.state_dir = Path(args.state_dir).expanduser()
    CFG.runs_dir = CFG.state_dir / "runs"
    CFG.opencode_config_dir = CFG.state_dir / "opencode"
    CFG.state_dir.mkdir(parents=True, exist_ok=True)
    CFG.runs_dir.mkdir(parents=True, exist_ok=True)
    CFG.opencode_config_dir.mkdir(parents=True, exist_ok=True)
    CFG.default_model = args.model or CFG.default_model
    CFG.prepare_skills()
    MANAGER.jobs.clear()
    MANAGER.active = None
    MANAGER.load_existing()

    server = ThreadingHTTPServer((CFG.host, CFG.port), Handler)
    server.daemon_threads = True

    def shutdown(_signum, _frame):
        threading.Thread(target=server.shutdown, daemon=True).start()

    signal.signal(signal.SIGTERM, shutdown)
    signal.signal(signal.SIGINT, shutdown)

    url = f"http://{CFG.host}:{CFG.port}/"
    print(f"Rea Studio {VERSION} on {url}", file=sys.stderr)
    print(f"State: {CFG.state_dir}", file=sys.stderr)
    if args.open:
        threading.Timer(0.8, lambda: subprocess.run(["xdg-open", url], check=False)).start()
    try:
        server.serve_forever()
    finally:
        server.server_close()
        active = MANAGER.active
        if active:
            active.kill()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

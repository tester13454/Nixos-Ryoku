# omp-backend: the loopback WebSocket backend for omphoria.
#
# One process per connection: the backend spawns `omp --mode rpc-ui`
# rooted at the caller's chosen workspace, relays the NDJSON frames to
# the browser unchanged (the protocol is the app's conversation), and
# accepts prompt / abort / set_* commands from the UI. Static UI files
# are served from the same address; no external network applies.
"""
omphoria backend: spawns omp --mode rpc-ui and streams its NDJSON frames
to a browser over a WebSocket. One RPC child per WS connection; runs on
loopback only, serves the static UI, and answers /api endpoints for the
UI's pickers. Model queries hit the local Ollama server; the agent child
itself is the single surface the user interacts with.
"""

import asyncio
import json
import os
import shutil
import urllib.request
from pathlib import Path

from aiohttp import WSMsgType, web

UI_DIR = Path(__file__).resolve().parent / "ui"
HOST = os.environ.get("OMPHORIA_HOST", "127.0.0.1")
PORT = int(os.environ.get("OMPHORIA_PORT", "8935"))
OLLAMA = os.environ.get("OMPHORIA_OLLAMA", "http://127.0.0.1:11434")
DEFAULT_WORKSPACE = os.environ.get("OMPHORIA_WORKSPACE", str(Path.home() / "nixos"))
DEFAULT_MODEL = os.environ.get("OMPHORIA_MODEL", "ollama/saluki:latest")
DEFAULT_THINKING = os.environ.get("OMPHORIA_THINKING", "off")
THINKING_LEVELS = ["off", "low", "medium", "xhigh"]

EVENT_FILTER = [
    "agent_start", "turn_start", "turn_end", "message_update",
    "message_end", "agent_end", "notice", "queue_update",
    "tool_execution_start", "tool_execution_end",
]


class Session:
    """One omp --mode rpc-ui child + its bookkeeping."""

    serial = 0

    def __init__(self, ws, workspace, model, thinking):
        self.ws = ws
        self.workspace = workspace
        self.model = model
        self.thinking = thinking
        Session.serial += 1
        self.seq = Session.serial
        self.proc = None
        self.pending = {}      # frame id -> asyncio future for the ack
        self.ready = asyncio.Event()
        self.exit = asyncio.Queue()

    async def send_to_ui(self, obj):
        try:
            await self.ws.send_str(json.dumps(obj))
        except Exception:
            pass

    async def send_child(self, obj):
        if not self.ready.is_set():
            await self.ready.wait()
        if self.proc and self.proc.stdin and not self.proc.stdin.is_closing():
            blob = json.dumps(obj)
            self.proc.stdin.write((blob + "\n").encode())
            await self.proc.stdin.drain()

    async def reader(self):
        """Drain the child's stdout NDJSON frames into the browser."""
        import sys
        while True:
            line = await self.proc.stdout.readline()
            if not line:
                break
            txt = line.decode("utf-8", "replace").strip()
            if not txt:
                continue
            try:
                frame = json.loads(txt)
            except json.JSONDecodeError:
                await self.send_to_ui({"type": "omphoria", "event": "bad_frame", "data": txt[:400]})
                continue
            t = frame.get("type")
            if t == "ready":
                self.ready.set()
                try:
                    await self.send_child({"id": "negotiate-2", "type": "negotiate_protocol", "protocolVersion": 2})
                except Exception:
                    pass
                try:
                    await self.send_child({
                        "id": "opt-events", "type": "set_event_filter",
                        "events": EVENT_FILTER, "messageUpdates": "delta",
                    })
                except Exception:
                    pass
                try:
                    await self.send_child({"id": "opt-ask", "type": "set_ask_dialog", "enabled": True})
                except Exception:
                    pass
                await self.send_to_ui({"type": "omphoria", "event": "ready", "data": frame})
                continue
            if t == "extension_ui_request":
                # The browser is the UI: pass the frame through (the UI
                # decides as the user). setWidget/autoresearch noise is
                # presentation-only and harmless unanswered.
                await self.send_to_ui(frame)
                continue
            await self.send_to_ui(frame)

    async def run(self):
        # The omp binary is pinned by the package (OMPHORIA_OMPPATH set by
        # the runtime wrapper); sbutil.which is only a dev fallback. Any
        # ELF-rewritten copy (e.g. a nixpkgs bun build) silently degrades
        # to a bare bun CLI, so we don't trust the PATH lookup.
        omp = os.environ.get("OMPHORIA_OMPPATH") or shutil.which("omp")
        if not omp:
            await self.send_to_ui({"type": "omphoria", "event": "error", "data": "omp not found in PATH"})
            self.exit.put_nowait(0)
            return
        ws = os.path.expanduser(self.workspace)
        if not os.path.isdir(ws):
            await self.send_to_ui({"type": "omphoria", "event": "error", "data": f"workspace does not exist: {ws}"})
            self.exit.put_nowait(0)
            return
        args = [
            omp, "--mode", "rpc-ui", "--no-session",
            "--model", self.model, "--thinking", self.thinking,
        ]
        cfg = os.environ.get("OMPHORIA_CONFIG", "")
        if cfg and os.path.isfile(cfg):
            args += ["--config", cfg]
        try:
            self.proc = await asyncio.create_subprocess_exec(
                *args,
                cwd=ws,
                stdin=asyncio.subprocess.PIPE,
                stdout=asyncio.subprocess.PIPE,
                stderr=asyncio.subprocess.DEVNULL,
                limit=64 * 1024 * 1024,
            )
        except Exception as e:
            await self.send_to_ui({"type": "omphoria", "event": "error", "data": f"could not spawn omp: {e}"})
            self.exit.put_nowait(0)
            return

        reader = asyncio.ensure_future(self.reader())
        rc = await self.proc.wait()
        self.ready.set()
        await self.send_to_ui({"type": "omphoria", "event": "child_exit", "data": {"returncode": rc}})
        try:
            self.exit.put_nowait(rc)
        except Exception:
            pass


async def api_models(request: web.Request) -> web.Response:
    try:
        with urllib.request.urlopen(f"{OLLAMA}/api/tags", timeout=5) as r:
            tags = json.load(r)
        models = [{"name": m.get("name"), "size": m.get("size")} for m in tags.get("models", [])]
    except Exception:
        models = []
    return web.json_response({"models": models})


async def api_config(request: web.Request) -> web.Response:
    return web.json_response({
        "workspace": DEFAULT_WORKSPACE,
        "model": DEFAULT_MODEL,
        "thinking": DEFAULT_THINKING,
        "thinkingLevels": THINKING_LEVELS,
    })


async def ws_handler(request: web.Request) -> web.WebSocketResponse:
    ws = web.WebSocketResponse(max_msg_size=32 * 1024 * 1024)
    await ws.prepare(request)
    session = None
    try:
        async for msg in ws:
            if msg.type != WSMsgType.TEXT:
                if msg.type in (WSMsgType.CLOSE, WSMsgType.CLOSING, WSMsgType.ERROR):
                    break
                continue
            try:
                data = json.loads(msg.data)
            except json.JSONDecodeError:
                continue
            mtype = data.get("type")
            if mtype == "open":
                # re-open = retire the old child (EOF on its stdin ends it
                # cleanly; the reader drains whatever is in flight)
                old = session
                if old and old.proc and old.proc.returncode is None:
                    try:
                        old.proc.stdin.close()
                    except Exception:
                        pass
                session = Session(ws, data.get("workspace") or DEFAULT_WORKSPACE,
                                  data.get("model") or DEFAULT_MODEL,
                                  data.get("thinking") or DEFAULT_THINKING)
                asyncio.ensure_future(session.run())
            elif session is None:
                continue
            elif mtype == "prompt":
                session.seq += 1
                await session.send_child({"id": f"p{session.seq}", "type": "prompt",
                                          "message": data.get("message", "")})
            elif mtype == "abort":
                session.seq += 1
                await session.send_child({"id": f"a{session.seq}", "type": "abort"})
            elif mtype == "set_model":
                session.seq += 1
                await session.send_child({"id": f"m{session.seq}", "type": "set_model",
                                          "provider": data.get("provider"), "modelId": data.get("modelId")})
            elif mtype == "set_thinking":
                session.seq += 1
                await session.send_child({"id": f"t{session.seq}", "type": "set_thinking_level",
                                          "level": data.get("level")})
            elif mtype == "get_state":
                session.seq += 1
                await session.send_child({"id": f"g{session.seq}", "type": "get_state"})
            elif mtype == "extension_ui_response":
                session.seq += 1
                await session.send_child({"id": f"u{session.seq}", "type": "extension_ui_response",
                                          "id": data.get("id"), **data.get("payload", {})})
    finally:
        if session and session.proc and session.proc.returncode is None:
            try:
                session.proc.stdin.close()
            except Exception:
                pass
    return ws


def main():
    app = web.Application()
    app.router.add_get("/api/models", api_models)
    app.router.add_get("/api/config", api_config)
    app.router.add_get("/ws", ws_handler)
    app.router.add_get("/", lambda r: web.FileResponse(UI_DIR / "index.html"))
    app.router.add_static("/", str(UI_DIR), show_index=False)
    print(f"omphoria: http+ws listening on http://{HOST}:{PORT}", flush=True)
    web.run_app(app, host=HOST, port=PORT, access_log=None,
                print=None if os.environ.get("OMPHORIA_DEBUG") else lambda *_: None)


if __name__ == "__main__":
    main()

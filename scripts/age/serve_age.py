#!/usr/bin/env python3
"""Shadow-mode laya-age inference service (loopback only).

Loads the fine-tuned age checkpoint once, answers fixed-question-set
predict calls. LOG-ONLY consumer: the Go profiler writes verdicts to
age_shadow_verdicts; nothing here can enforce anything.

Stdlib HTTP only (no new deps in the training venv).

  POST /predict  {state: str, questions: {...}} -> {answers: {...}}
  GET  /health   -> {status, model, device}

Env: AGE_CKPT (dir), AGE_HOST (default 127.0.0.1), AGE_PORT (default 8095).
"""
import json
import os
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

CKPT = os.environ.get("AGE_CKPT", os.path.expanduser("~/.layatrain/laya-age-1k/laya-age"))
HOST = os.environ.get("AGE_HOST", "127.0.0.1")
PORT = int(os.environ.get("AGE_PORT", "8095"))

import laya  # noqa: E402

assert laya.__version__ == "0.4.2", laya.__version__
agent = laya.load(CKPT)
DEVICE = getattr(getattr(agent, "model", None), "device", "cuda")


class Handler(BaseHTTPRequestHandler):
    server_version = "age-serve/1"

    def _send(self, code, obj):
        body = json.dumps(obj).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        if self.path == "/health":
            return self._send(200, {"status": "ok", "model": "laya-age",
                                    "device": str(DEVICE)})
        return self._send(404, {"error": "not found"})

    def do_POST(self):
        if self.path != "/predict":
            return self._send(404, {"error": "not found"})
        try:
            n = int(self.headers.get("Content-Length", 0))
            req = json.loads(self.rfile.read(n) or b"{}")
            state, questions = req["state"], req["questions"]
            if not isinstance(state, str) or not questions:
                raise ValueError("need {state, questions}")
        except Exception as e:
            return self._send(400, {"error": f"bad request: {e}"})
        try:
            res = agent.predict(state, questions)
            answers = res["answers"] if isinstance(res, dict) else res.answers
            return self._send(200, {"answers": answers})
        except Exception as e:
            return self._send(500, {"error": f"inference failed: {e}"})

    def log_message(self, *a):
        pass


if __name__ == "__main__":
    print(f"age-serve: ckpt={CKPT} device={DEVICE} on {HOST}:{PORT}", flush=True)
    ThreadingHTTPServer((HOST, PORT), Handler).serve_forever()

#!/usr/bin/env python3
"""Offline oracle tests for the delta-local solver server.

Boots server/solver_server.py on a scratch port and checks the engines:
fractions, complex numbers, equations, systems, polynomials, radicals,
percent conversions, numeric->exact rationalization, CORS.

Run:
    python3 server/test_solver_server.py
(requires sympy; on NixOS: nix shell nixpkgs#python3Packages.sympy)
"""

import json
import os
import subprocess
import sys
import time
import urllib.request

HERE = os.path.dirname(os.path.abspath(__file__))
PORT = int(os.environ.get("SOLVER_TEST_PORT", "20199"))
BASE = "http://127.0.0.1:%d" % PORT

PASS = 0
FAIL = 0


def req(method, path, body=None):
    data = json.dumps(body).encode() if body is not None else None
    r = urllib.request.Request(BASE + path, data=data, method=method,
                               headers={"Content-Type": "application/json"} if data else {})
    with urllib.request.urlopen(r, timeout=15) as resp:
        return resp.status, resp.headers, json.loads(resp.read().decode())


def req_json(method, url, body=None):
    data = json.dumps(body).encode() if body is not None else None
    r = urllib.request.Request(url, data=data, method=method,
                               headers={"Content-Type": "application/json"} if data else {})
    with urllib.request.urlopen(r, timeout=30) as resp:
        return resp.status, resp.headers, json.loads(resp.read().decode())


# a stand-in for llama-server: OpenAI-compatible, records the last request
STUB_ENGINE = r'''
import json, sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
PORT = int(sys.argv[1]); LAST = sys.argv[2]
class H(BaseHTTPRequestHandler):
    def _json(self, code, obj):
        b = json.dumps(obj).encode()
        self.send_response(code); self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(b))); self.end_headers(); self.wfile.write(b)
    def do_GET(self):
        if self.path == "/health": self._json(200, {"status": "ok"}); return
        if self.path.startswith("/v1/models"):
            self._json(200, {"object": "list", "data": [{"id": "bundled-stub", "object": "model"}]}); return
        self._json(404, {"error": "not found"})
    def do_POST(self):
        n = int(self.headers.get("Content-Length") or 0)
        raw = self.rfile.read(n) if n else b"{}"
        if self.path.startswith("/v1/chat/completions"):
            payload = json.loads(raw.decode() or "{}")
            with open(LAST, "w") as f: json.dump(payload, f)
            msgs = payload.get("messages", [])
            last = (msgs[-1].get("content", "") if msgs else "")
            if "REASON" in last:   # a reasoning model: answer in reasoning_content
                self._json(200, {"choices": [{"message": {"role": "assistant", "content": "",
                                                          "reasoning_content": "easy"}}]}); return
            # a tool model: first round asks for math_solve, then it answers
            if any(m.get("role") == "tool" for m in msgs):
                toolres = [m for m in msgs if m.get("role") == "tool"][-1].get("content", "")
                ans = "3x^2-2x+8" if '"ok": true' in toolres or '"ok":true' in toolres else "tool failed: " + toolres
                self._json(200, {"choices": [{"message": {"role": "assistant", "content": ans}}]}); return
            if "TOOLCALL" in last:
                self._json(200, {"choices": [{"message": {"role": "assistant", "content": "",
                                                      "tool_calls": [{"id": "c1", "type": "function",
                                                                      "function": {"name": "math_solve",
                                                                                   "arguments": json.dumps({"expr": "(3x^3-8x^2+12x-16)/(x-2)", "kind": "division"})}}]}}]}); return
            self._json(200, {"choices": [{"message": {"role": "assistant", "content": "stub-ok"}}]}); return
        self._json(404, {"error": "not found"})
    def log_message(self, *a): pass
ThreadingHTTPServer(("127.0.0.1", PORT), H).serve_forever()
'''


def solve(payload):
    code, _, body = req("POST", "/solve", payload)
    return body


def check(name, cond, extra=""):
    global PASS, FAIL
    if cond:
        PASS += 1
        print("PASS %s" % name)
    else:
        FAIL += 1
        print("FAIL %s  %s" % (name, extra))


def main():
    proc = subprocess.Popen(
        [sys.executable, os.path.join(HERE, "solver_server.py"), "--port", str(PORT)],
        stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    try:
        # wait for /health
        for _ in range(80):
            try:
                code, _, h = req("GET", "/health")
                break
            except Exception:
                time.sleep(0.25)
        else:
            print("FAIL server never became healthy")
            sys.exit(1)

        check("health ok", h.get("ok") is True and bool(h.get("sympy")), str(h))

        # CORS preflight (the extension fetches from the page origin)
        r = urllib.request.Request(BASE + "/solve", method="OPTIONS")
        with urllib.request.urlopen(r, timeout=5) as resp:
            check("cors preflight", resp.status == 204 and
                  resp.headers.get("Access-Control-Allow-Origin") == "*", str(resp.headers))

        cases = [
            # (name, payload, expected answer)
            ("fraction product 1/5*5/16", {"expr": "1/5*5/16", "kind": "arithmetic"}, "1/16"),
            ("laTeX frac from client", {"expr": "((1)/(5))*((5)/(16))", "kind": "arithmetic"}, "1/16"),
            ("decimals add exact", {"expr": "0.1+0.2", "kind": "arithmetic"}, "3/10"),
            ("decimal to whole", {"expr": "0.75+0.25", "kind": "arithmetic"}, "1"),
            ("complex square", {"expr": "(-4+9i)^2", "kind": "complex"}, "-65-72i"),
            ("complex conjugate product", {"expr": "(3+2i)(3-2i)", "kind": "complex"}, "13"),
            ("complex plain add", {"expr": "(2+3i)+(5-7i)", "kind": "complex"}, "7-4i"),
            ("linear equation", {"expr": "3x-4=20", "kind": "equation"}, "8"),
            ("quadratic roots", {"expr": "x^2-5x+6=0", "kind": "quadratic"}, None),  # {2,3}
            ("system two unknowns", {"expr": "x+y=5, x-y=1", "kind": "system"}, "3, 2"),
            ("polynomial expand", {"expr": "(x+2)(x+3)", "kind": "polynomial"}, "x^2+5x+6"),
            ("radical simplify", {"expr": "sqrt(8)", "kind": "simplify"}, "2sqrt(2)"),
            ("percent of", {"expr": "50 percent of 80", "kind": "arithmetic"}, "40"),
            ("division exact", {"expr": "((3)/(4))/((5)/(8))", "kind": "arithmetic"}, "6/5"),
            ("live polynomial sum", {"expr": "(-5x^(2)+x+9) + (-9x^(2)+9x)", "kind": "polynomial"}, "-14x^2+10x+9"),
            ("system: one solution", {"expr": "x+y=5, x-y=1", "kind": "solution_count"}, "One Solution"),
            ("system: no solution", {"expr": "y=2x+1, y=2x+3", "kind": "solution_count"}, "No Solution"),
            ("system: parallel standard form", {"expr": "3x+2y=6, 3x+2y=12", "kind": "solution_count"}, "No Solution"),
            ("system: infinitely many", {"expr": "y=2x+1, 2y=4x+2", "kind": "solution_count"}, "Infinitely Many Solutions"),
            ("system: underdetermined", {"expr": "x+y=5", "kind": "solution_count"}, "Infinitely Many Solutions"),
            ("consistency: inconsistent", {"expr": "y=-2x+3, y=-2x-4", "kind": "consistency"}, "Inconsistent"),
            ("consistency: consistent", {"expr": "y=-2x+3, y=2x-4", "kind": "consistency"}, "Consistent"),
            # v0.6 engine families
            ("complete the square: vertex form", {"expr": "x^2+6x+5", "kind": "completesquare", "prompt": "Complete the square. Write in vertex form."}, "(x+3)^2-4"),
            ("complete the square: vertex", {"expr": "y=x^2-4x+3", "kind": "completesquare", "prompt": "What is the vertex of the parabola?"}, "(2,-1)"),
            ("complete the square: a != 1", {"expr": "2x^2+8x-1", "kind": "completesquare", "prompt": "Write in vertex form."}, "2(x+2)^2-9"),
            ("complete the square: intermediate step (live shape)", {"expr": "-5x^(2)-40x = -320", "kind": "completesquare", "prompt": "What is the intermediate step in the form (x+a)^2=b as a result of completing the square for the following equation?"}, "(x+4)^2=80"),
            ("quadprops: roots exact", {"expr": "x^2-4x+1", "kind": "quadprops", "prompt": "Solve using the quadratic formula."}, ["2-sqrt(3)", "2+sqrt(3)"]),
            ("quadprops: vertex", {"expr": "y=x^2-4x+3", "kind": "quadprops", "prompt": "What is the vertex?"}, "(2,-1)"),
            ("quadprops: coefficient b", {"expr": "y=3x^2-7x+2", "kind": "quadprops", "prompt": "What is the value of b?"}, "-7"),
            ("quadprops: axis", {"expr": "y=x^2+6x+5", "kind": "quadprops", "prompt": "What is the axis of symmetry?"}, "x=-3"),
            ("division: remainder", {"expr": "(x^2+3x+1) / (x-2)", "kind": "division", "prompt": "What is the remainder when the polynomial is divided by x-2?"}, "11"),
            ("division: quotient", {"expr": "(x^2+3x+1) / (x-2)", "kind": "division", "prompt": "What is the quotient?"}, "x+5"),
            ("factor: trinomial", {"expr": "x^2-5x+6", "kind": "factor", "prompt": "Factor completely."}, "(x-3)(x-2)"),
            ("factor: grouping", {"expr": "x^3+x^2+x+1", "kind": "factor", "prompt": "Factor by grouping."}, "(x+1)(x^2+1)"),
            ("binomial: expand", {"expr": "(x+3)^4", "kind": "binomial", "prompt": "Expand using the binomial theorem."}, "x^4+12x^3+54x^2+108x+81"),
            ("endbehavior: odd negative", {"expr": "-x^3+x+1", "kind": "endbehavior", "prompt": "Describe the end behavior."}, "as x->-inf, f(x)->up; as x->+inf, f(x)->down"),
            ("transform: left and up", {"expr": "x^2", "kind": "transform", "prompt": "The graph of f(x)=x^2 is shifted 3 units to the left and 2 units up. Write g(x)."}, "(x+3)^2+2"),
            ("transform: reflection", {"expr": "x^2", "kind": "transform", "prompt": "The graph of f(x)=x^2 is reflected over the x-axis."}, "-x^2"),
            ("regression: clean line", {"expr": "(1,2), (2,4), (3,6)", "kind": "regression", "prompt": "Find the line of best fit."}, "y=2x"),
            ("magic number: sum", {"expr": "", "kind": "magicnumber", "prompt": "The sum of a number and 5 is 12. What is the number?"}, "7"),
            # v0.7.4: the constant that completes the square
            ("squareconstant: odd b", {"expr": "x^2-17x=-35", "kind": "squareconstant", "prompt": "If using the method of completing the square to solve the quadratic equation below, which number would have to be added to \"complete the square\"?"}, "72.25"),
            ("squareconstant: odd b, plus", {"expr": "x^2+17x=-14", "kind": "squareconstant", "prompt": "which number would have to be added to complete the square?"}, "72.25"),
            ("squareconstant: even b", {"expr": "x^2-4x=-5", "kind": "squareconstant", "prompt": "which number would have to be added to complete the square?"}, "4"),
            ("squareconstant: a != 1", {"expr": "2x^2+8x=-1", "kind": "squareconstant", "prompt": "which number would have to be added to complete the square?"}, "4"),
            # v0.7.4: the coordinate plane
            ("coordinate plane: one point", {"expr": "Plot the point (-3, 2).", "kind": "coordinate_plane", "prompt": "Plot the point (-3, 2)."}, "(-3, 2)"),
            ("coordinate plane: two points", {"expr": "Plot the points (2, 3) and (4, -5).", "kind": "coordinate_plane", "prompt": "Plot the points (2, 3) and (4, -5)."}, "(2, 3), (4, -5)"),
            ("coordinate plane: fractions", {"expr": "Plot the point (1/2, -1/4).", "kind": "coordinate_plane", "prompt": "Plot the point (1/2, -1/4)."}, "(1/2, -1/4)"),
            # v0.7.9: multivariable monomials are math, not prose ("4xyz^3" is
            # 4*x*y*z^3). Reported live: gcfBinomial3 -19x^5-4xyz^3 died as
            # "prose in expression".
            ("factor: multivariable GCF (qlines)", {"expr": "-19x^5-4xyz^3", "kind": "factor", "prompt": "Factor completely.", "mathFrom": "qlines"}, "-x(19x^4+4yz^3)"),
            ("factor: multivariable GCF (prompt, glued run)", {"expr": "-19x^5-4xyz^3", "kind": "factor", "prompt": "Factor completely.", "mathFrom": "prompt"}, "-x(19x^4+4yz^3)"),
            ("structured math skips the prose guard", {"expr": "xy + 1", "kind": "simplify", "mathFrom": "qlines"}, "xy+1"),
            # v0.7.9: synthetic division level 2 asks for q(x)+r(x)/b(x) and
            # used to be answered with the bare remainder ("0").
            ("division: synthetic L2 combined form, exact", {"expr": "(3x^3-8x^2+12x-16)/(x-2)", "kind": "division", "prompt": "Use synthetic division to find the result when \\(3x^{3}-8x^{2}+12x-16\\) is divided by \\(x-2\\). If there is a remainder, express the result in the form \\(q(x)+\\frac{r(x)}{b(x)}\\)."}, "3x^2-2x+8"),
            ("division: combined form with remainder", {"expr": "(x^2+1)/(x-1)", "kind": "division", "prompt": "Divide. If there is a remainder, express the result in the form q(x)+r(x)/b(x)."}, "x+1+2/(x-1)"),
            # v0.7.9: a family engine that cannot do its shape falls back to
            # the generic engine instead of erroring out to the model tier.
            ("generic fallback rescues a failed family", {"expr": "x^2", "kind": "transform", "prompt": "Write g(x)."}, "x^2"),
            ("unseen skillcode, plain arithmetic", {"expr": "2(3+4)", "kind": "someUnseenSkill"}, "14"),
        ]

        for name, payload, want in cases:
            try:
                out = solve(payload)
            except Exception as e:
                check(name, False, "request error %s" % e)
                continue
            if want is None:
                # quadratic: answer must be one of the roots, display both
                okq = out.get("ok") and out.get("answer") in ("2", "3") and "2" in out.get("display", "") and "3" in out.get("display", "")
                check(name, okq, str(out))
            elif isinstance(want, (list, tuple, set)):
                check(name, out.get("ok") and out.get("answer") in want,
                      "want one of %r got %r" % (want, out))
            else:
                check(name, out.get("ok") and out.get("answer") == want,
                      "want %r got %r" % (want, out))

        # conversions reported for the numeric-rationalize path
        out = solve({"expr": "0.35*2", "kind": "arithmetic", "hints": {"ways": {"float→exact rational": 3}}})
        check("hinted conversion used", out.get("ok") and out.get("answer") == "7/10" and out.get("converted") == "float→exact rational", str(out))

        # honest failure: garbage input must not crash the server
        out = solve({"expr": "hello world friends", "kind": "auto"})
        check("bad input rejected, server lives", out.get("ok") is False, str(out))
        # v0.7.9: prose that stands alone is still refused on the prompt path
        out = solve({"expr": "xy + 1", "kind": "simplify", "mathFrom": "prompt"})
        check("standalone word run still refused (prompt path)", out.get("ok") is False and "prose" in str(out.get("error")), str(out))
        # ...but the same string from the platform's qlines is math
        out = solve({"expr": "xy + 1", "kind": "simplify", "mathFrom": "qlines"})
        check("qlines math accepted", out.get("ok") is True and out.get("answer") == "xy+1", str(out))
        # a family failure must report the generic engine, not an error
        out = solve({"expr": "x^2", "kind": "transform", "prompt": "Write g(x)."})
        check("generic fallback engine reported", out.get("ok") is True and "generic" in str(out.get("engine")), str(out))
        code, _, h2 = req("GET", "/health")
        check("server still healthy after bad input", h2.get("ok") is True, str(h2))

        # v0.7.9: the bundled brain — the solver serves /proxy/ollama* itself
        # when DELTA_LOCAL_BRAIN_URL points at an OpenAI-compatible engine.
        # A stub engine stands in for llama-server here.
        stub_port = PORT + 1
        last_file = "/tmp/dlocal-stub-last-%d.json" % PORT
        stub = subprocess.Popen(
            [sys.executable, "-c", STUB_ENGINE, str(stub_port), last_file],
            stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        try:
            for _ in range(80):
                try:
                    with urllib.request.urlopen("http://127.0.0.1:%d/health" % stub_port, timeout=2) as r:
                        if r.status == 200:
                            break
                except Exception:
                    time.sleep(0.25)
            env = dict(os.environ, DELTA_LOCAL_BRAIN_URL="http://127.0.0.1:%d" % stub_port,
                       DELTA_LOCAL_BRAIN_NAME="bundled-stub")
            bundled = subprocess.Popen(
                [sys.executable, os.path.join(HERE, "solver_server.py"), "--port", str(PORT + 2)],
                env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            try:
                for _ in range(80):
                    try:
                        with urllib.request.urlopen("http://127.0.0.1:%d/health" % (PORT + 2), timeout=2) as r:
                            if r.status == 200:
                                break
                    except Exception:
                        time.sleep(0.25)
                b = "http://127.0.0.1:%d" % (PORT + 2)

                out = req_json("POST", b + "/proxy/ollama",
                               {"model": "gemma4:e4b", "messages": [{"role": "user", "content": "hi"}],
                                "temperature": 0.2})[2]
                check("bundled: chat forwarded and answered",
                      out.get("choices", [{}])[0].get("message", {}).get("content") == "stub-ok",
                      str(out)[:200])
                stub_last = json.load(open(last_file)) if os.path.exists(last_file) else {}
                check("bundled: the model name was rewritten to the bundled one",
                      stub_last.get("model") == "bundled-stub", str(stub_last)[:200])
                check("bundled: messages passed through",
                      stub_last.get("messages") == [{"role": "user", "content": "hi"}], str(stub_last)[:200])

                models = req_json("GET", b + "/proxy/ollama/models")[2]
                check("bundled: /models lists the bundled model",
                      any(m.get("id") == "bundled-stub" for m in models.get("data", [])), str(models)[:200])

                ps = req_json("GET", b + "/proxy/ollama/ps")[2]
                check("bundled: /ps reports our model in memory",
                      bool(ps.get("models")) and ps["models"][0].get("name") == "bundled-stub", str(ps)[:200])

                un = req_json("POST", b + "/proxy/ollama/unload", {"model": "other-model"})[2]
                check("bundled: unload is a no-op that keeps our model",
                      un.get("ok") is True, str(un)[:200])

                h = req_json("GET", b + "/health")[2]
                check("bundled: solver still healthy", h.get("ok") is True, str(h))

                # reasoning models answer in reasoning_content; the pipe must
                # fold it into content (the extension reads content only)
                out = req_json("POST", b + "/proxy/ollama",
                               {"model": "gemma4:e4b", "messages": [{"role": "user", "content": "REASON please"}]})[2]
                check("bundled: reasoning_content folded into content",
                      out.get("choices", [{}])[0].get("message", {}).get("content") == "easy",
                      str(out)[:200])

                # a tool model gets math_solve advertised; the proxy executes
                # the call against the REAL exact engine and loops until the
                # model answers
                out = req_json("POST", b + "/proxy/ollama",
                               {"model": "saluki", "messages": [{"role": "user", "content": "TOOLCALL divide it"}]})[2]
                check("bundled: tool call executed against the exact engine and answered",
                      out.get("choices", [{}])[0].get("message", {}).get("content") == "3x^2-2x+8",
                      str(out)[:300])
                stub_last = json.load(open(last_file)) if os.path.exists(last_file) else {}
                check("bundled: the tool was advertised to the model",
                      any(t.get("function", {}).get("name") == "math_solve"
                          for t in stub_last.get("tools", [])), str(stub_last.get("tools"))[:200])

                # the classifier role runs with thinking off and no tools
                req_json("POST", b + "/proxy/ollama",
                         {"model": "gemma4:e2b", "deltaRole": "classifier",
                          "messages": [{"role": "user", "content": "label it"}]})
                stub_last = json.load(open(last_file)) if os.path.exists(last_file) else {}
                check("bundled: classifier role disables thinking and tools",
                      not stub_last.get("tools") and
                      stub_last.get("chat_template_kwargs", {}).get("enable_thinking") is False,
                      str(stub_last)[:300])

                # the same tool over MCP-style JSON-RPC
                mcp = req_json("POST", b + "/mcp",
                               {"jsonrpc": "2.0", "id": 1, "method": "tools/list"})[2]
                check("mcp: tools/list exposes math_solve",
                      mcp.get("result", {}).get("tools", [{}])[0].get("function", {}).get("name") == "math_solve",
                      str(mcp)[:200])
                mcp = req_json("POST", b + "/mcp",
                               {"jsonrpc": "2.0", "id": 2, "method": "tools/call",
                                "params": {"name": "math_solve",
                                           "arguments": {"expr": "x^2-5x+6=0", "kind": "equation"}}})[2]
                txt = (mcp.get("result", {}).get("content") or [{}])[0].get("text", "")
                check("mcp: tools/call solves exactly via sympy",
                      '"ok": true' in txt and ("2" in txt and "3" in txt), txt[:200])
            finally:
                bundled.terminate()
                bundled.wait(timeout=5)
        finally:
            stub.terminate()
            stub.wait(timeout=5)

        print("\n%d PASS / %d FAIL" % (PASS, FAIL))
        sys.exit(1 if FAIL else 0)
    finally:
        proc.terminate()
        proc.wait(timeout=5)


if __name__ == "__main__":
    main()

#!/usr/bin/env python3
"""delta-local solver server — the local deterministic engine (tier 2).

Loopback-only HTTP API used by the browser extension's solver pipeline:

    GET  /health   -> {"ok": true, "sympy": "<version>"}
    POST /solve    -> {"ok": true, "answer": "...", "display": "...",
                       "engine": "...", "converted": null|"...", "steps": [...]}

Everything is exact math via SymPy — no model, no network, no storage.
A problem is routed to a family engine by `kind` (complex / arithmetic /
equation / system / polynomial / simplify / auto), may be CONVERTED into
whichever representation solves exactly (e.g. evaluated numerically, then
rationalized back to the exact value), and the result is formatted into
DeltaMath's plain answer style ("-65-72i", "3/4", "2sqrt(2)", "x^2+5x+6").

CORS is permissive: the extension's content script fetches from the page
origin (deltamath.com), so the response must carry
Access-Control-Allow-Origin: * and the OPTIONS preflight must pass.

BRAIN PIPE (v0.7.9): /proxy/ollama* serves the extension's model calls. By
default they are forwarded to a loopback ollama (OLLAMA_URL). Set
DELTA_LOCAL_BRAIN_URL (an existing OpenAI-compatible server) or
DELTA_LOCAL_BRAIN_MODEL (a GGUF; this server then spawns llama-server itself
on DELTA_LOCAL_BRAIN_PORT) to bundle the inference INTO the solver and not
depend on any other inference service.

Run:
    python3 solver_server.py [--port 20130] [--host 127.0.0.1]
"""

import argparse
import json
import os
import re
import subprocess
import sys
import threading
import time
import urllib.request
import urllib.error
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

try:
    import sympy as sp
    SYMPY_VERSION = sp.__version__
except Exception as e:  # pragma: no cover — the /health surface reports this
    sp = None
    SYMPY_VERSION = "unavailable: %s" % e

MAX_EXPR = 500
MAX_BODY = 100000
SOLVE_TIMEOUT = 10  # seconds

# the brain relay target: ollama on loopback. Ollama 403s browser-origin
# requests (content script or chrome-extension://), so the solver proxies
# server-side where no Origin header exists. Server-to-server, loopback only.
OLLAMA_URL = os.environ.get("OLLAMA_URL", "http://127.0.0.1:11434").rstrip("/")
BRAIN_TIMEOUT = 300  # thinking models take their time

# --------------------------------------------------------------------------
# v0.7.9: the BUNDLED brain — inference inside this server, no ollama.
#
# The solver can own the model itself, so the extension's brain does not
# depend on a separate inference stack (the ollama systemd service). Three
# ways to point it at a model, first match wins:
#   DELTA_LOCAL_BRAIN_URL    an already-running OpenAI-compatible server
#                           (e.g. a llama-server someone started by hand)
#   DELTA_LOCAL_BRAIN_MODEL  a GGUF file; the solver spawns llama-server on
#                           DELTA_LOCAL_BRAIN_PORT (default 20131) itself
#   (neither)               forward to OLLAMA_URL exactly as before
# DELTA_LOCAL_LLAMA_SERVER   the llama-server binary (default: on PATH)
# DELTA_LOCAL_BRAIN_NAME     the model name the API reports (default: the
#                           GGUF basename without extension)
# DELTA_LOCAL_BRAIN_CTX / _THREADS / _GPU_LAYERS   child tuning
# --------------------------------------------------------------------------
BRAIN_URL = os.environ.get("DELTA_LOCAL_BRAIN_URL", "").rstrip("/")
BRAIN_MODEL_FILE = os.environ.get("DELTA_LOCAL_BRAIN_MODEL", "")
BRAIN_PORT = int(os.environ.get("DELTA_LOCAL_BRAIN_PORT", "20131"))
BRAIN_CTX = int(os.environ.get("DELTA_LOCAL_BRAIN_CTX", "8192"))
BRAIN_THREADS = int(os.environ.get("DELTA_LOCAL_BRAIN_THREADS", "0"))
BRAIN_GPU_LAYERS = int(os.environ.get("DELTA_LOCAL_BRAIN_GPU_LAYERS", "999"))
LLAMA_SERVER = os.environ.get("DELTA_LOCAL_LLAMA_SERVER", "llama-server")
BRAIN_NAME = os.environ.get(
    "DELTA_LOCAL_BRAIN_NAME",
    os.path.splitext(os.path.basename(BRAIN_MODEL_FILE))[0] if BRAIN_MODEL_FILE else "bundled")


def brain_backend():
    """Which brain this server serves: a bundled engine, or the ollama relay."""
    if BRAIN_URL or BRAIN_MODEL_FILE:
        return "bundled"
    return "ollama"


class BundledBrain:
    """Owns a llama-server child process (or an external brain URL) and
    answers the same /proxy/ollama* surface the extension already speaks.
    The child is spawned lazily on the first brain request and is ours alone:
    it is never unloaded while we need it, and it dies with this process."""

    def __init__(self):
        self.proc = None
        self.spawn_attempts = 0
        self.adopted = False
        self.lock = threading.Lock()

    def base_url(self):
        if BRAIN_URL:
            return BRAIN_URL
        return "http://127.0.0.1:%d" % BRAIN_PORT

    def alive(self):
        if BRAIN_URL:
            return True                      # external server: not ours to manage
        return self.adopted or (self.proc is not None and self.proc.poll() is None)

    def _port_serving(self):
        """Does something answer /health on the brain port right now?"""
        try:
            with urllib.request.urlopen(self.base_url() + "/health", timeout=2) as r:
                return r.status == 200
        except Exception:
            return False

    def ensure(self):
        """Make sure a child llama-server is running. Returns the base URL,
        or None if the bundled engine could not be started."""
        if BRAIN_URL:
            return BRAIN_URL
        with self.lock:
            if self.adopted:
                if self._port_serving():
                    return self.base_url()
                self.adopted = False         # the adopted engine went away
            if self.alive():
                return self.base_url()
            # v0.7.11: adopt an engine that is ALREADY on the brain port. The
            # child is spawned with start_new_session, so it can outlive this
            # process (a nix switch, a crash, a manual restart): the next
            # solver would otherwise lose the port race and stay brainless
            # until a reboot. An engine already answering on our configured
            # loopback port IS the bundled brain — own it, don't fight it.
            if BRAIN_MODEL_FILE and self._port_serving():
                self.adopted = True
                return self.base_url()
            if self.spawn_attempts >= 3:
                return None
            if not BRAIN_MODEL_FILE or not os.path.isfile(BRAIN_MODEL_FILE):
                return None
            self.spawn_attempts += 1
            cmd = [
                LLAMA_SERVER,
                "--model", BRAIN_MODEL_FILE,
                "--host", "127.0.0.1",
                "--port", str(BRAIN_PORT),
                "--ctx-size", str(BRAIN_CTX),
                "--threads", str(BRAIN_THREADS) if BRAIN_THREADS > 0 else str(max(1, (os.cpu_count() or 4) - 2)),
                "--n-gpu-layers", str(BRAIN_GPU_LAYERS),
                "--no-webui",
            ]
            try:
                self.proc = subprocess.Popen(
                    cmd, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                    stdin=subprocess.DEVNULL, start_new_session=True)
            except Exception:
                self.proc = None
                return None
            # wait for the child to answer /health (model load can take a while)
            deadline = time.time() + 240
            while time.time() < deadline:
                if self.proc.poll() is not None:
                    return None
                try:
                    with urllib.request.urlopen(self.base_url() + "/health", timeout=3) as r:
                        if r.status == 200:
                            return self.base_url()
                except Exception:
                    pass
                time.sleep(1.0)
            return None

    def stop(self):
        with self.lock:
            if self.proc and self.proc.poll() is None:
                try:
                    self.proc.terminate()
                except Exception:
                    pass


BRAIN = BundledBrain()

# --------------------------------------------------------------------------
# v0.7.9: the math TOOL — the brain can call the exact engine instead of
# guessing. Tool models (saluki and friends) get this advertised; the proxy
# executes the calls itself, against do_solve() in this very process, so a
# tool call returns the EXACT answer, never a model's arithmetic.
#   DELTA_LOCAL_BRAIN_TOOLS=0      do not advertise tools
#   DELTA_LOCAL_BRAIN_TOOL_ROUNDS  tool-call rounds per request (default 4)
# The same tool is also exposed as an MCP-style JSON-RPC endpoint at /mcp
# (tools/list, tools/call), so any MCP client can use the exact engine.
# --------------------------------------------------------------------------
BRAIN_TOOLS = os.environ.get("DELTA_LOCAL_BRAIN_TOOLS", "1") not in ("0", "false", "no")
BRAIN_TOOL_ROUNDS = int(os.environ.get("DELTA_LOCAL_BRAIN_TOOL_ROUNDS", "4"))

MATH_TOOL = {
    "type": "function",
    "function": {
        "name": "math_solve",
        "description": (
            "Solve or evaluate a math expression EXACTLY with SymPy (fractions, "
            "radicals, complex numbers, equations, systems, polynomial division, "
            "factoring). ALWAYS call this for any computation instead of doing "
            "arithmetic yourself. Use ^ for powers, plain ASCII operators."),
        "parameters": {
            "type": "object",
            "properties": {
                "expr": {"type": "string",
                         "description": "the expression/equation, e.g. \"3x^2-2x+8\", \"x^2-5x+6=0\", \"(3x^3-8x^2+12x-16)/(x-2)\", \"(3+2i)(3-2i)\""},
                "kind": {"type": "string", "default": "auto",
                         "description": "auto | arithmetic | equation | system | division | factor | simplify | polynomial | complex | squareconstant | quadprops | binomial | percent | completesquare | transform | endbehavior | regression | magicnumber | coordinate_plane | remainder | factorcheck | funcarithmetic | growthdecay | inversefunc"},
                # v0.7.12: several engine families route on the SENTENCE, not
                # just the expression (completesquare -> vertex form / vertex /
                # axis / intermediate; division -> quotient vs remainder;
                # quadprops -> which property is asked). Without the prompt a
                # tool call can pick the right family but the wrong output.
                "prompt": {"type": "string",
                           "description": "the platform's own sentence for the problem, verbatim, when the question is worded (e.g. \"What is the axis of symmetry?\"). Pass it whenever the problem is phrased in words."},
                "mathFrom": {"type": "string", "default": "qlines",
                             "description": "where the expression came from: qlines | inline | prompt"},
                "choices": {"type": "array", "items": {"type": "string"},
                            "description": "multiple-choice option texts, for factor-theorem questions"},
            },
            "required": ["expr"],
        },
    },
}


def math_tool_call(arguments):
    """Execute one math_solve tool call against the exact engine."""
    try:
        args = json.loads(arguments) if isinstance(arguments, str) else (arguments or {})
    except Exception:
        return json.dumps({"ok": False, "error": "bad tool arguments"})
    expr = str(args.get("expr") or "")
    kind = str(args.get("kind") or "auto")
    if not expr:
        return json.dumps({"ok": False, "error": "empty expr"})
    try:
        out = do_solve({
            "expr": expr,
            "kind": kind,
            "mathFrom": str(args.get("mathFrom") or "qlines"),
            "prompt": str(args.get("prompt") or ""),
            "choices": args.get("choices") if isinstance(args.get("choices"), list) else [],
        })
        return json.dumps({"ok": True, "answer": out.get("answer"),
                           "display": out.get("display"), "engine": out.get("engine")})
    except Exception as e:
        return json.dumps({"ok": False, "error": str(e)})


def brain_chat_with_tools(base, payload):
    """POST the payload to the bundled engine, executing any tool calls it
    makes (against this server's exact engine) and looping until it answers.
    Returns the final response JSON.

    Per-role mode (v0.7.9): the extension tags each request with deltaRole.
    The classifier role wants a short direct label, so it runs with thinking
    disabled and no tools; the reasoner role keeps the model's native mode
    (tool models parse tool calls correctly there) and gets math_solve."""
    url = base + "/v1/chat/completions"
    messages = list(payload.get("messages") or [])
    role = str(payload.get("deltaRole") or "reasoner")
    want_tools = BRAIN_TOOLS and role != "classifier"
    no_thinking = role == "classifier"
    for _ in range(max(1, BRAIN_TOOL_ROUNDS)):
        body = dict(payload)
        body["messages"] = messages
        body["model"] = BRAIN_NAME
        if want_tools:
            body["tools"] = [MATH_TOOL]
            body["tool_choice"] = "auto"
        else:
            body.pop("tools", None)
            body.pop("tool_choice", None)
        if no_thinking:
            body["chat_template_kwargs"] = {"enable_thinking": False}
        req = urllib.request.Request(url, data=json.dumps(body).encode(), method="POST")
        req.add_header("Content-Type", "application/json")
        with urllib.request.urlopen(req, timeout=BRAIN_TIMEOUT) as r:
            out = json.loads(r.read().decode())
        msg = (out.get("choices") or [{}])[0].get("message") or {}
        calls = msg.get("tool_calls") or []
        if not calls:
            return out
        # answer every tool call, then let the model continue
        messages = messages + [{
            "role": "assistant",
            "content": msg.get("content") or "",
            "tool_calls": calls,
        }]
        for c in calls:
            fn = (c.get("function") or {})
            messages.append({
                "role": "tool",
                "tool_call_id": c.get("id") or fn.get("name") or "call",
                "name": fn.get("name") or "math_solve",
                "content": math_tool_call(fn.get("arguments") or "{}"),
            })
    return out

KNOWN_FUNCS = ("sqrt", "root", "cbrt", "log", "ln", "exp", "abs",
               "sin", "cos", "tan", "asin", "acos", "atan",
               "sec", "csc", "cot")


class SolveError(Exception):
    pass


class Timeout(Exception):
    pass


# --------------------------------------------------------------------------
# preparation: plain/LaTeX-ish input -> something sympify understands
# --------------------------------------------------------------------------

def prep(expr, kind, math_from="prompt"):
    e = str(expr or "").strip()
    if not e:
        raise SolveError("empty expression")
    if len(e) > MAX_EXPR:
        raise SolveError("expression too long")
    if "\x00" in e:
        raise SolveError("bad input")

    # tokens the client normalizes: ^ for powers, unicode minus
    e = e.replace("−", "-").replace("^", "**")

    # percent phrasing: "50 percent of 80" -> (50/100)*80, "x percent" -> x/100
    e = re.sub(r"(\S+)\s+percent\s+of\s+(\S+)", r"(\1/100)*\2", e)
    e = re.sub(r"(\S+)\s+percent", r"(\1/100)", e)

    # prose guard: DeltaMath unknowns are single letters; a multi-letter word
    # means the extraction picked up English, and multiplying it into symbols
    # would fabricate an answer. Two exceptions:
    #   - a letter run GLUED to a math token is a multivariable monomial:
    #     "4xyz^3" is 4*x*y*z^3, not the word "xyz". A word stands alone
    #     ("find the area") - surrounded by spaces or string boundaries.
    #   - structured math (the platform's own qlines / inline LaTeX, flagged
    #     by the client as mathFrom) skips the guard entirely: it is math by
    #     construction, and this guard exists only to catch mined prose.
    # The magic-number family is prose by design, so it rides through - and
    # so does the coordinate plane, whose question IS a sentence.
    if kind not in ("magicnumber", "coordinate_plane") and math_from not in ("qlines", "inline"):
        stripped = e
        for f in KNOWN_FUNCS:
            stripped = re.sub(r"\b%s\b" % f, "", stripped)
        stripped = re.sub(r"\b(pi|theta|phi|I|E|e)\b", "", stripped)
        for m in re.finditer(r"[A-Za-z]+", stripped):
            s, t = m.start(), m.end()
            before = stripped[s - 1] if s > 0 else " "
            after = stripped[t] if t < len(stripped) else " "
            glued = (before.isdigit() or before in "+-*/^(),") or \
                    (after.isdigit() or after in "+-*/^(),")
            if not glued and len(m.group(0)) >= 2:
                raise SolveError("prose in expression")

    # implicit multiplication next to parentheses: ")(", "2(", "x(" (but keep
    # function calls like sqrt( and coefficients like 3sqrt( — the parser's
    # implicit multiplication handles the coefficient part)
    func_tail = re.compile(r"(?:^|[^A-Za-z])(?:%s)$" % "|".join(KNOWN_FUNCS))

    def paren_mul(match):
        before = match.group(1)
        if func_tail.search(before):
            return match.group(0)
        return before + "*("
    e = re.sub(r"([A-Za-z0-9_)]+\s*)\(", paren_mul, e)
    e = e.replace(")(", ")*(")

    # complex numbers: standalone `i` is the imaginary unit
    if kind in ("complex", "auto") or re.search(r"\d\s*[+-]\s*\d*i\b", e) or re.search(r"(?:^|[^A-Za-z0-9_.])i(?:$|[^A-Za-z0-9_])", e):
        e = re.sub(r"(\d)\s*i\b", r"\1*I", e)              # 9i -> 9*I
        e = re.sub(r"(?<![A-Za-z0-9_.])i(?![A-Za-z0-9_])", "I", e)

    return e


def sympify_safe(e):
    try:
        from sympy.parsing.sympy_parser import (
            parse_expr, standard_transformations,
            implicit_multiplication_application, convert_xor)
        tfs = standard_transformations + (implicit_multiplication_application, convert_xor)
        return parse_expr(e, transformations=tfs, evaluate=True)
    except Exception as ex:
        raise SolveError("cannot parse: %s" % ex)


# --------------------------------------------------------------------------
# formatting: sympy value -> DeltaMath plain answer style
# --------------------------------------------------------------------------

def rat_str(v):
    """Exact number -> "a/b" string; Floats are rationalized (their decimal
    form is exact for our purposes); irrational/unknown shapes -> None."""
    if isinstance(v, sp.Float):
        v = sp.nsimplify(v, rational=True)
    if isinstance(v, sp.Rational):
        if v.q == 1:
            return str(v.p)
        return "%d/%d" % (v.p, v.q)
    if v.is_rational and v.is_number:
        r = sp.Rational(v)
        if r.q == 1:
            return str(r.p)
        return "%d/%d" % (r.p, r.q)
    return None


def fmt_number(v, complex_ok=True):
    if complex_ok and v.is_real is False:
        re_, im_ = sp.re(v), sp.im(v)
        re_s, im_s = rat_str(re_), rat_str(im_)
        if re_s is None or im_s is None:
            return None
        if re_s == "0":
            return "%si" % im_s
        if im_s == "0":
            return re_s
        if im_s.startswith("-"):
            return "%s-%si" % (re_s, im_s[1:])
        return "%s+%si" % (re_s, im_s)
    return rat_str(v)


def fmt_symbolic(v, complex_ctx):
    """Symbolic exact value -> plain platform-ish string."""
    s = sp.sstr(v)
    s = s.replace("**", "^")
    if complex_ctx:
        s = s.replace("I", "i")
    # platform style: no explicit multiplication dot
    s = re.sub(r"\*", "", s)
    s = s.replace(" ", "")
    return s


def fmt_val(v, complex_ctx=False):
    if v is None:
        raise SolveError("no value")
    if not v.is_number:
        return fmt_symbolic(v, complex_ctx)
    n = fmt_number(v)
    if n is not None:
        return n
    return fmt_symbolic(v, complex_ctx)


# --------------------------------------------------------------------------
# engines
# --------------------------------------------------------------------------

def split_equations(e):
    """'3x-4=20' / 'x+y=5, x-y=1' -> [Eq, Eq]"""
    parts = [p.strip() for p in e.split(",") if p.strip()]
    eqs = []
    for p in parts:
        if not re.search(r"(?<![<>!=])=(?!=)", p):
            raise SolveError("not an equation: %s" % p)
        lhs, rhs = re.split(r"(?<![<>!=])=(?!=)", p, maxsplit=1)
        eqs.append(sp.Eq(sympify_safe(lhs), sympify_safe(rhs)))
    return eqs


def solve_equations(eqs, kind):
    syms = set()
    for eq in eqs:
        syms |= eq.free_symbols
    if not syms:
        raise SolveError("no unknowns")
    ordered = sorted(syms, key=str)
    sol = sp.solve(eqs, ordered, dict=True)
    if isinstance(sol, dict):
        sol_dicts = [sol]
    elif isinstance(sol, list):
        sol_dicts = []
        for s in sol:
            if isinstance(s, dict):
                sol_dicts.append(s)
            elif len(ordered) == 1:
                sol_dicts.append({ordered[0]: s})
            else:
                sol_dicts.append(dict(zip(ordered, s)))
    else:
        raise SolveError("unsolvable shape")
    if not sol_dicts:
        raise SolveError("no solution")
    out = []
    complex_ctx = kind == "complex"
    for d in sol_dicts[:4]:
        vals = []
        for s in ordered:
            v = d.get(s, None)
            if v is None:
                continue
            vals.append(fmt_val(sp.simplify(v), complex_ctx))
        out.append(", ".join(vals) if vals else "")
    out = [o for o in out if o]
    if not out:
        raise SolveError("empty solutions")
    return out


def solve_inequality(e):
    lhs, rhs = re.split(r"(?<![<>!=])=(?!=)", e, maxsplit=1)
    rel = None
    for op in ("<=", ">=", "<", ">"):
        if op in lhs:
            a, b = lhs.split(op, 1)
            rel = (op, sympify_safe(a.strip()), sympify_safe(b.strip()))
            break
    if rel is None:
        rel = ("<=", sympify_safe(lhs), sympify_safe(rhs))
    op, a, b = rel
    syms = sorted(a.free_symbols | b.free_symbols, key=str)
    if not syms:
        raise SolveError("no unknowns")
    from sympy.solvers.inequalities import solve_univariate_inequality
    sol = solve_univariate_inequality(_mk_rel(op, a, b), syms[0], relational=False)
    s = sp.sstr(sol).replace("**", "^").replace("*", "").replace(" ", "")
    return [s]


def _mk_rel(op, a, b):
    return {"<": sp.Lt(a, b), "<=": sp.Le(a, b), ">": sp.Gt(a, b), ">=": sp.Ge(a, b)}[op]


def classify_system(e, kind):
    """'How many solutions does the system have?' -> One / None / Infinitely
    Many (kind solution_count), or Consistent / Inconsistent (kind
    consistency). Linear systems via linsolve: EmptySet = none, parametric
    tuple = infinitely many, otherwise one."""
    eqs = split_equations(e)
    syms = set()
    for eq in eqs:
        syms |= eq.free_symbols
    if not syms:
        raise SolveError("no unknowns")
    ordered = sorted(syms, key=str)

    def answer(none, one, many):
        if none:
            return [none]
        if any(isinstance(v, sp.Symbol) or v.free_symbols for v in sol_tuple):
            return [many]
        return [one]

    try:
        from sympy.solvers.solveset import linsolve
        sol = linsolve(eqs, *ordered)
        if sol is None or sol == sp.EmptySet or len(sol) == 0:
            if kind == "consistency":
                return ["Inconsistent"]
            return ["No Solution"]
        sol_tuple = list(sol)[0]
        if kind == "consistency":
            return answer(False, "Consistent", "Consistent")
        return answer(False, "One Solution", "Infinitely Many Solutions")
    except SolveError:
        raise
    except Exception:
        # nonlinear or otherwise: fall back to solve()
        sol = sp.solve(eqs, ordered, dict=True)
        if not sol:
            if kind == "consistency":
                return ["Inconsistent"]
            return ["No Solution"]
        d = sol[0]
        if any(v.free_symbols for v in d.values()):
            if kind == "consistency":
                return ["Consistent"]
            return ["Infinitely Many Solutions"]
        if kind == "consistency":
            return ["Consistent"]
        return ["One Solution"]


def simplify_value(e, kind):
    complex_ctx = kind == "complex"
    v = sympify_safe(e)
    if kind == "polynomial":
        v = sp.expand(v)
    elif kind == "complex":
        v = sp.expand(v)
        v = sp.simplify(v)
    elif kind == "auto":
        v = sp.simplify(v)
    else:
        v = sp.simplify(v)
    return fmt_val(v, complex_ctx)


# --------------------------------------------------------------------------
# v0.6 engines: the Algebra 2 family (grounded in the actual assignment
# skillcodes: completeTheSquare*, vertexForm, quadraticFormula, synthetic/
# long division, remainder/factor theorem, factoringByGrouping, gcf,
# binomial/Pascal, endBehavior, transformations, regression, magic number)
# --------------------------------------------------------------------------

def _poly_from(e):
    """expression or 'y=expr' -> (lhs_symbol_or_None, expr)"""
    if re.search(r"(?<![<>!=])=(?!=)", e):
        lhs, rhs = re.split(r"(?<![<>!=])=(?!=)", e, maxsplit=1)
        lhs = lhs.strip().rstrip("y").strip()
        return lhs or None, sympify_safe(rhs.strip())
    return None, sympify_safe(e)


def _quad_coefficients(v, x):
    v = sp.expand(v)
    poly = sp.Poly(v, x)
    return poly


def engine_complete_square(e, prompt, mode):
    """complete-the-square family. mode: 'vertexform' outputs a(x-h)^2+k;
    'vertex' outputs (h,k); 'axis' outputs x=h; 'intermediate' outputs the
    (x+a)^2=b step after normalizing both sides by a (the textbook method);
    'solve' outputs the two roots of the equation (the Part2 question)."""
    # equation input "-5x^2-40x = -320": work on lhs-rhs as one polynomial.
    # "y = x^2-4x+3" is a DEFINITION: the polynomial is the rhs alone.
    if re.search(r"(?<![<>!=])=(?!=)", e):
        lhs, rhs = re.split(r"(?<![<>!=])=(?!=)", e, maxsplit=1)
        L = sympify_safe(lhs.strip())
        R = sympify_safe(rhs.strip())
        if isinstance(L, sp.Symbol):
            v = sp.expand(R)
            syms = sorted(v.free_symbols, key=str)
            if not syms:
                raise SolveError("no unknowns")
            x = syms[0]
            poly = sp.Poly(v, x)
            equation = None
        else:
            syms = sorted((L - R).free_symbols, key=str)
            if not syms:
                raise SolveError("no unknowns")
            x = syms[0]
            poly = sp.Poly(sp.expand(L - R), x)
            equation = (L, R)
    else:
        v = sympify_safe(e)
        syms = sorted(v.free_symbols, key=str)
        if not syms:
            raise SolveError("no unknowns")
        x = syms[0]
        poly = sp.Poly(sp.expand(v), x)
        equation = None
    if sp.degree(poly) != 2:
        raise SolveError("not a quadratic")
    a = sp.Rational(poly.coeff_monomial(x**2))
    b = sp.Rational(poly.coeff_monomial(x))
    c = sp.Rational(poly.coeff_monomial(1))
    h = -b / (2 * a)
    k = c - (b * b) / (4 * a)

    def fmt_pair(v):
        return fmt_val(v)

    if mode == "vertex":
        return ["(%s,%s)" % (fmt_pair(h), fmt_pair(k))]
    if mode == "axis":
        return ["x=" + fmt_pair(h)]
    if mode == "intermediate" and equation is not None:
        # divide both sides by a, then complete the square:
        # x^2 + (b/a)x = -c/a  ->  (x + b/(2a))^2 = -c/a + (b/(2a))^2
        h2 = b / (2 * a)
        k2 = -c / a + h2**2
        inner = ("x+" + fmt_val(h2)) if h2 > 0 else (("x-" + fmt_val(-h2)) if h2 < 0 else "x")
        return ["(%s)^2=%s" % (inner, fmt_val(k2))]
    if mode == "solve":
        # Part2 asks for every x that satisfies the equation, not the
        # completed-square form. The platform takes the roots comma-separated
        # in ascending order ("2, 6"), and releases them as separate values.
        disc = b * b - 4 * a * c
        if disc == 0:
            return [fmt_val(-b / (2 * a))]
        sq = sp.sqrt(disc)
        h = -b / (2 * a)
        pos = sq / (2 * abs(a))
        if sq.is_rational:
            roots = [(h + pos, fmt_val(h + pos)), (h - pos, fmt_val(h - pos))]
        else:
            # Irrational/complex roots: sympy prints "-sqrt(11)-3"; the
            # platform writes "-3-sqrt(11)". Keep the rational part first.
            hs, ps = fmt_val(h, True), fmt_val(pos, True)
            if h == 0:
                roots = [(pos, ps), (-pos, "-" + ps)]
            else:
                roots = [(h + pos, hs + "+" + ps), (h - pos, hs + "-" + ps)]

        def root_key(rp):
            n = sp.N(rp[0], 20)
            return (float(sp.re(n)), float(sp.im(n)))
        roots.sort(key=root_key)
        return [s for _, s in roots]
    inner = "x-" + fmt_val(h) if h > 0 else ("x+" + fmt_val(-h) if h < 0 else "x")
    tail = ("+" + fmt_val(k)) if k > 0 else (("-" + fmt_val(-k)) if k < 0 else "")
    if a == 1:
        return ["(%s)^2%s" % (inner, tail)]
    lead = fmt_val(a) if a > 0 else "-" + fmt_val(-a)
    return ["%s(%s)^2%s" % (lead, inner, tail)]


def _fmt_decimal(v):
    """Exact rational with a terminating decimal -> plain decimal string
    ("72.25"). The platform's own answer for this family is a decimal, so
    the exact fraction would be marked wrong."""
    r = sp.Rational(v)
    if r.q == 1:
        return str(r.p)
    rest = r.q
    twos = 0
    while rest % 2 == 0:
        rest //= 2
        twos += 1
    fives = 0
    while rest % 5 == 0:
        rest //= 5
        fives += 1
    if rest != 1:
        return None
    digits = max(twos, fives)
    scaled = r.p * (10 ** digits) // r.q
    sign = "-" if scaled < 0 else ""
    s = str(abs(scaled)).rjust(digits + 1, "0")
    if digits:
        s = s[:-digits] + "." + s[-digits:]
        s = s.rstrip("0").rstrip(".")
    return sign + s


def engine_square_constant(e):
    """'which number would have to be added to complete the square' ->
    (b/(2a))^2, the constant that completes the square."""
    if re.search(r"(?<![<>!=])=(?!=)", e):
        lhs, rhs = re.split(r"(?<![<>!=])=(?!=)", e, maxsplit=1)
        L = sympify_safe(lhs.strip())
        R = sympify_safe(rhs.strip())
        if isinstance(L, sp.Symbol):
            v = sp.expand(R)
        else:
            v = sp.expand(L - R)
    else:
        v = sympify_safe(e)
    syms = sorted(v.free_symbols, key=str)
    if not syms:
        raise SolveError("no unknowns")
    x = syms[0]
    poly = sp.Poly(v, x)
    if sp.degree(poly) != 2:
        raise SolveError("not a quadratic")
    a = sp.Rational(poly.coeff_monomial(x ** 2))
    b = sp.Rational(poly.coeff_monomial(x))
    c = (b / (2 * a)) ** 2
    out = _fmt_decimal(c)
    return [out if out is not None else fmt_val(c)]


def engine_quadratic_props(e, prompt):
    """which property is asked decides the answer: vertex, axis, a/b/c,
    max/min value, discriminant, roots (exact radical form)."""
    low = str(prompt or "").lower()
    _, v = _poly_from(e)
    syms = sorted(v.free_symbols, key=str)
    x = syms[0]
    poly = sp.Poly(sp.expand(v), x)
    a = sp.Rational(poly.coeff_monomial(x**2))
    b = sp.Rational(poly.coeff_monomial(x))
    c = sp.Rational(poly.coeff_monomial(1))
    h = -b / (2 * a)
    k = c - (b * b) / (4 * a)
    if re.search(r"\bvertex\b", low):
        return ["(%s,%s)" % (fmt_val(h), fmt_val(k))]
    if re.search(r"axis of symmetry|equation of the axis", low):
        return ["x=" + fmt_val(h)]
    if re.search(r"maximum|minimum value|max|min\b", low):
        return [fmt_val(k)]
    if re.search(r"discriminant", low):
        return [fmt_val(b**2 - 4 * a * c)]
    if re.search(r"value of [abc]|\bcoefficient\b", low):
        for coef, val in (("a", a), ("b", b), ("c", c)):
            if re.search(r"value of %s\b|coefficient %s\b" % (coef, coef), low):
                return [fmt_val(val)]
        return [fmt_val(a)]
    # default: roots in exact form
    roots = sp.solve(sp.Eq(v, 0), x)
    return [fmt_val(sp.simplify(r), True) for r in roots]


# --------------------------------------------------------------------------
# theorem questions ("If f(x)=..., what is the remainder when ... divided by
# x-a?") are stated in prose, not as the "(A)/(B)" shape the division engine
# needs. The client's line builder cannot split them reliably (both halves of
# "f(x)=P ... divided by x-a" are references to the same function), so read
# the dividend and the divisor out of the sentence itself. Exact, never a
# guess: if either half does not parse as a univariate polynomial, this
# declines and the normal cascade runs.
# --------------------------------------------------------------------------
_HTML_TAG = re.compile(r"</?[A-Za-z][^>]*>")


def plain_math(s):
    """LaTeX/HTML prompt -> plain math text (enough for f(x)=P and x-a)."""
    s = _HTML_TAG.sub("", str(s or ""))
    s = s.replace("\u2212", "-").replace("\u00a0", " ").replace("\u2009", " ")
    s = re.sub(r"\\[()\[\]]", " ", s)
    s = s.replace("\\cdot", "*").replace("\\times", "*").replace("\\div", "/")
    s = s.replace("\\!", "").replace("\\,", " ").replace("\\;", " ")
    for _ in range(6):
        new = re.sub(r"\\frac\s*\{([^{}]*)\}\s*\{([^{}]*)\}", r"((\1)/(\2))", s)
        if new == s:
            break
        s = new
    s = re.sub(r"\\sqrt\s*\{([^{}]*)\}", r"sqrt(\1)", s)
    s = s.replace("\\left", "").replace("\\right", "")
    s = re.sub(r"\^\s*\{([^{}]*)\}", r"^(\1)", s)
    s = re.sub(r"\{([^{}]*)\}", r"(\1)", s)
    s = s.replace("\\", "")
    return re.sub(r"\s+", " ", s).strip()


def _fn_poly(text):
    """`f(x)=<polynomial>` -> sympy expression (univariate), else None."""
    m = re.search(r"f\s*\(\s*x\s*\)\s*=\s*([0-9A-Za-z^()+\-*/.\s]+)", text)
    if not m:
        return None
    body = re.split(r"\s+(?:then|which|what|is|and|when|where|for)\b", m.group(1))[0].strip()
    body = re.sub(r"[\s,;.]+$", "", body)
    if not body:
        return None
    try:
        v = sympify_safe(body.replace("^", "**"))
    except SolveError:
        return None
    if not v.free_symbols:
        return None
    return v


def _divisor_poly(text, x):
    """`divided by <linear>` -> sympy expression, else None."""
    m = re.search(
        r"divid\w*\s+by\s+([0-9A-Za-z^()+\-*/.\s]+?)"
        r"(?=\s*(?:\?|\.|,|;|$|\bif\b|\bthen\b|\bwhat\b|\bwhich\b))",
        text, re.I)
    if not m:
        return None
    try:
        d = sympify_safe(m.group(1).strip().replace("^", "**"))
    except SolveError:
        return None
    if d.free_symbols != {x} or sp.degree(d, x) != 1:
        return None
    return d


def engine_theorem(prompt, choices):
    """Exact remainder-theorem / factor-theorem answers read from the prompt.

    Returns [answer] (a string) or None. Never guesses: declines unless the
    dividend AND every candidate divisor parse exactly.
    """
    text = plain_math(prompt)
    low = text.lower()
    if "factor" not in low and "remainder" not in low:
        return None
    poly = _fn_poly(text)
    if poly is None:
        return None
    x = sorted(poly.free_symbols, key=str)[0]
    if sp.degree(poly, x) is None:
        return None

    # ---- remainder theorem: evaluate the dividend at the divisor's root ----
    if "remainder" in low and "quotient" not in low \
            and "in the form" not in low and "q(x)" not in low:
        d = _divisor_poly(text, x)
        if d is None:
            return None
        roots = sp.solve(d, x)
        if len(roots) != 1:
            return None
        try:
            rem = sp.expand(poly.subs(x, roots[0]))
        except Exception:
            return None
        if rem.free_symbols:
            return None
        return [fmt_val(rem)]

    # ---- factor theorem: test each candidate exactly ----------------------
    if "factor" in low:
        mc = []
        for c in (choices or []):
            c = _HTML_TAG.sub("", str(c)).strip()
            # "Yes"/"No" choices describe the verdict, not a divisor; the
            # divisor then has to come from the sentence ("Is x-3 a factor?").
            if c and re.search(r"[0-9x]", c):
                mc.append(c)
        cands = list(mc)
        if not cands:
            # "Is x-3 a factor of ...?" — the sentence names the divisor.
            m = re.search(r"\bis\s+\(?\s*([0-9x^+\-*/.\s]+?)\s*\)?\s+a\s+factor\b", text, re.I)
            if m:
                cands = [m.group(1).strip()]
        if not cands:
            cands = [c for c in re.findall(r"\(\s*([0-9x^+\-*/.\s]*x[0-9x^+\-*/.\s]*)\s*\)", text)
                     if c.strip() != "x"]      # "(f(x)" is a reference, not a divisor
        if not cands:
            return None
        negated = bool(re.search(r"\bnot\b", low))
        factors, nonfactors = [], []
        for c in cands:
            try:
                d = sympify_safe(plain_math(c).replace("^", "**"))
            except SolveError:
                continue
            if d.free_symbols != {x} or sp.degree(d, x) != 1:
                continue
            try:
                is_factor = sp.rem(sp.expand(poly), sp.expand(d), x) == 0
            except Exception:
                continue
            (factors if is_factor else nonfactors).append(c)
        pick = nonfactors if negated else factors
        if mc:
            if len(pick) == 1:
                return [pick[0]]
            return None
        # free response: the question is a yes/no "is (x-a) a factor?"
        if re.search(r"\bis\b", low) and "which" not in low and len(cands) == 1:
            if len(factors) == 1:
                return ["Yes"]
            if len(nonfactors) == 1:
                return ["No"]
    return None


def engine_division(e, prompt):
    """polynomial division / synthetic / remainder theorem. The client sends
    '(A) / (B)'. The prompt decides: quotient, remainder, or the combined
    q(x)+r(x)/b(x) form."""
    low = str(prompt or "").lower()
    parts = re.split(r"\s*/\s*", e, maxsplit=1) if "/" in e and "(" not in e[:e.index("/")] else None
    if parts is None:
        # split on the top-level division between the grouped halves
        depth = 0
        idx = -1
        i = 0
        while i < len(e):
            if e[i] == "(":
                depth += 1
            elif e[i] == ")":
                depth -= 1
            elif e[i] == "/" and depth == 0:
                idx = i
                break
            i += 1
        if idx == -1:
            raise SolveError("no division found")
        A = sympify_safe(e[:idx].strip())
        B = sympify_safe(e[idx + 1:].strip())
    else:
        A = sympify_safe(parts[0].strip())
        B = sympify_safe(parts[1].strip())
    q, r = sp.div(sp.expand(A), sp.expand(B))
    q_s, r_s, b_s = fmt_val(sp.expand(q)), fmt_val(sp.expand(r)), fmt_val(sp.expand(B))
    r_zero = sp.expand(r) == 0

    # "express the result in the form q(x)+r(x)/b(x)" (synthetic division
    # level 2 and friends): one box, the combined form - or just the
    # quotient when the division is exact. This must be checked BEFORE the
    # bare-remainder wording: that phrasing also contains the word
    # "remainder", and used to swallow the whole answer down to "0".
    if re.search(r"in the form", low) or re.search(r"q\(x\)", low):
        if r_zero:
            return [q_s]
        return ["%s+%s/(%s)" % (q_s, r_s, b_s)]
    # remainder only ("what is the remainder when ... divided by ...")
    if re.search(r"remainder", low) and not re.search(r"quotient", low):
        return [r_s]
    if re.search(r"quotient", low) and not re.search(r"remainder", low):
        return [q_s]
    # remainder theorem phrasing: "P(k)" — evaluate the dividend at the root
    root = sp.solve(B, *sorted(B.free_symbols, key=str))
    if re.search(r"remainder when .* divided", low) and root:
        try:
            return [fmt_val(A.subs(sorted(B.free_symbols, key=str)[0], root[0]))]
        except Exception:
            pass
    return [q_s, r_s]


_FN_DEF = re.compile(r"\b([a-z])\s*\(\s*x\s*\)\s*=\s*(.+)$", re.I)


def _function_defs(text):
    """`f(x)=...` / `g(x)=...` out of a sentence -> {name: sympy expr}."""
    out = {}
    for chunk in re.split(r"\band\b|[,;]", text or ""):
        m = _FN_DEF.search(chunk.strip())
        if not m:
            continue
        body = re.split(r"\s+(?:then|find|where|for|if)\b", m.group(2).strip())[0]
        try:
            out[m.group(1).lower()] = sympify_safe(body.replace("^", "**"))
        except SolveError:
            return {}
    return out


def engine_function_arithmetic(prompt):
    """DeltaMath functionArithmeticOperations: f(x) and g(x) are defined in
    the sentence and it asks for (f+g)(x), (f-g)(x), (f*g)(x), (f/g)(x) or
    (f∘g)(x) — sometimes evaluated at a number. Exact: expands to the
    polynomial the box wants. Declines (never guesses) when a definition or
    the operation does not parse."""
    text = plain_math(prompt)
    if not text:
        raise SolveError("no prompt")
    defs = _function_defs(text)
    if len(defs) < 2:
        raise SolveError("no function definitions")
    t = re.sub(r"([a-z])\s*circ\s*([a-z])", r"\1∘\2", text)

    op = arg = None
    left = right = None
    m = re.search(r"\(\s*([a-z])\s*∘\s*([a-z])\s*\)\s*\(\s*([^)]*)\s*\)", t, re.I)
    if not m:
        m = re.search(r"\b([a-z])\s*\(\s*([a-z])\s*\(\s*([^()]*)\s*\)\s*\)", t, re.I)
    if m:
        left, right, arg = m.group(1).lower(), m.group(2).lower(), m.group(3).strip()
    else:
        m = re.search(r"\(\s*([a-z])\s*([+\-*/])\s*([a-z])\s*\)\s*\(\s*([^)]*)\s*\)", t, re.I)
        if m:
            op, arg = m.group(2), m.group(4).strip()
            left, right = m.group(1).lower(), m.group(3).lower()
        else:
            m = re.search(r"\(\s*([a-z])\s*([a-z])\s*\)\s*\(\s*([^)]*)\s*\)", t, re.I)
            if m:
                op, arg = "*", m.group(3).strip()
                left, right = m.group(1).lower(), m.group(2).lower()
            else:
                m = re.search(r"\b([a-z])\s*\(\s*x\s*\)\s*([+\-*/])\s*([a-z])\s*\(\s*x\s*\)", t, re.I)
                if not m:
                    raise SolveError("no function operation found")
                op, arg = m.group(2), "x"
                left, right = m.group(1).lower(), m.group(3).lower()
    if left not in defs or right not in defs:
        raise SolveError("unknown function in the operation")

    x = sp.Symbol("x")
    if op is None:                                   # composition (f∘g)(x)
        res = defs[left].subs(x, defs[right])
        op = "∘"
    else:
        a, b = defs[left], defs[right]
        if op == "+":
            res = a + b
        elif op == "-":
            res = a - b
        elif op == "/":
            res = sp.cancel(a / b)
            # DeltaMath writes the simplified quotient with the denominator
            # expanded ("1/(x^2+2x)"), not factored
            num, den = sp.fraction(res)
            res = sp.expand(num) / sp.expand(den)
        else:
            res = a * b
    if arg and arg != "x":
        try:
            val = sympify_safe(arg.replace("^", "**"))
        except SolveError:
            raise SolveError("cannot parse the evaluation point: %s" % arg)
        res = res.subs(x, val)
    if op != "/":
        res = sp.expand(res)
    return [fmt_val(sp.simplify(res))]


def _trim_decimal(d):
    s = format(d.normalize(), "f")
    if "." in s:
        s = s.rstrip("0").rstrip(".")
    return s


def engine_growth_decay(prompt, e):
    """Exponential growth/decay: y = a(b)^x -> "Growth|Decay, <percent>".
    The DeltaMath box is a dropdown plus a "% increase/decrease" input, so
    both values belong in the answer. Declines (never guesses) when the base
    cannot be read or the sentence is not a growth/decay question."""
    from decimal import Decimal, InvalidOperation
    # the equation usually lives in qlines (`e`), not in the sentence — search
    # both, and normalize the prepared `**` back to `^`
    text = (plain_math(prompt) + " " + plain_math(e)).strip().replace("**", "^")
    low = text.lower()
    if not re.search(r"growth\s+(?:or|/|and)\s+decay|exponential\s+(?:growth|decay)", low):
        raise SolveError("not a growth/decay question")
    if not re.search(r"percent|rate", low):
        raise SolveError("not asking for the percentage rate")
    m = re.search(r"\(\s*([0-9]*\.?[0-9]+)\s*\)\s*\^\s*\(?\s*[a-z]\s*\)?", text)
    if not m:
        m = re.search(r"(?<![\d.])([0-9]*\.?[0-9]+)\s*\^\s*\(?\s*[a-z]\s*\)?", text)
    if not m:
        raise SolveError("no exponential base found")
    try:
        b = Decimal(m.group(1))
    except InvalidOperation:
        raise SolveError("cannot read the base: %s" % m.group(1))
    if b <= 0:
        raise SolveError("bad base")
    if b == 1:
        raise SolveError("no growth or decay (base 1)")
    if b > 1:
        kind, rate = "Growth", (b - 1) * 100
    else:
        kind, rate = "Decay", (1 - b) * 100
    return ["%s, %s" % (kind, _trim_decimal(rate))]


def _choice_expr(text):
    """A DeltaMath multiple-choice answer in LaTeX -> sympy expression.

    `f^{-1}(x)=\\frac{x^{3}}{5}` and `\\sqrt[7]{x-9}` both have to become
    comparable math; the prefix up to `=` is dropped first.
    """
    s = str(text or "")
    if "=" in s:
        s = s.split("=", 1)[1]
    s = s.replace("\\left", "").replace("\\right", "")
    # superscripts first: the nested braces in "\frac{x^{3}}{5}" would
    # otherwise stop the \frac pattern from matching
    s = re.sub(r"\^\s*\{([^{}]*)\}", r"^(\1)", s)
    s = re.sub(r"\\sqrt\s*\[\s*(\d+)\s*\]\s*\{([^{}]*)\}", r"((\2)^(1/\1))", s)
    s = re.sub(r"\\sqrt\s*\{([^{}]*)\}", r"sqrt(\1)", s)
    for _ in range(6):
        new = re.sub(r"\\frac\s*\{([^{}]*)\}\s*\{([^{}]*)\}", r"((\1)/(\2))", s)
        if new == s:
            break
        s = new
    s = re.sub(r"\{([^{}]*)\}", r"(\1)", s)
    s = s.replace("\\", "")
    if not s.strip():
        raise SolveError("empty choice")
    return sympify_safe(s.replace("^", "**"))


def _real_roots(expr):
    """Odd-root powers compare as REAL roots: DeltaMath writes \\sqrt[7]{x-9},
    while sympy's principal (x-9)**(1/7) is complex there."""
    if isinstance(expr, sp.Pow):
        base = _real_roots(expr.base)
        exp = expr.exp
        if isinstance(exp, sp.Rational) and exp.q % 2 == 1 and abs(exp.p) == 1:
            root = sp.sign(base) * sp.Abs(base) ** sp.Rational(1, exp.q)
            return root if exp.p == 1 else 1 / root
        return sp.Pow(base, exp)
    if expr.args:
        return expr.func(*[_real_roots(a) for a in expr.args])
    return expr


def _real_num(expr, x, xv):
    """Evaluate an expression at a real point -> float, or None if it is
    complex there (the point is outside that choice's domain)."""
    try:
        v = complex(sp.N(expr.subs(x, xv)))
    except Exception:
        return None
    if abs(v.imag) > 1e-9:
        return None
    return v.real


def _choice_is_inverse(choice, f, x):
    """The right option g satisfies f(g(x)) == x on its real domain. Numeric
    checks avoid the branch algebra that symbolic comparison gets wrong."""
    try:
        g = _real_roots(_choice_expr(choice))
    except SolveError:
        return False
    if g.free_symbols - {x}:
        return False
    checked = 0
    # non-negative points: the inverse's own domain (a range of the original
    # function) is often x >= 0, and sqrt-style options are complex below it
    for xv in (0.37, 0.9, 2.5, 5.2, 11.3):
        gv = _real_num(g, x, xv)
        if gv is None:
            continue
        try:
            fv = complex(sp.N(f.subs(x, gv)))
        except Exception:
            return False
        if abs(fv.imag) > 1e-6 or abs(fv.real - xv) > 1e-6:
            return False
        checked += 1
    return checked >= 2


def engine_inverse_function(prompt, choices):
    """inverseFunctions*: `f(x)=...`, find `f^{-1}(x)`, usually multiple
    choice. Return the option's own text (the client maps it to its 0-based
    index) after checking f(g(x)) == x numerically. Declines, never guesses,
    when no option verifies."""
    text = plain_math(prompt)
    if not text:
        raise SolveError("no prompt")
    defs = _function_defs(text)
    m = re.search(r"([a-z])\s*\^\s*\(\s*-\s*1\s*\)\s*\(\s*x\s*\)", text, re.I)
    if not m:
        raise SolveError("no inverse requested")
    name = m.group(1).lower()
    if name not in defs:
        raise SolveError("no definition for the requested inverse")

    x = sp.Symbol("x")
    f = defs[name]
    if choices:
        for choice in choices:
            if _choice_is_inverse(choice, _real_roots(f), x):
                return [str(choice)]
        raise SolveError("no choice matches the inverse")

    y = sp.Symbol("y")
    try:
        sols = sp.solve(sp.Eq(y, f), x)
    except Exception:
        raise SolveError("cannot invert the function")
    if len(sols) != 1:
        raise SolveError("the inverse is not a single function")
    return [fmt_val(sp.simplify(sols[0].subs(y, x)))]


def engine_generic(e, prompt, kind):
    """The safety net for shapes no family claims (v0.7.9): parse the
    expression exactly and do the one thing the prompt asks for - or the one
    thing that is canonical for the shape. An equation is solved, a number is
    evaluated exactly, a symbolic expression is factored/expanded/simplified
    according to the wording. It never guesses: if nothing exact applies, it
    raises and the caller falls through to the next net."""
    low = str(prompt or "").lower()
    if prompt:
        try:
            return engine_function_arithmetic(prompt)
        except SolveError:
            pass
    if re.search(r"(?<![<>!=])=(?!=)", e):
        return solve_equations(split_equations(e), kind)
    v = sympify_safe(e)
    if not v.free_symbols:
        # pure arithmetic: the exact value, rationalized when it is rational
        try:
            r = numeric_rationalize(e, kind)
            return [rat_str(r) or fmt_val(r, kind == "complex")]
        except SolveError:
            n = fmt_number(sp.nsimplify(v, rational=True), complex_ok=(kind == "complex"))
            if n is not None:
                return [n]
            return [fmt_val(sp.simplify(v), kind == "complex")]
    if re.search(r"factor", low):
        return [fmt_val(sp.factor(sp.expand(v)))]
    if re.search(r"expand", low):
        return [fmt_val(sp.expand(v))]
    if re.search(r"simplif|evaluat|value of|equivalent|combine", low):
        return [fmt_val(sp.simplify(v))]
    if re.search(r"root|zero", low):
        syms = sorted(v.free_symbols, key=str)
        if syms:
            roots = sp.solve(sp.Eq(sp.expand(v), 0), syms[0])
            return [", ".join(fmt_val(sp.simplify(r)) for r in roots[:4])]
    # default: the simplified exact form
    return [fmt_val(sp.simplify(v))]


def engine_factor(e, prompt):
    """factor / GCF / grouping."""
    _, v = _poly_from(e)
    f = sp.factor(v)
    return [fmt_val(f)]


def engine_binomial(e, prompt):
    """(a+b)^n expansion and Pascal-coefficient questions."""
    low = str(prompt or "").lower()
    v = sympify_safe(e)
    if re.search(r"coefficient|pascal|row", low):
        m = re.search(r"coefficient of (?:the )?(?:term )?(?:x\^?(\d+)?)", low)
        exp = sympify_safe(e)
        expanded = sp.expand(exp)
        # coefficient of x^k in the expanded form
        m2 = re.search(r"coefficient of x\^?(\d+)", low)
        if m2:
            x = sorted(expanded.free_symbols, key=str)[0] if expanded.free_symbols else sp.Symbol("x")
            return [fmt_val(sp.expand(expanded).coeff(x, int(m2.group(1))))]
        # fall back to the middle/asked coefficient as a number
        coefs = [sp.expand(expanded).coeff(sp.Symbol("x"), i) for i in range(sp.degree(sp.expand(exp), sp.Symbol("x")) + 1)] if expanded.free_symbols else []
        if re.search(r"middle coefficient|coefficient of the middle", low):
            return [fmt_val(sp.expand(exp).coeff(sp.Symbol("x"), sp.degree(sp.expand(exp), sp.Symbol("x")) // 2))]
    return [fmt_val(sp.expand(v))]


def engine_end_behavior(e, prompt):
    """end behavior from degree parity + leading sign."""
    _, v = _poly_from(e)
    x = sorted(v.free_symbols, key=str)[0]
    poly = sp.Poly(sp.expand(v), x)
    lc = sp.LC(poly)
    deg = sp.degree(poly)
    right = "up" if lc > 0 else "down"
    left = "up" if ((deg % 2 == 0) == (lc > 0)) else "down"
    return ["as x->-inf, f(x)->%s; as x->+inf, f(x)->%s" % (left, right)]


def engine_transform(e, prompt):
    """function transformations: parse the transformation verbs from the
    prompt and rebuild g(x) from f(x)."""
    low = str(prompt or "").lower()
    _, f = _poly_from(e)
    syms = sorted(f.free_symbols, key=str)
    x = syms[0] if syms else sp.Symbol("x")
    g = f
    converted = []
    # horizontal shifts: "h units left/right", "shifted h to the left"
    m = re.search(r"(\d+)\s*(?:units?|spaces?)?\s*(?:to )?the left|left\s*(\d+)", low)
    if m:
        k = int(m.group(1) or m.group(2))
        g = g.subs(x, x + k); converted.append("left %d" % k)
    m = re.search(r"(\d+)\s*(?:units?|spaces?)?\s*(?:to )?the right|right\s*(\d+)", low)
    if m:
        k = int(m.group(1) or m.group(2))
        g = g.subs(x, x - k); converted.append("right %d" % k)
    # vertical shifts
    m = re.search(r"(\d+)\s*(?:units?|spaces?)?\s*(?:down|below)", low)
    if m:
        g = g - int(m.group(1)); converted.append("down %s" % m.group(1))
    m = re.search(r"(\d+)\s*(?:units?|spaces?)?\s*(?:up|above)", low)
    if m:
        g = g + int(m.group(1)); converted.append("up %s" % m.group(1))
    # reflections
    if re.search(r"reflect\w* over (?:the )?x[- ]axis", low):
        g = -g; converted.append("reflect x-axis")
    if re.search(r"reflect\w* over (?:the )?y[- ]axis", low):
        g = g.subs(x, -x); converted.append("reflect y-axis")
    # stretches/compressions
    m = re.search(r"(?:vertical(?:ly)? stretch(?:ed)? by|stretched? vertically by(?: a factor of)?)\s*(\d+(?:\.\d+)?)", low)
    if m:
        g = sp.nsimplify(m.group(1), rational=True) * g; converted.append("vstretch %s" % m.group(1))
    m = re.search(r"(?:vertical(?:ly)? compress(?:ed|ion)?(?: by)?(?: a factor of)?|shrink(?:ed)? by)\s*(\d+(?:\.\d+)?)", low)
    if m:
        g = sp.Rational(m.group(1)) * g; converted.append("vcompress %s" % m.group(1))
    if not converted:
        raise SolveError("no transformation found in the prompt")
    return [fmt_val(g)]


def engine_regression(e, prompt):
    """least-squares line from a point list embedded in the expression."""
    pts = re.findall(r"\(\s*(-?[\d.]+)\s*,\s*(-?[\d.]+)\s*\)", e)
    if len(pts) < 2:
        raise SolveError("no data points found")
    pts = [(sp.nsimplify(a.replace(",", ""), rational=True), sp.nsimplify(b.replace(",", ""), rational=True)) for a, b in pts]
    n = sp.Integer(len(pts))
    sx = sum(p[0] for p in pts)
    sy = sum(p[1] for p in pts)
    sxx = sum(p[0] * p[0] for p in pts)
    sxy = sum(p[0] * p[1] for p in pts)
    m = sp.simplify((n * sxy - sx * sy) / (n * sxx - sx * sx))
    b = sp.simplify((sy - m * sx) / n)
    m = sp.nsimplify(float(m), rational=True) if not m.is_rational else m
    b = sp.nsimplify(float(b), rational=True) if not b.is_rational else b

    def coefstr(v):
        r = sp.Rational(v)
        if r.q == 1:
            return str(r.p)
        # decimals are what these answers usually want when not clean
        d = float(v)
        s = ("%.4f" % d).rstrip("0").rstrip(".")
        return s
    if b == 0:
        return ["y=%sx" % coefstr(m)]
    if b > 0:
        return ["y=%sx+%s" % (coefstr(m), coefstr(b))]
    return ["y=%sx-%s" % (coefstr(m), coefstr(-b))]


def engine_coordinate_plane(e):
    """'plot the point (-3, 2)' -> the point(s) to plot.

    The coordinate-plane tasks of the learning platforms ask for points on
    a grid. The answer is the set of points, written the way the platform
    writes them: "(-3, 2), (1, -1)"."""
    pat = r"\(\s*(-?\d+(?:\.\d+)?(?:\s*/\s*\d+)?)\s*,\s*(-?\d+(?:\.\d+)?(?:\s*/\s*\d+)?)\s*\)"
    pts = re.findall(pat, e)
    if not pts:
        raise SolveError("no coordinate pair in the text")
    out = []
    for x, y in pts:
        out.append("(%s, %s)" % (x.replace(" ", ""), y.replace(" ", "")))
    return [", ".join(out)]


def engine_magic_number(e, prompt):
    """'the sum of a number and 5 is 12' style -> n."""
    low = str(prompt or "").lower()
    n = sp.Symbol("n")
    nums = [sp.nsimplify(x, rational=True) for x in re.findall(r"-?\d+(?:\.\d+)?", low)]
    if re.search(r"sum of a number and (\S+)", low) and nums:
        return [fmt_val(nums[-1] - nums[0])]
    if re.search(r"difference of a number and (\S+)", low) and nums:
        return [fmt_val(nums[0] - nums[-1])]
    if re.search(r"product of a number and (\S+)", low) and nums:
        return [fmt_val(sp.Rational(nums[-1]) / nums[0])] if nums[0] != 0 else None
    raise SolveError("number-word pattern not recognized")


def numeric_rationalize(e, kind):
    """Conversion of last resort (and of first resort when the client's
    remembered hints say it worked before): evaluate the expression
    numerically, then reconstruct the exact value. Only allowed for plain
    + - * / arithmetic over decimals — there the true answer is guaranteed
    rational, so rationalizing is exact. Powers/radicals are refused: their
    numeric value would fabricate a wrong 'exact' answer."""
    if "**" in e or not re.fullmatch(r"[\d\s.,+\-*/()]+", e):
        raise SolveError("numeric conversion only for plain arithmetic")
    v = sympify_safe(e)
    n = sp.N(v, 30)
    r = sp.nsimplify(n, rational=True)
    if not r.is_rational or not r.is_number:
        raise SolveError("not rationalizable")
    return r


def do_solve(payload):
    kind = str(payload.get("kind") or "auto")
    raw_expr = str(payload.get("expr") or "")
    # v0.7.10: theorem questions are prose ("If f(x)=P, what is the remainder
    # when f(x) is divided by x-a?"). Read them from the prompt before the
    # client's expression is parsed: the client's line builder cannot split
    # those halves, and a junk expression must not mask a solvable problem.
    try:
        theorem = engine_theorem(payload.get("prompt"), payload.get("choices"))
    except Exception:
        theorem = None
    if theorem:
        engine_name = "sympy/factorTheorem" if "factor" in plain_math(payload.get("prompt")).lower() \
            else "sympy/remainderTheorem"
        return {"answer": theorem[0], "display": theorem[0], "engine": engine_name,
                "converted": None, "alts": [], "steps": [engine_name]}
    # where the expression came from: the platform's structured math lines
    # (qlines) or inline LaTeX is math by construction; anything dug out of
    # the prompt text is prose-mined and still has to pass the prose guard
    math_from = str(payload.get("mathFrom") or "prompt")
    # the magic-number family is prose by design: the sentence IS the input
    if kind in ("magicnumber", "coordinate_plane") and not raw_expr.strip():
        raw_expr = str(payload.get("prompt") or "")
    e = prep(raw_expr, kind, math_from)
    hints = (payload.get("hints") or {})
    ways = (hints.get("ways") or {}) if isinstance(hints, dict) else {}
    hint_keys = [k for k, n in sorted(ways.items(), key=lambda kv: -kv[1])]
    converted = None
    engine = "sympy/" + kind

    is_equation = bool(re.search(r"(?<![<>!=])=(?!=)", e)) or kind == "inequality"

    def attempt(primary=True):
        """Returns (values list, converted note)"""
        # function arithmetic is read from the sentence, whatever the router
        # (or the auto retry) says: the client's line builder cannot express
        # "(f+g)(x)" as an expression, so this shape needs its own pass.
        try:
            return engine_function_arithmetic(payload.get("prompt")), None
        except SolveError:
            pass
        try:
            return engine_growth_decay(payload.get("prompt"), e), None
        except SolveError:
            pass
        try:
            return engine_inverse_function(payload.get("prompt"), payload.get("choices")), None
        except SolveError:
            pass
        if kind in ("solution_count", "consistency") and primary and is_equation:
            return classify_system(e, kind), None
        if kind == "inequality" and primary:
            return solve_inequality(e), None
        if kind == "completesquare" and primary:
            low = str(payload.get("prompt") or "").lower()
            skill = str(payload.get("skillcode") or "").lower()
            mode = "vertexform"
            if re.search(r"intermediate step", low):
                mode = "intermediate"
            elif re.search(r"axis of symmetry", low):
                mode = "axis"
            elif re.search(r"what is the vertex|the vertex of|find the vertex", low):
                mode = "vertex"
            elif re.search(r"solve (?:the|this) equation|solve for x|all values of x|values of x", low) \
                    or "completethesquarepart2" in skill:
                mode = "solve"
            return engine_complete_square(e, payload.get("prompt"), mode), None
        if kind == "growthdecay" and primary:
            return engine_growth_decay(payload.get("prompt"), e), None
        if kind == "funcarithmetic" and primary:
            return engine_function_arithmetic(payload.get("prompt")), None
        if kind == "inversefunc" and primary:
            return engine_inverse_function(payload.get("prompt"), payload.get("choices")), None
        if kind == "squareconstant" and primary:
            return engine_square_constant(e), None
        if kind == "quadprops" and primary:
            return engine_quadratic_props(e, payload.get("prompt")), None
        if kind == "division" and primary:
            return engine_division(e, payload.get("prompt")), None
        if kind == "factor" and primary:
            return engine_factor(e, payload.get("prompt")), None
        if kind == "binomial" and primary:
            return engine_binomial(e, payload.get("prompt")), None
        if kind == "endbehavior" and primary:
            return engine_end_behavior(e, payload.get("prompt")), None
        if kind == "transform" and primary:
            return engine_transform(e, payload.get("prompt")), None
        if kind == "regression" and primary:
            return engine_regression(e, payload.get("prompt")), None
        if kind == "magicnumber" and primary:
            return engine_magic_number(e, payload.get("prompt")), None
        if kind == "coordinate_plane" and primary:
            return engine_coordinate_plane(e), None
        if is_equation and primary:
            return solve_equations(split_equations(e), kind), None
        if not is_equation:
            return [simplify_value(e, kind)], None
        raise SolveError("unsupported shape")

    def via_numeric():
        if is_equation:
            raise SolveError("equations need exact solving")
        r = numeric_rationalize(e, kind)
        return [rat_str(r) or fmt_val(r, kind == "complex")]

    # try the remembered conversion first when the skill already trusts it
    if "float→exact rational" in hint_keys and not is_equation:
        try:
            vals = via_numeric()
            return {"answer": vals[0], "display": vals[0], "engine": engine + "+numeric",
                    "converted": "float→exact rational", "steps": steps_for(kind, e)}
        except SolveError:
            pass

    try:
        vals, conv = attempt()
        return {"answer": vals[0], "display": ", ".join(vals), "engine": engine,
                "converted": converted, "alts": vals[1:], "steps": steps_for(kind, e),
                "hint": answer_hint(kind, vals)}
    except Exception as first_err:
        # v0.7.9: never let one family engine's failure end the answer. An
        # equation that its engine could not solve is re-raised (guessing a
        # solution would fabricate one); everything else falls through the
        # nets: the generic engine first, the numeric conversion last.
        if is_equation:
            raise first_err if isinstance(first_err, SolveError) else SolveError(str(first_err))
        try:
            vals = engine_generic(e, payload.get("prompt"), kind)
            return {"answer": vals[0], "display": ", ".join(vals), "engine": engine + "+generic",
                    "converted": None, "alts": vals[1:], "steps": steps_for(kind, e)}
        except Exception:
            pass
        # conversion: evaluate numerically, rationalize back
        vals = via_numeric()
        return {"answer": vals[0], "display": vals[0], "engine": engine + "+numeric",
                "converted": "float→exact rational", "steps": steps_for(kind, e)}


def answer_hint(kind, vals):
    """one line telling the student how to enter a multi-value answer"""
    if kind == "completesquare" and len(vals) == 2:
        return "two answers — enter both, smallest first, comma-separated: %s" % ", ".join(vals)
    if vals:
        m = re.match(r"(Growth|Decay),\s*(.+)$", vals[0])
        if m:
            return "choose %s in the dropdown, then enter %s in the %%%s box" % (
                m.group(1), m.group(2), " increase" if m.group(1) == "Growth" else " decrease")
    return None


def steps_for(kind, e):
    return [
        "engine: sympy %s (%s)" % (SYMPY_VERSION, kind),
        "input: %s" % e[:120],
    ]


class SolveThread(threading.Thread):
    """run the CAS with a watchdog so pathological input can't wedge us"""

    def __init__(self, payload):
        super().__init__(daemon=True)
        self.payload = payload
        self.result = None
        self.error = None

    def run(self):
        try:
            self.result = do_solve(self.payload)
        except SolveError as e:
            self.error = str(e)
        except Exception as e:
            self.error = "solver error: %s" % e


# --------------------------------------------------------------------------
# HTTP
# --------------------------------------------------------------------------

class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    timeout = 30

    def _cors(self):
        self.send_header("Access-Control-Allow-Origin", "*")
        self.send_header("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
        self.send_header("Access-Control-Allow-Headers", "Content-Type")
        # Chrome's Private Network Access: a public web origin asking the
        # loopback is a preflighted case, and the preflight response carries
        # this extra check. Without it the direct fetch dies under strict
        # enforcement even though every other header was right (the relay
        # path below does not need it — the answer path never broke). The
        # solver only ever listens on 127.0.0.1, so this grants the page no
        # reach it did not already have.
        self.send_header("Access-Control-Allow-Private-Network", "true")

    def _json(self, code, obj, close=False):
        body = json.dumps(obj).encode()
        self.send_response(code)
        self._cors()
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        if close or getattr(self, "_body_bad", False):
            self.send_header("Connection", "close")
            self.close_connection = True
        self.end_headers()
        self.wfile.write(body)

    def _read_body(self):
        """Consume the request body COMPLETELY, always.

        Whatever happens, no byte of the body may stay in the socket buffer.
        A leftover byte sequence is read as the NEXT request line on a
        keep-alive connection, so it turns the following request into a bogus
        "400 Bad request syntax" — that is how a long brain request that the
        browser aborted mid-flight used to poison the solver's /solve call.

        Handles Content-Length and chunked bodies; a truncated body (the peer
        went away mid-send) is drained as far as possible and the connection
        is marked bad so the reply closes it instead of poisoning the next
        request.
        """
        self._body_bad = False
        te = (self.headers.get("Transfer-Encoding") or "").lower()
        if "chunked" in te:
            chunks = []
            try:
                while True:
                    line = self.rfile.readline(65537)
                    if not line:
                        self._body_bad = True
                        break
                    try:
                        size = int(line.split(b";", 1)[0].strip() or b"0", 16)
                    except ValueError:
                        self._body_bad = True
                        break
                    if size == 0:
                        while True:
                            trailer = self.rfile.readline(65537)
                            if not trailer or trailer in (b"\r\n", b"\n"):
                                break
                        break
                    chunks.append(self.rfile.read(size))
                    self.rfile.read(2)
            except Exception:
                self._body_bad = True
            return b"".join(chunks)

        try:
            length = int(self.headers.get("Content-Length") or 0)
        except ValueError:
            length = 0
        if length <= 0:
            return b""
        if length > MAX_BODY:
            self._body_bad = True
            remaining = length
            while remaining > 0:
                try:
                    block = self.rfile.read(min(remaining, 65536))
                except Exception:
                    break
                if not block:
                    break
                remaining -= len(block)
            return b""
        data = b""
        try:
            while len(data) < length:
                block = self.rfile.read(length - len(data))
                if not block:
                    self._body_bad = True
                    break
                data += block
        except Exception:
            self._body_bad = True
        return data

    def do_OPTIONS(self):
        self._read_body()
        self.send_response(204)
        self._cors()
        self.send_header("Content-Length", "0")
        self.end_headers()

    def do_GET(self):
        self._read_body()
        path = self.path.split("?")[0]
        if path == "/health":
            ok = sp is not None
            self._json(200, {"ok": ok, "sympy": SYMPY_VERSION if ok else "missing",
                             "brain": brain_backend()})
        elif path == "/proxy/ollama/models":
            self._proxy_ollama(models=True)
        elif path == "/proxy/ollama/ps":
            self._proxy_ollama_ps()
        else:
            self._json(404, {"ok": False, "error": "not found"})

    def _proxy_ollama_ps(self):
        """The models held in memory (and the VRAM they take). With a bundled
        brain that is exactly one model — ours — and it stays loaded while we
        need it. The browser cannot ask the engine directly (it 403s browser
        origins), so the pipe answers this too."""
        if brain_backend() == "bundled":
            up = BRAIN.ensure() is not None
            models = []
            if up:
                size = 0
                try:
                    size = os.path.getsize(BRAIN_MODEL_FILE) if BRAIN_MODEL_FILE else 0
                except Exception:
                    size = 0
                models.append({
                    "name": BRAIN_NAME, "model": BRAIN_NAME,
                    "size": size, "size_vram": size,
                    "digest": "bundled:%s" % BRAIN_NAME,
                    "details": {"format": "gguf", "family": "bundled"},
                })
            self._json(200, {"models": models})
            return
        try:
            with urllib.request.urlopen(OLLAMA_URL + "/api/ps", timeout=10) as r:
                self._json(200, json.loads(r.read().decode()))
        except Exception as e:
            self._json(502, {"ok": False, "error": "ollama unreachable: %s" % e})

    def _proxy_ollama_unload(self, model):
        """Unload one model from memory (keep_alive 0). With a bundled brain
        the only loaded model is ours, and a model we need is never unloaded —
        so this is a no-op that reports success. Otherwise it is the ollama
        call that releases VRAM held by some other model."""
        name = str(model or "").strip()
        if not name or len(name) > 120:
            self._json(400, {"ok": False, "error": "bad model"})
            return
        if brain_backend() == "bundled":
            self._json(200, {"ok": True, "model": name,
                             "detail": "bundled engine: our model stays loaded"})
            return
        try:
            body = json.dumps({"model": name, "keep_alive": 0}).encode()
            req = urllib.request.Request(
                OLLAMA_URL + "/api/generate", data=body, method="POST")
            req.add_header("Content-Type", "application/json")
            with urllib.request.urlopen(req, timeout=30) as r:
                out = json.loads(r.read().decode() or "{}")
            self._json(200, {"ok": True, "model": name, "detail": out.get("detail", "")})
        except urllib.error.HTTPError as e:
            self._json(e.code, {"ok": False, "error": "ollama HTTP %d" % e.code})
        except Exception as e:
            self._json(502, {"ok": False, "error": "ollama unreachable: %s" % e})

    def _proxy_ollama(self, models=False, body=None):
        """Answer a brain request. With a bundled engine the request goes to
        the engine this server owns (llama-server is OpenAI-compatible); the
        requested model name is rewritten to ours, because a single-model
        engine only has one. Without one, it is forwarded to the loopback
        ollama server-side (no Origin header -> no 403). Only
        /v1/chat/completions and /v1/models are reachable, nowhere else."""
        if brain_backend() == "bundled":
            base = BRAIN.ensure()
            if base is None:
                self._json(502, {"ok": False,
                                 "error": "bundled brain unavailable (no model / llama-server not started)"})
                return
            if models:
                self._json(200, {"object": "list", "data": [
                    {"id": BRAIN_NAME, "object": "model", "created": 0,
                     "owned_by": "delta-local"}]})
                return
            raw = body if body is not None else self._read_body()
            try:
                payload = json.loads(raw.decode() or "{}")
            except Exception:
                self._json(400, {"ok": False, "error": "bad json"})
                return
            payload["model"] = BRAIN_NAME          # one engine, one model
            try:
                j = brain_chat_with_tools(base, payload)
                # reasoning models may put the answer in reasoning_content and
                # leave content empty — the extension reads content only, so
                # use the reasoning when there is no content (never append:
                # the roles want the short answer, not the deliberation)
                for ch in (j.get("choices") or []):
                    msg = ch.get("message") or {}
                    rc = msg.get("reasoning_content")
                    if rc and not (msg.get("content") or "").strip():
                        msg["content"] = rc
                self._json(200, j)
            except urllib.error.HTTPError as e:
                self._json(e.code, {"ok": False, "error": "brain HTTP %d" % e.code,
                                    "detail": e.read().decode()[:300]})
            except Exception as e:
                self._json(502, {"ok": False, "error": "brain unreachable: %s" % e})
            return
        target = OLLAMA_URL + ("/v1/models" if models else "/v1/chat/completions")
        try:
            data = body
            if data is None:
                data = self._read_body()
            if models:
                req = urllib.request.Request(target, method="GET")
            else:
                req = urllib.request.Request(target, data=data or b"", method="POST")
                req.add_header("Content-Type", "application/json")
            with urllib.request.urlopen(req, timeout=BRAIN_TIMEOUT) as r:
                out = r.read()
                self._json(200, json.loads(out.decode()))
        except urllib.error.HTTPError as e:
            self._json(e.code, {"ok": False, "error": "ollama HTTP %d" % e.code,
                                "detail": e.read().decode()[:300]})
        except Exception as e:
            self._json(502, {"ok": False, "error": "ollama unreachable: %s" % e})

    def _mcp(self, raw):
        """MCP-style JSON-RPC over HTTP (loopback only): the exact engine as a
        math tool for any MCP client. methods: initialize, tools/list,
        tools/call."""
        try:
            req = json.loads(raw.decode() or "{}")
        except Exception:
            self._json(400, {"jsonrpc": "2.0", "error": {"code": -32700, "message": "parse error"}})
            return
        rid = req.get("id")
        method = str(req.get("method") or "")
        params = req.get("params") or {}

        def result(res):
            self._json(200, {"jsonrpc": "2.0", "id": rid, "result": res})

        if method in ("initialize", "notifications/initialized", ""):
            result({"protocolVersion": "2025-06-18",
                    "serverInfo": {"name": "delta-local-solver", "version": SYMPY_VERSION},
                    "capabilities": {"tools": {}}})
            return
        if method == "tools/list":
            result({"tools": [MATH_TOOL]})
            return
        if method == "tools/call":
            name = str(params.get("name") or "")
            if name != "math_solve":
                self._json(200, {"jsonrpc": "2.0", "id": rid,
                                 "error": {"code": -32602, "message": "unknown tool: %s" % name}})
                return
            out = math_tool_call(json.dumps(params.get("arguments") or {}))
            result({"content": [{"type": "text", "text": out}], "isError": False})
            return
        self._json(200, {"jsonrpc": "2.0", "id": rid,
                         "error": {"code": -32601, "message": "method not found: %s" % method}})

    def do_POST(self):
        path = self.path.split("?")[0]
        # the body is consumed FIRST, whatever the path turns out to be: an
        # unread body would desync the keep-alive connection and turn the
        # NEXT request into a bogus 400.
        raw = self._read_body()
        if path == "/proxy/ollama":
            self._proxy_ollama(body=raw)
            return
        if path == "/proxy/ollama/unload":
            try:
                payload = json.loads(raw.decode()) if raw else {}
            except Exception:
                payload = {}
            self._proxy_ollama_unload(payload.get("model"))
            return
        if path == "/mcp":
            # minimal MCP-style JSON-RPC: any MCP client can use the exact
            # engine as a math tool (tools/list, tools/call, initialize)
            self._mcp(raw)
            return
        if path != "/solve":
            self._json(404, {"ok": False, "error": "not found"})
            return
        if not raw:
            self._json(400, {"ok": False, "error": "bad length"})
            return
        try:
            payload = json.loads(raw.decode())
        except Exception as e:
            self._json(400, {"ok": False, "error": "bad json: %s" % e})
            return
        if sp is None:
            self._json(503, {"ok": False, "error": "sympy missing"})
            return

        t = SolveThread(payload)
        t.start()
        t.join(SOLVE_TIMEOUT)
        if t.is_alive():
            self._json(504, {"ok": False, "error": "solve timeout"})
            return
        if t.error:
            self._json(200, {"ok": False, "error": t.error})
            return
        out = {"ok": True}
        out.update(t.result)
        self._json(200, out)

    def log_message(self, fmt, *args):
        sys.stderr.write("[%s] %s\n" % (self.log_date_time_string(), fmt % args))


def main():
    ap = argparse.ArgumentParser(description="delta-local solver (loopback SymPy API + brain pipe)")
    ap.add_argument("--port", type=int, default=20130)
    ap.add_argument("--host", default="127.0.0.1")
    args = ap.parse_args()
    srv = ThreadingHTTPServer((args.host, args.port), Handler)
    backend = brain_backend()
    sys.stderr.write("delta-local solver listening on http://%s:%d (sympy %s, brain: %s%s)\n"
                     % (args.host, args.port, SYMPY_VERSION, backend,
                        (" -> " + BRAIN.base_url()) if backend == "bundled" else ""))
    try:
        srv.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        try:
            BRAIN.stop()
        except Exception:
            pass


if __name__ == "__main__":
    main()

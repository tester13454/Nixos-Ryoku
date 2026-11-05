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

Run:
    python3 solver_server.py [--port 20130] [--host 127.0.0.1]
"""

import argparse
import json
import os
import re
import sys
import threading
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

def prep(expr, kind):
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

    # prose guard: DeltaMath unknowns are single letters; multi-letter words
    # (other than known functions and constants) mean the extraction picked
    # up English, and multiplying it into symbols would fabricate an answer.
    # The magic-number family is prose by design, so it rides through — and
    # so does the coordinate plane, whose question IS a sentence with the
    # point in it.
    if kind not in ("magicnumber", "coordinate_plane"):
        stripped = e
        for f in KNOWN_FUNCS:
            stripped = re.sub(r"\b%s\b" % f, "", stripped)
        stripped = re.sub(r"\b(pi|theta|phi|I|E|e)\b", "", stripped)
        if re.search(r"[A-Za-z]{2,}", stripped):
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
    (x+a)^2=b step after normalizing both sides by a (the textbook method)."""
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


def engine_division(e, prompt):
    """polynomial division / synthetic / remainder theorem. The client sends
    '(A) / (B)'. The prompt decides: quotient, remainder, or both."""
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
    if re.search(r"remainder", low) and not re.search(r"quotient", low):
        return [fmt_val(sp.expand(r))]
    if re.search(r"quotient", low) and not re.search(r"remainder", low):
        return [fmt_val(sp.expand(q))]
    # remainder theorem phrasing: "P(k)" — evaluate the dividend at the root
    root = sp.solve(B, *sorted(B.free_symbols, key=str))
    if re.search(r"remainder when .* divided", low) and root:
        try:
            return [fmt_val(A.subs(sorted(B.free_symbols, key=str)[0], root[0]))]
        except Exception:
            pass
    return [fmt_val(sp.expand(q)), fmt_val(sp.expand(r))]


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
    # the magic-number family is prose by design: the sentence IS the input
    if kind in ("magicnumber", "coordinate_plane") and not raw_expr.strip():
        raw_expr = str(payload.get("prompt") or "")
    e = prep(raw_expr, kind)
    hints = (payload.get("hints") or {})
    ways = (hints.get("ways") or {}) if isinstance(hints, dict) else {}
    hint_keys = [k for k, n in sorted(ways.items(), key=lambda kv: -kv[1])]
    converted = None
    engine = "sympy/" + kind

    is_equation = bool(re.search(r"(?<![<>!=])=(?!=)", e)) or kind == "inequality"

    def attempt(primary=True):
        """Returns (values list, converted note)"""
        if kind in ("solution_count", "consistency") and primary and is_equation:
            return classify_system(e, kind), None
        if kind == "inequality" and primary:
            return solve_inequality(e), None
        if kind == "completesquare" and primary:
            low = str(payload.get("prompt") or "").lower()
            mode = "vertexform"
            if re.search(r"intermediate step", low):
                mode = "intermediate"
            elif re.search(r"axis of symmetry", low):
                mode = "axis"
            elif re.search(r"what is the vertex|the vertex of|find the vertex", low):
                mode = "vertex"
            return engine_complete_square(e, payload.get("prompt"), mode), None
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
                "converted": converted, "alts": vals[1:], "steps": steps_for(kind, e)}
    except SolveError:
        if is_equation:
            raise
        # conversion: evaluate numerically, rationalize back
        vals = via_numeric()
        return {"answer": vals[0], "display": vals[0], "engine": engine + "+numeric",
                "converted": "float→exact rational", "steps": steps_for(kind, e)}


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
            self._json(200, {"ok": ok, "sympy": SYMPY_VERSION if ok else "missing"})
        elif path == "/proxy/ollama/models":
            self._proxy_ollama(models=True)
        elif path == "/proxy/ollama/ps":
            self._proxy_ollama_ps()
        else:
            self._json(404, {"ok": False, "error": "not found"})

    def _proxy_ollama_ps(self):
        """The models ollama currently holds in memory (and the VRAM they
        take). The browser cannot ask ollama directly (it 403s browser
        origins), so the pipe answers this too."""
        try:
            with urllib.request.urlopen(OLLAMA_URL + "/api/ps", timeout=10) as r:
                self._json(200, json.loads(r.read().decode()))
        except Exception as e:
            self._json(502, {"ok": False, "error": "ollama unreachable: %s" % e})

    def _proxy_ollama_unload(self, model):
        """Unload one model from ollama's memory (keep_alive 0). This is
        how the VRAM held by another model is released before we need ours."""
        name = str(model or "").strip()
        if not name or len(name) > 120:
            self._json(400, {"ok": False, "error": "bad model"})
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
        """Forward a brain request to the loopback ollama server-side (no
        Origin header -> no 403). Only /v1/chat/completions and /v1/models
        are reachable through this pipe; nothing else, nowhere else."""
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
    ap = argparse.ArgumentParser(description="delta-local solver (loopback SymPy API)")
    ap.add_argument("--port", type=int, default=20130)
    ap.add_argument("--host", default="127.0.0.1")
    args = ap.parse_args()
    srv = ThreadingHTTPServer((args.host, args.port), Handler)
    sys.stderr.write("delta-local solver listening on http://%s:%d (sympy %s)\n"
                     % (args.host, args.port, SYMPY_VERSION))
    try:
        srv.serve_forever()
    except KeyboardInterrupt:
        pass


if __name__ == "__main__":
    main()

/* delta-local — relay core (v0.7.12)
 *
 * The privileged half of the loopback transport: it runs inside the
 * extension (service worker, offscreen document) where the 127.0.0.1 host
 * permission lives. The content script never fetches a loopback URL itself,
 * so no page-origin Private Network Access request is ever made.
 *
 * One copy of this file is shared by background.js and offscreen.js
 * (`importScripts` / a <script> tag) so the allowlist, the error vocabulary,
 * the two lanes and the circuit breaker cannot drift apart. It has no
 * extension APIs in it: the Node test suite loads it verbatim.
 *
 * ---------------------------------------------------------------------
 * EVERYTHING HERE ASSUMES THE CONTENT SCRIPT IS UNTRUSTED
 * ---------------------------------------------------------------------
 * A compromised page can reach `dlocal-fetch`. The relay is therefore not a
 * proxy to "localhost" — it is a proxy to exactly four ports and four path
 * families, on loopback only:
 *
 *   ports  20130 (solver)  20131 (bundled llama.cpp)
 *          20128 (omniroute)  11434 (ollama)
 *   paths  /solve  /health  /mcp  /proxy/ollama*   on any of those ports, plus
 *          the brain APIs themselves: /v1/* on 20128 and 11434, /api/* on
 *          11434 — so the model tier is relayed too and the page never makes
 *          a private-network request at all.
 *
 * Anything else is refused before a socket is opened. That is what turns
 * "the extension can talk to the daemon" into "the extension can talk to the
 * daemon's API and nothing else on the machine".
 */
(function (root) {
  "use strict";

  var ALLOWED_PORTS = [20130, 20131, 20128, 11434];
  /* literal hostnames only, compared AFTER WHATWG URL normalization (which
   * canonicalizes 0x7f000001 / 2130706433 / 127.1 / 127.0.0.1. -> 127.0.0.1,
   * so those cannot sneak past). [::1] is deliberately NOT listed: the
   * manifest grants no [::1] host permission, so it would be a dead path. */
  var ALLOWED_HOSTS = ["127.0.0.1", "localhost"];
  /* the solver/brain-pipe surface, allowed on any allowlisted port */
  var BASE_PATHS = [
    /^\/solve\/?$/,
    /^\/health\/?$/,
    /^\/mcp\/?$/,
    /^\/proxy\/ollama(\/.*)?$/
  ];
  /* the model APIs, ENUMERATED, only on the port that serves them. The
   * endpoints are exactly what the brain tier uses — /api/* or /v1/* as
   * wildcards would also admit ollama's /api/pull, /api/push, /api/create
   * and /api/blobs (network egress and local-model upload) which nothing in
   * this extension ever calls. */
  var PORT_PATHS = {
    20128: [                                        // omniroute, OpenAI-shaped
      /^\/v1\/chat\/completions$/,
      /^\/v1\/models$/,
      /^\/v1\/embeddings$/
    ],
    11434: [                                        // ollama native + OpenAI
      /^\/v1\/chat\/completions$/,
      /^\/v1\/models$/,
      /^\/api\/chat$/,
      /^\/api\/generate$/,
      /^\/api\/embed$/,
      /^\/api\/show$/,
      /^\/api\/ps$/,
      /^\/api\/tags$/,
      /^\/api\/models$/
    ]
  };
  /* the model endpoints (used by the offscreen brain lane to decide what it
   * will hold open for minutes) */
  function isModelPath(pathname, port) {
    var extra = PORT_PATHS[port];
    if (!extra) return false;
    for (var j = 0; j < extra.length; j++) if (extra[j].test(pathname)) return true;
    return false;
  }
  var ALLOWED_METHODS = ["GET", "POST", "HEAD"];
  var MAX_BODY = 1024 * 1024;          // a solver request is a few KB
  var MAX_RESPONSE = 8 * 1024 * 1024;  // a model answer is far below this

  /* ---- typed errors ------------------------------------------------------
   * The UI is allowed to show a general state ("the local solver is not
   * running"), but the ring buffer keeps the exact code, URL, status and
   * timing. One vocabulary, used by the relay and by the content script:
   *
   *   blocked      the allowlist refused the URL (never opened a socket)
   *   refused      connection-level failure (nothing listening / DNS / TLS)
   *   timeout      no answer inside the budget
   *   http_4xx     the server answered, the request was refused
   *   http_5xx     the server answered, it broke
   *   circuit_open the breaker is cooling down; no request was made
   *   queue_full   too many requests queued for this lane
   *   bad_response the body was not JSON
   */
  function RelayError(code, message, extra) {
    var e = new Error(message || code);
    e.name = "RelayError";
    e.code = code;
    if (extra) {
      Object.keys(extra).forEach(function (k) {
        if (extra[k] !== undefined) e[k] = extra[k];
      });
    }
    return e;
  }

  function isAllowedPath(pathname, port) {
    for (var i = 0; i < BASE_PATHS.length; i++) {
      if (BASE_PATHS[i].test(pathname)) return true;
    }
    var extra = PORT_PATHS[port];
    if (extra) {
      for (var j = 0; j < extra.length; j++) {
        if (extra[j].test(pathname)) return true;
      }
    }
    return false;
  }

  /* Returns {ok, url} or {ok:false, code:"blocked", error}. The URL parser
   * normalises dot segments and percent-encoded dots BEFORE the path test,
   * so "/proxy/ollama/../../etc/passwd" is already "/etc/passwd" here. */
  function checkUrl(raw) {
    var u;
    try {
      u = new URL(String(raw));
    } catch (e) {
      return { ok: false, code: "blocked", error: "malformed url" };
    }
    /* http: only — the manifest grants http:// loopback permissions, and
     * nothing on these ports speaks TLS; relying on that backstop alone
     * would be one manifest edit away from a hole */
    if (u.protocol !== "http:") {
      return { ok: false, code: "blocked", error: "blocked scheme" };
    }
    if (ALLOWED_HOSTS.indexOf(u.hostname) === -1) {
      return { ok: false, code: "blocked", error: "blocked host" };
    }
    var port = Number(u.port || (u.protocol === "https:" ? 443 : 80));
    if (ALLOWED_PORTS.indexOf(port) === -1) {
      return { ok: false, code: "blocked", error: "blocked port " + port };
    }
    if (!isAllowedPath(u.pathname, port)) {
      return { ok: false, code: "blocked", error: "blocked path " + u.pathname };
    }
    return { ok: true, url: u.href };
  }

  function cleanOptions(o) {
    o = o || {};
    var method = String(o.method || "GET").toUpperCase();
    if (ALLOWED_METHODS.indexOf(method) === -1) {
      throw RelayError("blocked", "blocked method " + method);
    }
    var out = { method: method };
    if (o.headers && typeof o.headers === "object") {
      var headers = {};
      Object.keys(o.headers).forEach(function (k) {
        headers[String(k)] = String(o.headers[k]);
      });
      out.headers = headers;
    }
    if (o.body != null) out.body = String(o.body).slice(0, MAX_BODY);
    return out;
  }

  /* AbortSignal.timeout() where it exists (Chrome 103+, Node 18+), and the
   * same semantics by hand where it does not. The relay owns the timer: the
   * content script's own timer only stops it WAITING, it never stopped the
   * in-flight request, which is how a hung sidecar leaked sockets. */
  function timeoutSignal(ms) {
    if (typeof AbortSignal !== "undefined" && typeof AbortSignal.timeout === "function") {
      return { signal: AbortSignal.timeout(ms), cancel: function () {} };
    }
    var ctl = (typeof AbortController !== "undefined") ? new AbortController() : null;
    var t = ctl ? setTimeout(function () { try { ctl.abort(); } catch (e) {} }, ms) : null;
    return {
      signal: ctl ? ctl.signal : undefined,
      cancel: function () { if (t) clearTimeout(t); }
    };
  }

  function classify(e, timeoutMs, url, ms) {
    if (e && e.code) return e;                       // already typed
    var name = String((e && e.name) || "");
    var msg = String((e && e.message) || e || "request failed");
    if (name === "TimeoutError" || name === "AbortError" ||
        /timeout|aborted|abort/i.test(name) || /timed out|aborted/i.test(msg)) {
      return RelayError("timeout", "no answer in " + timeoutMs + " ms", {
        url: url, ms: ms, timeoutMs: timeoutMs
      });
    }
    return RelayError("refused", msg, { url: url, ms: ms });
  }

  function parseJson(res) {
    try {
      return JSON.parse(res.body);
    } catch (e) {
      throw RelayError("bad_response", "the server did not answer with JSON", {
        url: res.url, status: res.status, ms: res.ms
      });
    }
  }

  /* One request, one timeout, one typed outcome. Resolves {ok,status,body,
   * json,url,ms}; HTTP >= 400 and every transport failure reject. */
  function fetchOnce(rawUrl, options, timeoutMs) {
    var check = checkUrl(rawUrl);
    if (!check.ok) {
      return Promise.reject(RelayError(check.code, check.error, { url: String(rawUrl) }));
    }
    var budget = Math.max(500, Math.min(600000, Number(timeoutMs) || 8000));
    var opts;
    try {
      opts = cleanOptions(options);
    } catch (e) {
      return Promise.reject(e);
    }
    opts.redirect = "error";       // the daemon does not redirect; never follow one
    opts.credentials = "omit";     // loopback needs no cookies
    opts.cache = "no-store";       // answers are cached by the client, not HTTP
    var sig = timeoutSignal(budget);
    if (sig.signal) opts.signal = sig.signal;
    var t0 = Date.now();
    return fetch(check.url, opts).then(function (res) {
      return res.text().then(function (body) {
        var out = {
          ok: res.ok, status: res.status, body: body, url: check.url, ms: Date.now() - t0
        };
        if (!res.ok) {
          throw RelayError(res.status >= 500 ? "http_5xx" : "http_4xx",
            "HTTP " + res.status, out);
        }
        if (body.length > MAX_RESPONSE) {
          throw RelayError("bad_response", "response was too large", out);
        }
        return out;
      });
    }).catch(function (e) {
      throw classify(e, budget, check.url, Date.now() - t0);
    }).then(function (out) {
      sig.cancel();
      return out;
    }, function (e) {
      sig.cancel();
      throw e;
    });
  }

  /* ---- answer cache (LRU) ------------------------------------------------
   * v0.7.12: the answer cache lives in the BACKGROUND WORKER, not in each
   * content script. One cache shared by every tab and frame, inside the
   * privileged scope, next to the lanes and the breaker. Keyed on a 64-bit
   * double hash of the exact /solve request body (expr, kind, mathFrom,
   * format flags, skillcode, ansType, choices — everything that can change
   * the answer), version-tagged, capped. A collision would have to hit both
   * 32-bit halves at once; with 200 entries that is ~1e-13.
   */
  function hash2(str) {
    var h1 = 2166136261 >>> 0;
    var h2 = 0x9e3779b9 >>> 0;
    for (var i = 0; i < str.length; i++) {
      var c = str.charCodeAt(i);
      h1 = Math.imul(h1 ^ c, 16777619) >>> 0;
      h2 = Math.imul(h2 ^ ((c << 8) | (i & 0xff)), 2654435761) >>> 0;
    }
    return ("0000000" + h1.toString(16)).slice(-8) + ("0000000" + h2.toString(16)).slice(-8);
  }

  function lru(cap, version) {
    var map = new Map();
    var max = cap || 200;
    var tag = version || "v1";
    var hits = 0, misses = 0, evictions = 0;
    function key(k) { return tag + "|" + k; }
    return {
      get: function (k) {
        var e = map.get(key(k));
        if (!e) { misses++; return null; }
        map.delete(key(k));
        map.set(key(k), e);            // refresh recency
        hits++;
        return e.value;
      },
      put: function (k, value) {
        var kk = key(k);
        map.delete(kk);
        map.set(kk, { at: Date.now(), value: value });
        while (map.size > max) {
          var oldest = map.keys().next();
          if (oldest.done) break;
          map.delete(oldest.value);
          evictions++;
        }
      },
      clear: function () { var n = map.size; map.clear(); hits = misses = evictions = 0; return n; },
      stats: function () {
        return { size: map.size, max: max, version: tag, hits: hits, misses: misses, evictions: evictions };
      }
    };
  }

  /* ---- lanes -------------------------------------------------------------
   * The sidecar is ThreadingHTTPServer over the GIL: two SymPy solves at once
   * is already the useful ceiling. A model generation, on the other hand,
   * runs for minutes. Sharing one FIFO would put every question behind the
   * model answer (head-of-line blocking), so the lanes are separate and have
   * separate widths. Both are bounded: past `cap` waiting jobs the new one is
   * refused instead of growing an unbounded queue inside an ephemeral worker.
   */
  function lane(name, max, cap) {
    var running = 0;
    var q = [];
    var stats = {
      name: name, max: max, cap: cap || 32,
      done: 0, failed: 0, waitMs: 0, runMs: 0, maxWait: 0, peak: 0, depth: 0, shed: 0
    };
    function pump() {
      while (running < max && q.length) {
        var job = q.shift();
        running++;
        if (running > stats.peak) stats.peak = running;
        var waited = Date.now() - job.at;
        stats.waitMs += waited;
        if (waited > stats.maxWait) stats.maxWait = waited;
        job.waited = waited;
        start(job);
      }
      stats.depth = q.length;
    }
    function start(job) {
      var t0 = Date.now();
      Promise.resolve().then(job.fn).then(function (v) {
        running--;
        stats.done++;
        stats.runMs += (v && typeof v.ms === "number") ? v.ms : (Date.now() - t0);
        pump();
        job.resolve(v);
      }, function (e) {
        running--;
        stats.failed++;
        pump();
        job.reject(e);
      });
    }
    return {
      name: name,
      run: function (fn) {
        if (q.length >= stats.cap) {
          stats.shed++;
          return Promise.reject(RelayError("queue_full",
            "the " + name + " lane already has " + q.length + " requests waiting"));
        }
        return new Promise(function (resolve, reject) {
          q.push({ fn: fn, at: Date.now(), waited: 0, resolve: resolve, reject: reject });
          stats.depth = q.length;
          pump();
        });
      },
      stats: function () {
        var o = {};
        Object.keys(stats).forEach(function (k) { o[k] = stats[k]; });
        o.depth = q.length;
        o.running = running;
        return o;
      }
    };
  }

  /* ---- circuit breaker ---------------------------------------------------
   * No polling: a health loop would burn a socket every N seconds and, worse,
   * would hold every queued question behind a "pause until healthy" state.
   * Instead a connection-level failure (refused/timeout) opens the circuit
   * for a fixed cool-down. Requests during the cool-down fail fast; the next
   * request after it is the probe. HTTP 4xx/5xx never trip it — the sidecar
   * is alive, it just did not like that one expression.
   */
  function breaker(cooldownMs) {
    var down = Number(cooldownMs) > 0 ? Number(cooldownMs) : 10000;
    var downUntil = 0;
    var trips = 0;
    var last = null;
    return {
      /* gate() returns a stamp (the trip counter at pass time). A success
       * may only close the cooldown if no NEW failure happened while that
       * request was in flight — otherwise, with a 2-wide lane, request A
       * (started first) succeeding would immediately undo the cool-down that
       * request B's failure just opened. */
      gate: function (nowMs) {
        var t = nowMs == null ? Date.now() : nowMs;
        if (t >= downUntil) return trips;
        throw RelayError("circuit_open", "the local solver is cooling down after a failure", {
          retryInMs: downUntil - t
        });
      },
      ok: function (stamp) {
        if (stamp == null || stamp === trips) downUntil = 0;
      },
      fail: function (err) {
        var code = (err && err.code) || "refused";
        if (code !== "timeout" && code !== "refused") return false;
        downUntil = Date.now() + down;
        trips++;
        last = { code: code, at: Date.now(), message: String((err && err.message) || code) };
        return true;
      },
      state: function () {
        return {
          open: Date.now() < downUntil,
          retryInMs: Math.max(0, downUntil - Date.now()),
          cooldownMs: down,
          trips: trips,
          last: last
        };
      }
    };
  }

  /* ---- metrics ring ------------------------------------------------------
   * Small, bounded, and local. Every lane records its wall time and its error
   * code; the client copies these into its own ring buffer through the
   * `qms`/`ms`/`code` fields on each answer, so nothing polls.
   */
  function metrics(cap) {
    var max = cap || 200;
    var samples = [];
    var agg = { n: 0, totalMs: 0, maxMs: 0, totalQms: 0, maxQms: 0, errors: {} };
    return {
      record: function (laneName, ms, qms, code) {
        var s = { t: Date.now(), lane: laneName, ms: Number(ms) || 0, qms: Number(qms) || 0 };
        if (code) {
          s.code = code;
          agg.errors[code] = (agg.errors[code] || 0) + 1;
        }
        samples.push(s);
        if (samples.length > max) samples.shift();
        agg.n++;
        agg.totalMs += s.ms;
        agg.totalQms += s.qms;
        if (s.ms > agg.maxMs) agg.maxMs = s.ms;
        if (s.qms > agg.maxQms) agg.maxQms = s.qms;
      },
      summary: function () {
        return {
          n: agg.n,
          avgMs: agg.n ? Math.round(agg.totalMs / agg.n) : 0,
          maxMs: agg.maxMs,
          avgQms: agg.n ? Math.round(agg.totalQms / agg.n) : 0,
          maxQms: agg.maxQms,
          errors: agg.errors,
          samples: samples.slice(-40)
        };
      }
    };
  }

  root.DLocalRelay = {
    ALLOWED_PORTS: ALLOWED_PORTS,
    ALLOWED_HOSTS: ALLOWED_HOSTS,
    BASE_PATHS: BASE_PATHS,
    PORT_PATHS: PORT_PATHS,
    ALLOWED_METHODS: ALLOWED_METHODS,
    checkUrl: checkUrl,
    isAllowedPath: isAllowedPath,
    isModelPath: isModelPath,
    cleanOptions: cleanOptions,
    classify: classify,
    parseJson: parseJson,
    fetchOnce: fetchOnce,
    lane: lane,
    lru: lru,
    hash2: hash2,
    breaker: breaker,
    metrics: metrics,
    RelayError: RelayError,
    timeoutSignal: timeoutSignal
  };
})(typeof self !== "undefined" ? self : globalThis);

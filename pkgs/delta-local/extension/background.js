/* delta-local — background relay (v0.7.12)
 *
 * The content script runs on https://www.deltamath.com and friends. Every
 * loopback call it makes — /solve, /health, /mcp, /proxy/ollama* — is relayed
 * through here instead, because the extension origin holds the 127.0.0.1
 * host permission. That removes the page-origin -> private-network request
 * Chrome's Private Network Access rules preflight, log or block.
 *
 * Three things this worker owns that the page cannot:
 *
 *   allowlist  four ports, four path families, loopback only (relay-core.js)
 *   lanes      solves: 2 concurrent; brain: its own lane, never behind a solve
 *   breaker    10 s cool-down after a connection-level failure; lazy re-probe
 *
 * The brain lane is special: a model answer can take minutes, and Chrome
 * terminates a service worker whose fetch() has not answered in 30 s. Those
 * requests are handed to an offscreen document (offscreen.js), which the
 * content script messages DIRECTLY — so the answer does not die with this
 * worker. When the document cannot be created (old browser, no permission)
 * the brain lane falls back to this worker and the client's own timeout is
 * the only limit, which is exactly the old behaviour.
 *
 * It is still not a general proxy: the URL, method and body come from the
 * extension, the allowlist is checked before a socket exists, and nothing is
 * logged, stored or sent anywhere else.
 */

importScripts("relay-core.js");

const RELAY = self.DLocalRelay;
const LANE_SOLVE = RELAY.lane("solve", 2, 32);
const LANE_BRAIN = RELAY.lane("brain", 1, 16);
const BREAKER = RELAY.breaker(10000);
const METRICS = RELAY.metrics(200);
/* v0.7.12: the /solve answer cache lives HERE, in the worker — one cache
 * for every tab and frame, in the privileged scope, not per content script.
 * Keyed on a hash of the whole request body, so anything that can change the
 * answer (expr, kind, mathFrom, format flags, choices, ...) changes the key. */
const CACHE = RELAY.lru(200, "v1");

const OFFSCREEN_URL = "offscreen.html";
let offscreenPending = null;

/* ---- offscreen lifecycle ------------------------------------------------ */

async function hasOffscreen() {
  try {
    if (chrome.runtime.getContexts) {
      const ctx = await chrome.runtime.getContexts({ contextTypes: ["OFFSCREEN_DOCUMENT"] });
      return Array.isArray(ctx) && ctx.length > 0;
    }
    if (chrome.offscreen && chrome.offscreen.hasDocument) {
      return await chrome.offscreen.hasDocument();
    }
  } catch (e) { /* fall through: assume absent */ }
  return false;
}

async function ensureOffscreen() {
  if (!chrome.offscreen || typeof chrome.offscreen.createDocument !== "function") return false;
  if (await hasOffscreen()) return true;
  if (!offscreenPending) {
    offscreenPending = chrome.offscreen.createDocument({
      url: OFFSCREEN_URL,
      reasons: ["WORKERS"],
      justification: "hold long local model (llama.cpp) requests past the " +
        "service worker's 30 second fetch limit"
    }).then(() => true, async (e) => {
      /* "Only a single offscreen document may be created" is a race we win:
       * if one appeared while we were asking, use it. */
      if (await hasOffscreen()) return true;
      METRICS.record("brain", 0, 0, "offscreen_failed");
      return false;
    }).then((ok) => {
      offscreenPending = null;
      return ok;
    });
  }
  return offscreenPending;
}

/* ---- one relayed request ------------------------------------------------ */

function failure(status, code, error, ms, laneName, extra) {
  const out = { ok: false, status: status || 0, code: code || "refused",
    error: String(error || code || "relay failed"), ms: ms || 0, lane: laneName };
  if (extra && extra.retryInMs != null) out.retryInMs = extra.retryInMs;
  return out;
}

/* The cache key is a hash of the ENTIRE /solve request body — nothing is
 * excluded. That is deliberate, and it is pinned by an oracle in
 * server/test_solver_server.py: the server reads `prompt` to choose the
 * requested output for whole families (completesquare returns vertex form,
 * the vertex, the axis of symmetry or an intermediate step depending on the
 * sentence; quadprops/division/factor/binomial/endbehavior/transform/
 * regression/magicnumber and the generic engine all take the prompt too),
 * and `hints.ways` selects the remembered conversion path. Measured against
 * the live server with expr=x^2+6x+5, kind=completesquare, everything else
 * identical: "vertex form" -> (x+3)^2-4, "the vertex" -> (-3,-4),
 * "axis of symmetry" -> x=-3. A key that excluded prompt would serve any
 * one of those to all three. The sidecar is 3.6 ms median, so a stricter key
 * costs a loopback call, never correctness. */
function solveCacheKey(url, body) {
  /* origin + body: /solve is allowlisted on all four ports, so the key must
   * say WHICH server answered, not just what was asked. (hash2 is not
   * collision-resistant; accepted risk — the only caller and beneficiary of
   * a hit is our own content script, and accidental collisions at 200
   * entries are ~1e-15. The body itself is a few KB, prompt capped at 500
   * chars, so the map is a few hundred KB at most.) */
  return RELAY.hash2(String(url) + "\n" + String(body));
}

function run(laneName, msg) {
  const lane = laneName === "brain" ? LANE_BRAIN : LANE_SOLVE;
  const t0 = Date.now();
  const check = RELAY.checkUrl(msg.url);
  if (!check.ok) {
    METRICS.record(laneName, 0, 0, check.code);
    return Promise.resolve(failure(0, check.code, check.error, 0, laneName));
  }

  /* the cache is consulted BEFORE the breaker: a cached answer opens no
   * socket, so it must be served even mid-cool-down (v0.7.12 review fix) */
  const opts = (msg.options && typeof msg.options === "object") ? msg.options : {};
  let clean = null;
  try {
    clean = RELAY.cleanOptions(opts);          // same string that goes on the wire
  } catch (e) {
    METRICS.record(laneName, 0, 0, e.code || "blocked");
    return Promise.resolve(failure(0, e.code || "blocked", e.message, 0, laneName));
  }
  const isSolvePost = laneName === "solve" &&
    clean.method === "POST" &&
    /^\/solve\/?$/.test(new URL(check.url).pathname);
  /* key on the CLEANED body (post-truncation), so key and wire request can
   * never diverge on a falsy or over-long body */
  const cacheKey = isSolvePost ? solveCacheKey(check.url, clean.body != null ? String(clean.body) : "") : null;
  if (cacheKey) {
    const hit = CACHE.get(cacheKey);
    if (hit != null) {
      METRICS.record(laneName, 0, Date.now() - t0, null);
      return Promise.resolve({
        ok: true, status: 200, body: hit, ms: 0,
        qms: Date.now() - t0, lane: laneName, cached: true, cacheSize: CACHE.stats().size
      });
    }
  }

  /* the breaker gates only requests that will touch a socket */
  let stamp = null;
  try {
    stamp = BREAKER.gate();
  } catch (e) {
    METRICS.record(laneName, 0, 0, e.code);
    return Promise.resolve(failure(0, e.code, e.message, 0, laneName, e));
  }

  const timeoutMs = Number(msg.timeoutMs) || (laneName === "brain" ? 300000 : 8000);
  return lane.run(() => RELAY.fetchOnce(check.url, clean, timeoutMs)).then((r) => {
    BREAKER.ok(stamp);
    const total = Date.now() - t0;
    METRICS.record(laneName, r.ms, Math.max(0, total - r.ms), null);
    /* never cache an error: transport errors reject above; an HTTP 200 that
     * carries {"ok":false} is the server's honest refusal and is not cached
     * either, so a later retry can genuinely re-ask */
    let bodyOk = true;
    if (cacheKey) {
      try { const j = JSON.parse(r.body); bodyOk = !(j && j.ok === false); } catch (e) { bodyOk = false; }
      if (bodyOk) CACHE.put(cacheKey, r.body);
    }
    return {
      ok: true, status: r.status, body: r.body,
      ms: r.ms, qms: Math.max(0, total - r.ms), lane: laneName,
      cached: false, cacheSize: CACHE.stats().size
    };
  }, (e) => {
    BREAKER.fail(e);
    METRICS.record(laneName, (e && e.ms) || 0, 0, (e && e.code) || "refused");
    return failure(e && e.status, e && e.code, e && e.message, e && e.ms, laneName, e);
  });
}

/* ---- messages ----------------------------------------------------------- */

chrome.runtime.onMessage.addListener((msg, sender, sendResponse) => {
  if (!msg || typeof msg !== "object") return undefined;

  if (msg.type === "dlocal-lane") {
    ensureOffscreen().then((ok) => sendResponse({
      ok: !!ok,
      lane: "brain",
      reason: ok ? null : "offscreen unavailable"
    }));
    return true;
  }

  if (msg.type === "dlocal-metrics") {
    sendResponse({
      ok: true,
      lanes: { solve: LANE_SOLVE.stats(), brain: LANE_BRAIN.stats() },
      breaker: BREAKER.state(),
      relay: METRICS.summary(),
      cache: CACHE.stats()
    });
    return undefined;
  }

  if (msg.type === "dlocal-cache-clear") {
    sendResponse({ ok: true, cleared: CACHE.clear() });
    return undefined;
  }

  /* the offscreen document has been idle for three minutes and asks to be
   * released. It only asks when its own lane is empty. */
  if (msg.type === "dlocal-offscreen-idle") {
    if (!chrome.offscreen || typeof chrome.offscreen.closeDocument !== "function") {
      sendResponse({ ok: false });
      return undefined;
    }
    Promise.resolve(chrome.offscreen.closeDocument())
      .then(() => sendResponse({ ok: true }), () => sendResponse({ ok: false }));
    return true;
  }

  /* the offscreen document answers this one directly, so that a long model
   * answer is not tied to this worker's lifetime. Returning undefined here
   * leaves the message channel to that listener. */
  if (msg.type === "dlocal-brain") return undefined;

  if (msg.type !== "dlocal-fetch") return undefined;

  const laneName = msg.lane === "brain" ? "brain" : "solve";
  run(laneName, msg).then(sendResponse);
  return true;
});

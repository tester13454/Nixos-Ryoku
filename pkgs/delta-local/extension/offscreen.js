/* delta-local — offscreen brain lane (v0.7.12)
 *
 * A service worker is terminated when its fetch() has not answered within
 * 30 s (Chrome's documented MV3 rule), so a 27B model answer — routinely
 * 30–300 s on this machine — cannot live there. This document can: offscreen
 * documents have no idle timer, and the content script messages it DIRECTLY,
 * so the answer survives the service worker being recycled mid-generation.
 *
 * It handles one message type and one URL family:
 *
 *   dlocal-brain   POST/GET to /proxy/ollama* on an allowlisted loopback port
 *
 * The same lane/breaker/metrics core as the service worker is used, so a
 * dead llama-server fails fast here too. The document closes itself after
 * three idle minutes; the next brain call re-creates it.
 */

const RELAY = self.DLocalRelay;
const LANE = RELAY.lane("brain", 1, 16);
const BREAKER = RELAY.breaker(10000);

const IDLE_CLOSE_MS = 180000;
let idleTimer = null;

function touchIdle() {
  if (idleTimer) clearTimeout(idleTimer);
  idleTimer = setTimeout(() => {
    if (LANE.stats().running > 0 || LANE.stats().depth > 0) return touchIdle();
    /* Ask the service worker to close us: an offscreen document can be
     * closed reliably by the API that created it. If nobody answers we just
     * stay open — harmless, and the next call reuses us. */
    try {
      chrome.runtime.sendMessage({ type: "dlocal-offscreen-idle" }, () => {
        void chrome.runtime.lastError;
      });
    } catch (e) { /* extension is going away anyway */ }
  }, IDLE_CLOSE_MS);
}

function failure(status, code, error, ms, extra) {
  const out = { ok: false, status: status || 0, code: code || "refused",
    error: String(error || code || "brain relay failed"), ms: ms || 0, lane: "brain" };
  if (extra && extra.retryInMs != null) out.retryInMs = extra.retryInMs;
  return out;
}

chrome.runtime.onMessage.addListener((msg, sender, sendResponse) => {
  if (!msg || msg.type !== "dlocal-brain") return undefined;

  const t0 = Date.now();
  const check = RELAY.checkUrl(msg.url);
  /* this document exists for the model lane only: the allowlisted brain
   * surfaces are /proxy/ollama* (the solver's pipe to the bundled engine)
   * plus the model APIs themselves (/v1 on 20128 and 11434, /api on 11434).
   * Everything else — a /solve, a /health — belongs to the worker's lane. */
  let brainPath = false;
  if (check.ok) {
    const u = new URL(check.url);
    const port = Number(u.port || 80);
    const p = u.pathname;
    /* the enumerated model endpoints (relay-core PORT_PATHS) plus the
     * solver's own /proxy/ollama* pipe — never a wildcard */
    brainPath = /^\/proxy\/ollama(\/|$)/.test(p) || RELAY.isModelPath(p, port);
  }
  if (!check.ok || !brainPath) {
    sendResponse(failure(0, "blocked", check.ok ? "brain lane only serves the model endpoints" : check.error, 0));
    return undefined;
  }
  let stamp = null;
  try {
    stamp = BREAKER.gate();
  } catch (e) {
    sendResponse(failure(0, e.code, e.message, 0, e));
    return undefined;
  }

  touchIdle();
  const timeoutMs = Math.max(1000, Math.min(600000, Number(msg.timeoutMs) || 300000));
  LANE.run(() => RELAY.fetchOnce(check.url, msg.options, timeoutMs)).then((r) => {
    BREAKER.ok(stamp);
    const total = Date.now() - t0;
    touchIdle();
    sendResponse({
      ok: true, status: r.status, body: r.body,
      ms: r.ms, qms: Math.max(0, total - r.ms), lane: "brain"
    });
  }, (e) => {
    BREAKER.fail(e);
    touchIdle();
    sendResponse(failure(e && e.status, e && e.code, e && e.message, e && e.ms, e));
  });
  return true;   // keep the channel open for as long as the model needs
});

touchIdle();

/* delta-local — background relay (v0.4)
 *
 * The content script runs on https://www.deltamath.com and friends. A
 * loopback LLM gateway (OmniRoute on 127.0.0.1:20128, Ollama on
 * 127.0.0.1:11434) is a different origin, so a page-context fetch can be
 * blocked by CORS. This worker holds the host permission and relays the
 * request for the content script.
 *
 * It is a dumb pipe: the URL and method come from the extension itself, the
 * body is forwarded verbatim, and the response goes straight back. Nothing
 * is logged, stored, or sent anywhere else.
 */
const ALLOWED_HOSTS = ["127.0.0.1", "localhost", "[::1]"];

function isAllowed(url) {
  try {
    const u = new URL(url);
    if (u.protocol !== "http:" && u.protocol !== "https:") return false;
    return ALLOWED_HOSTS.includes(u.hostname);
  } catch (e) {
    return false;
  }
}

chrome.runtime.onMessage.addListener((msg, sender, sendResponse) => {
  if (!msg || msg.type !== "dlocal-fetch") return undefined;
  if (!isAllowed(msg.url)) {
    sendResponse({ ok: false, status: 0, error: "blocked host" });
    return undefined;
  }
  (async () => {
    try {
      const res = await fetch(msg.url, msg.options || {});
      const body = await res.text();
      sendResponse({ ok: res.ok, status: res.status, body });
    } catch (e) {
      sendResponse({ ok: false, status: 0, error: String((e && e.message) || e) });
    }
  })();
  return true;
});

/* ============================================================================
 * delta-local.js — Local multi-platform research assistant
 * v0.6.0 — the three-tier truth stack
 * ----------------------------------------------------------------------------
 * RESEARCH TOOL. No server, no account upload, no fingerprinting, no third party.
 * Everything runs in YOUR browser with YOUR session.
 *
 * ARCHITECTURAL INVARIANT (v0.2 → v0.6):
 *   The content script NEVER dispatches synthetic events to the page and NEVER
 *   moves the mouse. It reads the DOM, the client store, and its own
 *   network payloads, renders its own panel, and paces the human with a
 *   timer — every keydown/mousemove the page sees is genuinely human.
 *   (Opt-in exceptions, both visible to the user: the focus guard for
 *   anti-cheat platforms only *withholds* visibility events; the optional
 *   fill setting writes a shown value into a form field; the explicit
 *   reveal button submits the platform's own give-up request.)
 *
 * THE RULE OF v0.6 (tiers):
 *   The CORRECT ANSWER comes from tier 1 (the platform's own local payload,
 *   now including values harvested from its worked-solution lines) or tier 2
 *   (exact local math on the loopback SymPy solver — never an LLM).
 *   Tier 3 (the local model) answers ONLY what tier 2 can never do —
 *   graph-reading and free-form interpretation — is always badged as a
 *   model answer in the HUD, and faces the same platform oracle as every
 *   other tier through the trust flywheel (two disagreements hide a tier
 *   for that skill; one agreement clears one). The local model still never
 *   answers where tier 1 or tier 2 can.
 *
 * Origin/inspiration (public sources):
 *  - schoolcheats.net extension analysis (session replays from server side)
 *  - lol2232/deltahack  (history/lines_encode AES blobs, key = problem _id)
 *  - DxltaMath/DMIx + Nil3 (main.js interception concepts)
 *  - Khan Academy: correct answers inside client item payloads (Khan-Bot)
 *  - ading2210/edpuzzle-answers (media API exposes choices[].isCorrect)
 *  - gbaranski/quizizz-cheat (game payloads reachable from the page session)
 * ============================================================================
 */
(function () {
  "use strict";

  if (window.__deltaLocal) return;
  window.__deltaLocal = true;

  /* ======================================================================
   * CONFIG — every realism dial lives here
   * ==================================================================== */
  var CFG = {
    version: "0.7.15",
    T0: 34,                 // base median read time (seconds)
    SIGMA: 0.46,            // log-space residual sd
    SIGMA_DRIFT: 0.13,      // per-assignment sd jitter (anti-fingerprint)
    STUCK_RATE: 0.07,       // p(problem is a stuck episode)
    WARMUP_MULT: 1.30,
    FATIGUE_MULT: 1.12,
    FLOOR: 0.80,            // never below
    KAPPA: 14,              // beta concentration (spread dial)
    PERFECT_RATE: 0.14,
    HINT_RATE: 0.40,
    MIN_SEC: 8,
    MAX_SEC_MULT: 8,
    ENTRY_PAD: 1.25,
    RATE_DEFAULT: 4.1,      // chars/sec cold start
    DWELL_MU: Math.log(4.5),
    DWELL_SIG: 0.5,
    MODE: "compressed",
    MODE_LAMBDA: { realistic: 1.0, compressed: 0.58, turbo: 0.30 },
    DRIFT_TRIGGER: 0.25,
    MAX_OBS: 600
  };

  /* Build-time defaults for the solver server (v0.5). The NixOS module
   * rewrites this single line so a declaratively configured machine points
   * at the loopback port it declared; the Solver tab overrides both. */
  var SOLVER_DEFAULTS = {"enabled":true,"baseUrl":"http://127.0.0.1:20130"};

  /* ======================================================================
   * STYLE
   * ---------------------------------------------------------------------
   * v0.4 note: the old stylesheet ended with `#dlocal-root * { all: initial }`.
   * That reset every descendant's `display` back to `inline`, which is why
   * the panel overlapped itself (Image 1). The reset is now TARGETED: only
   * form controls are reset, and every layout element keeps its own
   * display rule.
   *
   * v0.4.1: ONE card. The old side panel (#dlocal-root) and the HUD were
   * two floating bars competing for attention; the panel now lives INSIDE
   * the HUD card and is revealed by the ⌄ toggle in the card header.
   * ==================================================================== */
  var STYLE = [
    "/* delta-local styles */",
    "#dlocal-root, #dlocal-root * { box-sizing: border-box; font-family: system-ui, sans-serif; font-size: 13px; color: #e5e7eb; }",
    "#dlocal-root button, #dlocal-root input, #dlocal-root select, #dlocal-root textarea { all: unset; box-sizing: border-box; font: inherit; color: inherit; }",
    "#dlocal-hud, #dlocal-hud * { box-sizing: border-box; font-family: system-ui, sans-serif; font-size: 10px; color: #cbd5e1; }",
    "/* v0.4.2: the card sits on the LEFT by default (DeltaMath's answer area is",
    "   bottom-right) and its empty areas are click-through, so it can never",
    "   block the platform's own buttons — the thing that made Playwright's",
    "   clicks miss the Submit button during live testing. */",
    "#dlocal-hud { position: fixed; left: 16px; bottom: 16px; width: 340px; max-height: calc(100vh - 32px); z-index: 2147483645; display: block; background: #0f172a; border: 1px solid #1e293b; border-radius: 12px; overflow: hidden auto; color-scheme: dark; box-shadow: 0 12px 30px rgba(0,0,0,.45); pointer-events: none; }",
    "#dlocal-hud .hud-bar, #dlocal-hud .hud-ansrow > *, #dlocal-hud .hud-strip .hud-pill, #dlocal-hud .hud-sol, #dlocal-hud .hud-learnbox, #dlocal-hud .hud-panel, #dlocal-hud .dlocal-pane, #dlocal-hud .dlocal-log { pointer-events: auto; }",
    "#dlocal-hud.dlocal-hud-hidden { display: none; }",
    "/* v0.7.1: a hidden card must stay recoverable — the little Δ chip sits",
    "   at the bottom-left and brings the card back with one click. Without",
    "   it, hiding the card (alt+H or ×) looked like the extension was",
    "   broken after the next reload. */",
    "#dlocal-peek { position: fixed; left: 16px; bottom: 16px; z-index: 2147483645; display: none; width: 34px; height: 34px; border-radius: 50%; background: #0f172a; border: 1px solid #1e293b; color: #94a3b8; font: 600 15px/32px system-ui, sans-serif; text-align: center; cursor: pointer; box-shadow: 0 8px 20px rgba(0,0,0,.4); pointer-events: auto; opacity: .85; }",
    "#dlocal-peek:hover { color: #f1f5f9; opacity: 1; }",
    "#dlocal-peek.dlocal-peek-on { display: block; }",
    "#dlocal-hud.dlocal-hud-stealth { width: 210px; opacity: .55; }",
    "#dlocal-hud.dlocal-hud-stealth .hud-hideable { display: none; }",
    "#dlocal-hud .hud-bar { display: flex; align-items: center; gap: 7px; padding: 9px 11px; border-bottom: 1px solid #1e293b; cursor: grab; user-select: none; position: sticky; top: 0; background: #0f172a; z-index: 2; }",
    "#dlocal-hud .hud-dot { display: block; width: 8px; height: 8px; border-radius: 50%; background: #f59e0b; flex: none; }",
    "#dlocal-hud .hud-title { color: #f1f5f9; font-weight: 500; font-size: 11.5px; }",
    "#dlocal-hud .hud-phase { display: block; font-size: 9.5px; padding: 1.5px 6px; border-radius: 20px; background: #422006; color: #fbbf24; border: 1px solid #78350f; }",
    "#dlocal-hud .hud-x { margin-left: auto; color: #64748b; font-size: 11px; cursor: pointer; padding: 0 2px; }",
    "#dlocal-hud .hud-toggle { color: #64748b; font-size: 11px; cursor: pointer; padding: 0 2px; }",
    "#dlocal-hud .hud-id { display: flex; align-items: center; gap: 6px; padding: 6px 11px; background: #111c33; font-size: 9.5px; color: #64748b; }",
    "#dlocal-hud .hud-q { font-family: ui-monospace, Menlo, monospace; color: #94a3b8; }",
    "#dlocal-hud .hud-prog { display: block; width: 52px; height: 3px; background: #1e293b; border-radius: 2px; overflow: hidden; }",
    "#dlocal-hud .hud-prog i { display: block; height: 3px; width: 0%; background: #3b82f6; }",
    "#dlocal-hud .hud-tier { margin-left: auto; padding: 1.5px 6px; border-radius: 4px; background: #1e293b; color: #cbd5e1; font-size: 9.5px; }",
    "#dlocal-hud .hud-ans { display: block; padding: 11px 11px 0; }",
    "#dlocal-hud .hud-label { display: flex; align-items: center; gap: 6px; font-size: 9px; color: #64748b; letter-spacing: .06em; }",
    "#dlocal-hud .hud-badge { display: block; padding: 1.5px 6px; border-radius: 4px; background: #052e16; color: #4ade80; font-size: 9px; letter-spacing: 0; }",
    "#dlocal-hud .hud-badge.warn { background: #422006; color: #fbbf24; }",
    "#dlocal-hud .hud-badge.neutral { background: #1e293b; color: #94a3b8; }",
    "#dlocal-hud .hud-ansrow { display: block; margin-top: 6px; gap: 9px; }",
    "#dlocal-hud .hud-val { font-family: ui-monospace, Menlo, monospace; font-size: 14px; color: #ffffff; letter-spacing: .02em; overflow-wrap: anywhere; white-space: pre-wrap; }",
    "#dlocal-hud .hud-val.none { color: #94a3b8; font-size: 11px; }",
    "/* v0.7.2: the answer is READ as math - raised exponents, stacked",
    "   fractions, a bar over the radical, real minus signs. */",
    "#dlocal-hud .hud-val sup { font-size: .68em; line-height: 0; vertical-align: super; }",
    "#dlocal-hud .hud-val sub { font-size: .68em; line-height: 0; vertical-align: sub; }",
    "#dlocal-hud .dlocal-frac { display: inline-flex; flex-direction: column; vertical-align: middle; text-align: center; margin: 0 3px; line-height: 1.15; }",
    "#dlocal-hud .dlocal-frac-n { border-bottom: 1px solid currentColor; padding: 0 3px; }",
    "#dlocal-hud .dlocal-frac-d { padding: 0 3px; }",
    "#dlocal-hud .dlocal-rad { margin-right: 1px; }",
    "#dlocal-hud .dlocal-rad-body { border-top: 1px solid currentColor; padding: 0 1px; }",
    "#dlocal-hud .hud-copy, #dlocal-hud .hud-learn, #dlocal-hud .hud-fetch, #dlocal-hud .hud-reveal { display: inline-block; font-size: 9px; border: 1px solid #334155; border-radius: 5px; padding: 2px 7px; color: #94a3b8; cursor: pointer; margin: 3px 6px 3px 0; }",
    "#dlocal-hud .hud-learn { color: #7dd3fc; border-color: #334155; }",
    "#dlocal-hud .hud-fetch { color: #fbbf24; border-color: #334155; }",
    "#dlocal-hud .hud-reveal { color: #fca5a5; background: #3b1116; border-color: #7f1d1d; }",
    "#dlocal-hud .hud-fmt { display: block; font-size: 9.5px; color: #64748b; margin-top: 6px; line-height: 1.6; }",
    "#dlocal-hud .hud-alt { color: #94a3b8; font-family: ui-monospace, Menlo, monospace; }",
    "#dlocal-hud .hud-plan { display: block; margin: 10px 11px 0; padding: 6px 8px; border-radius: 6px; background: #111c33; border-left: 2px solid #22c55e; font-size: 10px; }",
    "#dlocal-hud .hud-plan.miss { border-left-color: #f87171; }",
    "#dlocal-hud .hud-timer { display: block; margin: 8px 11px 0; background: #111c33; border-radius: 8px; padding: 8px; }",
    "#dlocal-hud .hud-trow { display: flex; justify-content: space-between; align-items: baseline; }",
    "#dlocal-hud .hud-tlabel { font-size: 9px; color: #64748b; letter-spacing: .06em; }",
    "#dlocal-hud .hud-tval { font-family: ui-monospace, Menlo, monospace; font-size: 13px; color: #ffffff; font-variant-numeric: tabular-nums; }",
    "#dlocal-hud .hud-tbar { display: block; height: 3px; background: #1e293b; border-radius: 2px; margin-top: 7px; overflow: hidden; }",
    "#dlocal-hud .hud-tbar i { display: block; height: 3px; width: 0%; background: #f59e0b; }",
    "#dlocal-hud .hud-thint { display: block; font-size: 9.5px; color: #94a3b8; margin-top: 6px; }",
    "#dlocal-hud .hud-next { display: block; font-size: 9.5px; color: #64748b; margin-top: 3px; }",
    "#dlocal-hud .hud-pace { display: flex; align-items: center; gap: 7px; margin: 8px 11px 0; background: #111c33; border-radius: 8px; padding: 7px 9px; font-size: 10px; }",
    "#dlocal-hud .hud-pdot { display: block; width: 6px; height: 6px; border-radius: 50%; background: #22c55e; flex: none; }",
    "#dlocal-hud .hud-drift { margin-left: auto; font-family: ui-monospace, Menlo, monospace; color: #94a3b8; font-size: 10px; }",
    "#dlocal-hud .hud-strip { display: flex; gap: 5px; padding: 10px 11px 0; flex-wrap: wrap; }",
    "#dlocal-hud .hud-pill { display: block; background: #1e293b; border-radius: 4px; padding: 2.5px 7px; color: #94a3b8; font-size: 9.5px; }",
    "#dlocal-hud .hud-pill.warn { background: #422006; color: #fbbf24; }",
    "#dlocal-hud .hud-pill.ok { background: #052e16; color: #4ade80; }",
    "#dlocal-hud .hud-sol { display: none; margin: 9px 11px 0; padding: 8px; background: #111c33; border-radius: 8px; border-left: 2px solid #38bdf8; font-size: 10px; color: #cbd5e1; max-height: 150px; overflow: auto; white-space: pre-wrap; }",
    "#dlocal-hud .hud-sol.open { display: block; }",
    "#dlocal-hud .hud-learnbox { display: none; margin: 9px 11px 0; padding: 9px; background: #111c33; border-radius: 8px; border-left: 2px solid #a78bfa; font-size: 10.5px; color: #cbd5e1; max-height: 190px; overflow: auto; white-space: pre-wrap; }",
    "#dlocal-hud .hud-learnbox.open { display: block; }",
    "#dlocal-hud .hud-foot { display: flex; gap: 9px; padding: 10px 11px; margin-top: 10px; border-top: 1px solid #1e293b; font-size: 9.5px; color: #64748b; }",
    "#dlocal-hud .hud-foot span.r { margin-left: auto; color: #60a5fa; }",
    "#dlocal-hud .hud-skel { display: block; font-size: 10px; color: #64748b; padding: 4px 0; }",
    "#dlocal-hud .hud-panel { display: none; border-top: 1px solid #1e293b; }",
    "#dlocal-hud .hud-panel.open { display: block; }",
    "#dlocal-hud.hud-idle .hud-timer, #dlocal-hud.hud-idle .hud-pace, #dlocal-hud.hud-idle .hud-plan, #dlocal-hud.hud-idle .hud-strip, #dlocal-hud.hud-idle .hud-learnbox { display: none; }",
    "#dlocal-hud.hud-idle .hud-val { color: #94a3b8; font-size: 15px; }",

    /* ---- the panel now lives inside the HUD card ---- */
    "#dlocal-root { display: block; width: auto; max-width: none; height: auto; max-height: none; position: static; background: transparent; border: 0; border-radius: 0; box-shadow: none; overflow: visible; }",
    "#dlocal-root.dlocal-hidden { display: none; }",
    "#dlocal-root .dlocal-bar { display: none; }",
    "#dlocal-root .dlocal-body { display: block; min-height: 0; overflow: visible; }",
    "#dlocal-root .dlocal-tabs { display: flex; border-bottom: 1px solid #1e293b; flex: none; overflow-x: auto; }",
    "#dlocal-root .dlocal-tab { flex: 1 0 auto; text-align: center; padding: 7px 8px; cursor: pointer; color: #94a3b8; user-select: none; font-size: 11px; white-space: nowrap; }",
    "#dlocal-root .dlocal-tab.active { color: #7dd3fc; border-bottom: 2px solid #7dd3fc; }",
    "#dlocal-root .dlocal-pane { display: none; padding: 10px 11px; overflow: auto; flex: 1; min-height: 0; max-height: 46vh; }",
    "#dlocal-root button.dlocal-btn { display: block; width: 100%; padding: 8px 10px; margin: 6px 0; text-align: center; background: #1d2333; border: 1px solid #333a52; border-radius: 8px; color: #e5e7eb; cursor: pointer; font: 13px system-ui; }",
    "#dlocal-root button.dlocal-btn:hover { background: #262e44; }",
    "#dlocal-root button.dlocal-btn.primary { background: #0b3b5c; border-color: #0ea5e9; color: #bae6fd; }",
    "#dlocal-root button.dlocal-btn.danger { background: #3b1116; border-color: #7f1d1d; color: #fca5a5; }",
    "#dlocal-root button.dlocal-btn:disabled { opacity: .5; cursor: default; }",
    "#dlocal-root input.dlocal-in, #dlocal-root textarea.dlocal-in, #dlocal-root select.dlocal-in { display: block; width: 100%; padding: 8px 10px; margin: 4px 0 10px 0; background: #11141f; border: 1px solid #333a52; border-radius: 8px; color: #e5e7eb; font: 13px ui-monospace, monospace; }",
    "#dlocal-root label.dlocal-label { display: block; color: #94a3b8; margin-top: 8px; }",
    "#dlocal-root .dlocal-card { display: block; background: #11141f; border: 1px solid #262b3d; border-radius: 10px; padding: 10px; margin: 8px 0; }",
    "#dlocal-root .dlocal-card h4 { display: block; margin: 0 0 6px 0; color: #7dd3fc; font-size: 13px; font-weight: 700; }",
    "#dlocal-root .dlocal-card .dlocal-sub { display: block; color: #94a3b8; font-size: 12px; }",
    "#dlocal-root .dlocal-answer { display: block; font-size: 15px; color: #86efac; word-break: break-word; }",
    "#dlocal-root .dlocal-steps { display: block; color: #cbd5e1; font-size: 12px; white-space: pre-wrap; }",
    "#dlocal-root .dlocal-log { display: block; font: 11px ui-monospace, monospace; color: #64748b; white-space: pre-wrap; max-height: 110px; overflow: auto; background: #0d101a; border-top: 1px solid #1e293b; padding: 8px 12px; }",
    "#dlocal-root .dlocal-err { color: #fca5a5; }",
    "#dlocal-root .dlocal-ok { color: #86efac; }",
    "#dlocal-root .dlocal-warn { color: #fbbf24; }",
    "#dlocal-root code { font-family: ui-monospace, monospace; color: #fbbf24; }",
    "#dlocal-root table.dlocal-tbl { display: table; width: 100%; border-collapse: collapse; font-size: 11px; }",
    "#dlocal-root table.dlocal-tbl td, #dlocal-root table.dlocal-tbl th { padding: 4px 3px; border-bottom: 1px solid #1c2233; text-align: left; }",
    "#dlocal-root table.dlocal-tbl th { color: #64748b; font-weight: 400; }",
    "#dlocal-root .dlocal-pass { color: #4ade80; }",
    "#dlocal-root .dlocal-watch { color: #fbbf24; }",
    "#dlocal-root .dlocal-fail { color: #f87171; }",
    "#dlocal-root .dlocal-row { display: flex; align-items: center; gap: 8px; margin: 6px 0; }",
    "#dlocal-root .dlocal-toggle { display: inline-block; width: 34px; height: 18px; border-radius: 10px; background: #333a52; position: relative; cursor: pointer; vertical-align: middle; flex: none; }",
    "#dlocal-root .dlocal-toggle.on { background: #0ea5e9; }",
    "#dlocal-root .dlocal-toggle i { position: absolute; top: 2px; left: 2px; width: 14px; height: 14px; border-radius: 50%; background: #e5e7eb; display: block; transition: left .12s; }",
    "#dlocal-root .dlocal-toggle.on i { left: 18px; }",

    /* ---- v0.7 debug trace tab ---- */
    "#dlocal-root .dlocal-dbg-list { display: block; max-height: 34vh; overflow: auto; }",
    "#dlocal-root .dlocal-dbg-ev { display: block; font: 10.5px ui-monospace, monospace; padding: 3px 0; border-bottom: 1px solid #1c2233; white-space: pre-wrap; overflow-wrap: anywhere; }",
    "#dlocal-root .dlocal-dbg-ev.debug { color: #64748b; }",
    "#dlocal-root .dlocal-dbg-ev.info { color: #93c5fd; }",
    "#dlocal-root .dlocal-dbg-ev.warn { color: #fbbf24; }",
    "#dlocal-root .dlocal-dbg-ev.error { color: #f87171; }",
    "#dlocal-root .dlocal-dbg-body { display: block; font: 10px ui-monospace, monospace; background: #0d101a; border: 1px solid #1c2233; border-radius: 6px; padding: 6px; max-height: 220px; overflow: auto; white-space: pre-wrap; margin: 4px 0 10px; }",
    "#dlocal-root .dlocal-row select.dlocal-in, #dlocal-root .dlocal-row input.dlocal-in { display: inline-block; width: auto; flex: 1 1 0; min-width: 0; margin: 0; }",
    "#dlocal-root .dlocal-row button.dlocal-btn { width: auto; flex: 1 1 0; margin: 0; padding: 6px 8px; font-size: 12px; }"
  ].join("\n");

  /* ======================================================================
   * UTILS
   * ==================================================================== */
  function esc(s) {
    return String(s == null ? "" : s)
      .replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;");
  }

  /* ---- math rendering for reading ---------------------------------------
   * The card shows the answer the way it is meant to be read: exponents
   * raised, fractions stacked, radicals with their bar, Greek letters and
   * multiplication dots. The raw text is never touched - the copy button
   * still hands out exactly what the platform expects. */
  var MATH_SYMS = {
    pi: "\u03c0", theta: "\u03b8", alpha: "\u03b1", beta: "\u03b2", gamma: "\u03b3",
    delta: "\u03b4", lambda: "\u03bb", mu: "\u03bc", sigma: "\u03c3", omega: "\u03c9",
    phi: "\u03c6", rho: "\u03c1", epsilon: "\u03b5", tau: "\u03c4", ell: "\u2113",
    infty: "\u221e", leq: "\u2264", geq: "\u2265", neq: "\u2260", approx: "\u2248",
    equiv: "\u2261", pm: "\u00b1", mp: "\u2213", cdot: "\u00b7", times: "\u00d7",
    div: "\u00f7", langle: "\u27e8", rangle: "\u27e9", lfloor: "\u230a", rfloor: "\u230b",
    lceil: "\u2308", rceil: "\u2309", degree: "\u00b0", cup: "\u222a", cap: "\u2229",
    in: "\u2208", subset: "\u2282", subset2: "\u2286", oplus: "\u2295", lbrace: "{",
    rbrace: "}", left: "", right: "",
    /* arrows and relations the platform's own answers use */
    rightarrow: "\u2192", to: "\u2192", Rightarrow: "\u21d2", longrightarrow: "\u27f6",
    leftarrow: "\u2190", gets: "\u2190", Leftarrow: "\u21d0", longleftarrow: "\u27f5",
    leftrightarrow: "\u2194", Leftrightarrow: "\u21d4", updownarrow: "\u2195",
    le: "\u2264", ge: "\u2265", ne: "\u2260", ll: "\u226a", gg: "\u226b",
    cong: "\u2245", sim: "\u223c", simeq: "\u2243", approxeq: "\u2248",
    propto: "\u221d", therefore: "\u2234", because: "\u2235", prime: "\u2032",
    /* shapes */
    angle: "\u2220", triangle: "\u25b3", circ: "\u00b0", perp: "\u22a5",
    parallel: "\u2225", partial: "\u2202", nabla: "\u2207", forall: "\u2200",
    exists: "\u2203", emptyset: "\u2205", varnothing: "\u2205", lnot: "\u00ac",
    ldot: "\u00b7", bullet: "\u2022", star: "\u22c6", ast: "\u2217",
    newline: "\n", linebreak: "\n", cr: "\n", hspace: " ", vspace: " ",
    /* spacing and punctuation LaTeX uses as commands */
    quad: " ", qquad: " ", ",": " ", ";": " ", "!": "", ":": " ", " ": " "
  };

  function mathHtml(s) {
    var fracs = [];
    var x = String(s == null ? "" : s);
    var NUL = "\u0000";
    try {
      /* fractions and radicals first - they carry nested groups */
      x = x.replace(/\\frac\s*\{([^{}]*)\}\s*\{([^{}]*)\}/g, function (m, a, b) {
        fracs.push([a, b]);
        return NUL + "F" + (fracs.length - 1) + NUL;
      });
      x = x.replace(/\\sqrt\s*\{([^{}]*)\}/g, function (m, a) { return NUL + "S" + a + NUL; });
      x = x.replace(/\\sqrt\s*([A-Za-z0-9])/g, function (m, a) { return NUL + "S" + a + NUL; });
      x = x.replace(/\\text\s*\{([^{}]*)\}/g, "$1");
      x = x.replace(/\\mathrm\s*\{([^{}]*)\}/g, "$1");
      /* LaTeX structure that carries no meaning for the reader */
      x = x.replace(/\\begin\s*\{[^{}]*\}/g, "").replace(/\\end\s*\{[^{}]*\}/g, "");
      x = x.replace(/\\\(|\\\)|\\\[|\\\]/g, "");
      /* escaped literals and the size modifiers (never "\rightarrow"!) */
      x = x.replace(/\\([%&$_#{}])/g, "$1");
      x = x.replace(/\\(?:left|right)(?![a-zA-Z])\s*/g, "");
      x = x.replace(/\\\\/g, "\n");
      x = x.replace(/\\ /g, " ");
      x = x.replace(/~+/g, " ");
      x = x.replace(/\\(cdot|times)/g, "*");
      x = x.replace(/\\([a-zA-Z]+)/g, function (m, n) {
        return MATH_SYMS[n] !== undefined ? MATH_SYMS[n] : n;
      });
      /* "$x$" is math mode, not money - unwrap only pairs that really look
       * like math (a LaTeX command, an operator, a single variable) */
      var looksMath = function (a) {
        if (/\\[a-zA-Z]+/.test(a)) return true;
        if (/[a-zA-Z0-9]\s*[+\-*/^_=<>]\s*[a-zA-Z0-9]/.test(a)) return true;
        if (/^[a-zA-Z]\d?$/.test(String(a).trim())) return true;
        return false;
      };
      x = x.replace(/^\s*\$\$?([\s\S]*?)\$\$?\s*$/, function (m, a) {
        return looksMath(a) ? a : m;
      });
      x = x.replace(/\$([^$]*)\$/g, function (m, a) {
        return looksMath(a) ? a : m;
      });
      x = x.replace(/\u221a\s*\{([^{}]*)\}/g, function (m, a) { return NUL + "S" + a + NUL; });
      x = x.replace(/sqrt\(([^()]*)\)/g, function (m, a) { return NUL + "S" + a + NUL; });
      x = x.replace(/[{}]/g, "");
    } catch (e) {}
    x = esc(x);
    /* exponents and subscripts */
    x = x.replace(/\^\s*(\(?-?\d+\)?)/g, "<sup>$1</sup>");
    x = x.replace(/_\s*(\(?-?[A-Za-z0-9]+\)?)/g, "<sub>$1</sub>");
    /* multiplication dot. The MINUS stays ASCII on purpose: the platform's
     * own answer box does not accept the typographic one, and the card is
     * often copied straight from the screen. */
    x = x.replace(/\*/g, "\u00b7");
    /* line breaks the platform's answers use ("\newline", "\\") */
    x = x.replace(/\r?\n/g, "<br>");
    /* restore the protected pieces */
    x = x.replace(new RegExp(NUL + "S([^" + NUL + "]*)" + NUL, "g"), function (m, a) {
      return '<span class="dlocal-rad">\u221a</span><span class="dlocal-rad-body">' + a + "</span>";
    });
    x = x.replace(new RegExp(NUL + "F(\\d+)" + NUL, "g"), function (m, i) {
      var f = fracs[+i] || ["", ""];
      return '<span class="dlocal-frac"><span class="dlocal-frac-n">' + mathHtml(f[0]) +
        '</span><span class="dlocal-frac-d">' + mathHtml(f[1]) + "</span></span>";
    });
    return x;
  }

  function clamp(v, lo, hi) { return v < lo ? lo : v > hi ? hi : v; }
  function now() { return Date.now(); }
  function safeParse(t) { try { return JSON.parse(t); } catch (e) { return null; } }

  /* v0.7.12 — DOM namespace hygiene. Every element the extension renders
   * lives inside ONE closed shadow root (see ensureHud in 65_timer_hud.js),
   * so the page's querySelector/querySelectorAll("*"), CSS and
   * MutationObservers never see our ids, classes or data-* attributes — the
   * only light-DOM trace is a single empty host element. hudQ() is the only
   * way to reach our own UI; the page document is never queried for it. */
  function hudRoot() {
    try { return (state && state.hudRoot) || null; } catch (e) { return null; }
  }
  function hudQ(id) {
    var r = hudRoot();
    if (r && typeof r.getElementById === "function") {
      var el = r.getElementById(id);
      if (el) return el;
      return null;                 // the shadow root exists: nothing outside it
    }
    return document.getElementById(id);   // no shadow root yet (first paint)
  }

  function hash(str) {
    var h = 2166136261 >>> 0;
    for (var i = 0; i < str.length; i++) {
      h ^= str.charCodeAt(i);
      h = Math.imul(h, 16777619) >>> 0;
    }
    return h >>> 0;
  }

  function mulberry32(a) {
    return function () {
      a |= 0; a = (a + 0x6D2B79F5) | 0;
      var t = Math.imul(a ^ (a >>> 15), 1 | a);
      t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
      return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
    };
  }
  function rngNormal(rng) {
    var u = 0, v = 0;
    while (u === 0) u = rng();
    while (v === 0) v = rng();
    return Math.sqrt(-2 * Math.log(u)) * Math.cos(2 * Math.PI * v);
  }
  function rngLogNormal(rng, mu, sigma) { return Math.exp(mu + sigma * rngNormal(rng)); }
  function rngGamma(rng, shape) {
    if (shape < 1) return rngGamma(rng, shape + 1) * Math.pow(rng(), 1 / shape);
    var d = shape - 1 / 3, c = 1 / Math.sqrt(9 * d);
    for (;;) {
      var x, v;
      do { x = rngNormal(rng); v = 1 + c * x; } while (v <= 0);
      v = v * v * v;
      var u = rng();
      if (u < 1 - 0.0331 * x * x * x * x) return d * v;
      if (Math.log(u) < 0.5 * x * x + d * (1 - v + Math.log(v))) return d * v;
    }
  }
  function rngBeta(rng, a, b) {
    var g1 = rngGamma(rng, a), g2 = rngGamma(rng, b);
    return g1 / (g1 + g2);
  }
  function rngPick(rng, arr) { return arr[Math.floor(rng() * arr.length) % arr.length]; }

  /* ---- stats ---- */
  function mean(a) { return a.reduce(function (x, y) { return x + y; }, 0) / (a.length || 1); }
  function sd(a) {
    if (a.length < 2) return 0;
    var m = mean(a);
    return Math.sqrt(a.reduce(function (s, v) { return s + (v - m) * (v - m); }, 0) / (a.length - 1));
  }
  function kurtosis(a) {
    if (a.length < 4) return 0;
    var m = mean(a), s = sd(a);
    if (!s) return 0;
    return a.reduce(function (k, v) { var z = (v - m) / s; return k + z * z * z * z; }, 0) / a.length - 3;
  }
  function autocorr(a, lag) {
    if (a.length < lag + 3) return 0;
    var m = mean(a);
    var num = 0, den = 0;
    for (var i = 0; i < a.length; i++) {
      den += (a[i] - m) * (a[i] - m);
      if (i + lag < a.length) num += (a[i] - m) * (a[i + lag] - m);
    }
    return den ? num / den : 0;
  }
  function pearson(x, y) {
    var n = Math.min(x.length, y.length);
    if (n < 3) return 0;
    var mx = mean(x.slice(0, n)), my = mean(y.slice(0, n));
    var num = 0, dx = 0, dy = 0;
    for (var i = 0; i < n; i++) {
      num += (x[i] - mx) * (y[i] - my);
      dx += (x[i] - mx) * (x[i] - mx);
      dy += (y[i] - my) * (y[i] - my);
    }
    return (dx && dy) ? num / Math.sqrt(dx * dy) : 0;
  }
  function ksStatistic(a, b) {
    if (!a.length || !b.length) return { D: 0, p: 1 };
    var A = a.slice().sort(function (x, y) { return x - y; });
    var B = b.slice().sort(function (x, y) { return x - y; });
    var i = 0, j = 0, D = 0;
    while (i < A.length && j < B.length) {
      if (A[i] <= B[j]) i++; else j++;
      D = Math.max(D, Math.abs(i / A.length - j / B.length));
    }
    var ne = A.length * B.length / (A.length + B.length);
    var lam = (Math.sqrt(ne) + 0.12 + 0.11 / Math.sqrt(ne)) * D;
    var p = 2 * (Math.exp(-2 * lam * lam) - Math.exp(-8 * lam * lam) + Math.exp(-18 * lam * lam));
    return { D: D, p: clamp(p, 0, 1) };
  }

  /* ======================================================================
   * SETTINGS + PERSISTENCE (extension storage when the runtime is present —
   * the page's localStorage is only the one-time migration source, then
   * erased; see the v0.7.12 block below)
   * ---------------------------------------------------------------------
   * v0.5 M1: every key is namespaced by the signed-in user id, so several
   * people can use the same browser profile without mixing calibration,
   * residuals or solver trust. Pre-0.5.0 keys migrate once to the first
   * real (signed-in) uid, then the legacy key is removed so nobody else
   * inherits it.
   * ==================================================================== */
  function storeUid() {
    try {
      var u = JSON.parse(localStorage.getItem("user") || "null");
      if (u && u._id != null && u._id !== "") return String(u._id);
      var t = localStorage.getItem("id_token");
      if (t) {
        var p = String(t).split(".")[1];
        if (p) {
          p = p.replace(/-/g, "+").replace(/_/g, "/");
          while (p.length % 4) p += "=";
          var j = JSON.parse(atob(p));
          if (j.sub != null && j.sub !== "") return String(j.sub);
        }
      }
    } catch (e) {}
    return "anon";
  }
  function nsKey(k) { return k + ":" + storeUid(); }

  /* =====================================================================
   * v0.7.12 — STORAGE ISOLATION. A content script's localStorage IS the host
   * page's storage area: any script on the platform origin can read every key
   * we write there (settings incl. the brain API key, the School Cheats
   * bridge key, the persisted debug trace). Chrome documents this. So when
   * the extension runtime is present, our keys live in chrome.storage.local
   * (extension-only, not exposed to the page) and the page's localStorage is
   * used only as the one-time MIGRATION source, then erased.
   *
   * Reads stay synchronous through an in-memory mirror that is seeded from
   * localStorage at boot and hydrated from chrome.storage.local as soon as
   * the async load returns (the two copies are identical at migration time,
   * so nothing the UI snapshotted at boot can diverge).
   * ===================================================================== */
  var memStore = {};                 // key -> JSON text (the sync read source)
  var extStore = null;               // chrome.storage.local when available

  function extStoreAvailable() {
    try {
      return !!(typeof chrome !== "undefined" && chrome && chrome.storage &&
                chrome.storage.local && typeof chrome.storage.local.get === "function" &&
                typeof chrome.storage.local.set === "function");
    } catch (e) { return false; }
  }

  function storeSeedFromPage() {
    try {
      for (var i = 0; i < localStorage.length; i++) {
        var k = localStorage.key(i);
        if (k && k.indexOf("dlocal_") === 0) {
          try { memStore[k] = localStorage.getItem(k); } catch (e) {}
        }
      }
    } catch (e) {}
  }

  function storeMigrateToExtension() {
    if (!extStoreAvailable()) return false;
    extStore = chrome.storage.local;
    try {
      /* 1) hydrate from extension storage (authoritative) */
      extStore.get(null, function (all) {
        try {
          if (chrome.runtime && chrome.runtime.lastError) return;
          all = all || {};
          var ks = Object.keys(all);
          for (var i = 0; i < ks.length; i++) {
            var k = ks[i];
            if (k.indexOf("dlocal_") !== 0) continue;
            memStore[k] = String(all[k]);
            try { localStorage.removeItem(k); } catch (e) {}   // leave the page's storage
          }
          /* 2) anything still only in the page's localStorage: copy up, erase */
          var toCopy = {};
          for (var j = 0; j < localStorage.length; j++) {
            var kk = localStorage.key(j);
            if (kk && kk.indexOf("dlocal_") === 0 && !(kk in all)) toCopy[kk] = localStorage.getItem(kk);
          }
          var ck = Object.keys(toCopy);
          for (var m = 0; m < ck.length; m++) {
            memStore[ck[m]] = toCopy[ck[m]];
            try { localStorage.removeItem(ck[m]); } catch (e) {}
          }
          if (ck.length) {
            try { extStore.set(toCopy, function () { void (chrome.runtime && chrome.runtime.lastError); }); } catch (e) {}
          }
        } catch (e) {}
      });
    } catch (e) {}
    return true;
  }

  function lsGet(k, def) {
    try {
      var nk = nsKey(k);
      var v = (nk in memStore) ? memStore[nk] : localStorage.getItem(nk);
      if (v === null) {
        var legacy = localStorage.getItem(k);          // pre-0.5.0 key (page storage, read-only)
        if (legacy !== null) {
          var uid = storeUid();
          if (uid !== "anon") {
            /* migrate once to the namespaced key — through the store rules, so
             * the copy lands in EXTENSION storage and is erased from the
             * page's localStorage, never the other way round */
            try { localStorage.removeItem(k); } catch (e) {}
            try { memStore[nk] = legacy; } catch (e) {}
            if (extStore) {
              try { var o = {}; o[nk] = legacy; extStore.set(o, function () { void (chrome.runtime && chrome.runtime.lastError); }); } catch (e) {}
            } else {
              try { localStorage.setItem(nk, legacy); } catch (e) {}
            }
          }
          v = legacy;                                   // anon still reads legacy in place
        }
      }
      return v ? JSON.parse(v) : def;
    } catch (e) { return def; }
  }
  function lsSet(k, v) {
    var nk = nsKey(k);
    var text = JSON.stringify(v);
    try { memStore[nk] = text; } catch (e) {}
    if (extStore) {
      /* authoritative home: extension storage, invisible to the page */
      try {
        var o = {}; o[nk] = text;
        extStore.set(o, function () { void (chrome.runtime && chrome.runtime.lastError); });
      } catch (e) {}
      try { localStorage.removeItem(nk); } catch (e) {}   // never leave a copy in the page
    } else {
      /* no extension runtime (JSDOM tests, a dev page): localStorage only */
      try { localStorage.setItem(nk, text); } catch (e) {}
    }
  }

  storeSeedFromPage();
  storeMigrateToExtension();

  var state = {
    tab: "session",
    classes: [],
    blobs: [],
    logLines: [],
    settings: lsGet("dlocal_settings", {}),
    profile: lsGet("dlocal_profile", null),
    ledger: lsGet("dlocal_ledger", []),
    obs: lsGet("dlocal_obs", []),
    // v0.3
    truths: {},                                  // per-adapter captured ground truth
    calib: lsGet("dlocal_calib", {}),            // personal timing calibration
    acFlags: {},                                 // anti-cheat heuristic flags
    rsa: null,                                   // active adapter
    tmeta: {},                                   // adapter metadata (ids, counts)
    hud: null,
    live: null,
    plan: null,
    sessionKey: null,
    sessionStart: null,
    phase: null,
    solveSeq: 0,
    abort: null,
    lastFp: null,
    counter: { i: 1, n: 20 },
    prompt: null,
    rate: CFG.RATE_DEFAULT,
    keyIntervals: [],
    // v0.4
    dm: null,                                    // latest DeltaMath assignment truth
    zearn: null,                                 // latest Zearn task truth (read from the page)
    residual: lsGet("dlocal_residual", {}),      // per (skill x tier) residual factors
    brainModels: [],                             // models seen at the brain endpoint
    brainStatus: null,                           // last probe result
    sc: { state: "off", token: null, userId: null, refreshTokens: null, error: null },
    // v0.5 solver (local deterministic tier)
    bearer: null,                                // fresh Authorization token sniffed from the app (memory only)
    bearerLogged: false,
    solver: null,                                // candidate for the current problem instance
    solverInflight: null,                        // problem id currently being solved
    model: null,                                  // tier-3 (last resort) candidate lives in state.dm.model
    modelInflight: null,                         // problem id currently with the model
    solverProbe: null,                           // last /health result
    casTrust: null,                              // flywheel: per-skill solver verification stats
    solverConv: null,                            // remembered conversions per skill
    typos: 0,
    queued: 0
  };

  if (!state.settings) state.settings = {};
  var S = state.settings;
  if (S.enabled === undefined) S.enabled = true;
  if (S.fillInput === undefined) S.fillInput = false;   // hands-off default
  if (S.hudVisible === undefined) S.hudVisible = true;
  if (S.mode === undefined) S.mode = CFG.MODE;
  if (S.focusGuardAuto === undefined) S.focusGuardAuto = true; // enable guard when anti-cheat telemetry seen
  if (S.focusGuard === undefined) S.focusGuard = null;        // null = auto (arm when anti-cheat seen), true/false = forced
  // v0.4 brain: the LLM never answers the question. It labels complexity,
  // writes realistic WRONG answers, and teaches via the Learn button.
  if (!S.brain) S.brain = {};
  if (S.brain.enabled === undefined) S.brain.enabled = true;
  if (!S.brain.provider) S.brain.provider = (BRAIN_DEFAULTS && BRAIN_DEFAULTS.provider) || "ollama";
  if (S.brain.classifier === undefined) S.brain.classifier = true; // tiny model labels complexity
  if (!S.brain.reasonerModel) S.brain.reasonerModel = "";
  if (!S.brain.classifierModel) S.brain.classifierModel = "";
  if (!S.brain.baseUrl) S.brain.baseUrl = "";
  if (!S.brain.key) S.brain.key = "";
  if (!S.brain.grade) S.brain.grade = "10th";                // difficulty is rated from this seat
  /* v0.7.7: the packaged brain defaults are authoritative until the user
   * customizes them in the Brain tab. When they change (a new endpoint, a
   * new provider), a profile that never customized them adopts them —
   * otherwise the machine keeps talking to a dead gateway. The migration
   * itself lives in the brain module (the defaults are declared there, and
   * this file runs first) — brainApplyDefaults() runs at boot. */
  // v0.4 optional School Cheats storage-key bridge (off by default)
  if (!S.scBridge) S.scBridge = { enabled: false, storageKey: "", baseUrl: "https://schoolcheats.net" };
  // v0.5 solver: the local deterministic engine (never an LLM, loopback only)
  if (!S.solver) S.solver = {};
  if (S.solver.enabled === undefined) S.solver.enabled = SOLVER_DEFAULTS.enabled !== false;
  if (!S.solver.baseUrl) S.solver.baseUrl = SOLVER_DEFAULTS.baseUrl || "http://127.0.0.1:20130";
  if (S.solver.timeoutMs === undefined) S.solver.timeoutMs = 6000;
  // v0.7 debug trace: every capture, decision and interaction is recorded
  if (!S.debug) S.debug = {};
  if (S.debug.enabled === undefined) S.debug.enabled = true;
  if (S.debug.level === undefined) S.debug.level = "debug";       // all|debug|info|warn|error
  if (S.debug.captureBodies === undefined) S.debug.captureBodies = true;
  // v0.7.5: Zearn's own responses are the only place its answers live, so the
  // trace keeps them too (local only, never uploaded)
  if (S.debug.captureZearnBodies === undefined) S.debug.captureZearnBodies = true;
  if (S.debug.persist === undefined) S.debug.persist = true;     // survives a reload
  if (S.debug.hudWhy === undefined) S.debug.hudWhy = true;       // name the reason in the card

  function saveSettings() { lsSet("dlocal_settings", S); }

  function ensureProfile() {
    if (state.profile) return state.profile;
    var p = {
      seed: (Math.random() * 4294967296) >>> 0,
      muTheta: 0.90,
      theta: 0.90,
      perfectRun: 0,
      createdAt: now()
    };
    state.profile = p;
    lsSet("dlocal_profile", p);
    return p;
  }

  function log(msg, cls) {
    state.logLines.push(new Date().toTimeString().slice(0, 8) + " " + msg);
    if (state.logLines.length > 300) state.logLines.shift();
    var el = hudQ("dlocal-log");
    if (el) { el.textContent = state.logLines.join("\n"); el.scrollTop = el.scrollHeight; }
    console.log("%c[delta-local] " + msg, "color:#0ea5e9", cls || "");
    /* v0.7: the visible log is also part of the structured trace */
    try { dbg("info", "log", String(msg), { cls: cls || null }); } catch (e) {}
  }

  /* ======================================================================
   * ANTI-CHEAT FOCUS GUARD (v0.3)
   * Passive: we never synthesise page events or invent usage data. When a
   * platform runs a focus-detection anti-cheat (e.g. Wayground live games),
   * we make the DOCUMENT'S focus getters consistent ("visible/focused") so
   * leaving the tab does not look like leaving the tab, and we surface a
   * small HUD warning so the human knows what is at stake.
   * ==================================================================== */
  var FOCUS = { active: false, applied: {} };

  function focusGuardEnabled() {
    return FOCUS.active;
  }

  // tri-state: true = forced on, false = forced off, null = auto (arm when
  // anti-cheat telemetry is seen on an anti-cheat platform)
  function setFocusGuard(on, reason) {
    var wasActive = FOCUS.active;
    if (on) installFocusGuard(); else uninstallFocusGuard();
    S.focusGuard = (on === null) ? null : !!on;
    saveSettings();
    if (wasActive !== FOCUS.active) {
      log(FOCUS.active ? ("Focus guard ON" + (reason ? " (" + reason + ")" : "")) : "Focus guard off",
        FOCUS.active ? "dlocal-warn" : "dlocal-ok");
    }
    if (state.rsa && state.rsa.onFocusGuard) { try { state.rsa.onFocusGuard(); } catch (e) {} }
    renderHud();
  }

  function installFocusGuard() {
    if (FOCUS.active) return;
    FOCUS.active = true;

    var doc = document;
    ["hidden", "webkitHidden", "mozHidden"].forEach(function (p) {
      var d = Object.getOwnPropertyDescriptor(doc, p) ||
              Object.getOwnPropertyDescriptor(Document.prototype, p);
      if (!d) return;
      FOCUS.applied[p] = { prop: d, target: doc };
      try {
        Object.defineProperty(doc, p, { get: function () { return false; }, configurable: true });
      } catch (e) {}
    });
    ["visibilityState", "webkitVisibilityState", "mozVisibilityState"].forEach(function (p) {
      var d = Object.getOwnPropertyDescriptor(doc, p) ||
              Object.getOwnPropertyDescriptor(Document.prototype, p);
      if (!d) return;
      FOCUS.applied[p] = { prop: d, target: doc };
      try {
        Object.defineProperty(doc, p, { get: function () { return "visible"; }, configurable: true });
      } catch (e) {}
    });
    FOCUS.applied.hasFocus = {
      prop: Object.getOwnPropertyDescriptor(Document.prototype, "hasFocus"),
      target: Document.prototype
    };
    try {
      Document.prototype.hasFocus = function () { return true; };
    } catch (e) {}

    // keep visibility/focus events from reaching page handlers. We do NOT
    // fake any event ourselves (invariant: no synthetic behaviour); we only
    // withhold real ones the page would otherwise use to flag tab-switches.
    FOCUS.blocker = function (e) {
      e.stopImmediatePropagation();
    };
    var types = ["visibilitychange", "webkitvisibilitychange", "mozvisibilitychange",
                 "blur", "focusout", "pagehide", "fullscreenchange", "webkitfullscreenchange"];
    FOCUS.blockTypes = types;
    types.forEach(function (t) {
      try { document.addEventListener(t, FOCUS.blocker, true); } catch (e) {}
      try { window.addEventListener(t, FOCUS.blocker, true); } catch (e) {} // jsdom quirk guard
    });
  }

  function uninstallFocusGuard() {
    if (!FOCUS.active) return;
    FOCUS.active = false;
    Object.keys(FOCUS.applied).forEach(function (p) {
      var a = FOCUS.applied[p];
      try {
        if (p === "hasFocus") delete Document.prototype.hasFocus; // restore native
        else if (a.prop) Object.defineProperty(a.target, p, a.prop);
        else delete a.target[p];
      } catch (e) {}
      delete FOCUS.applied[p];
    });
    if (FOCUS.blocker) {
      (FOCUS.blockTypes || []).forEach(function (t) {
        try { document.removeEventListener(t, FOCUS.blocker, true); } catch (e) {}
        try { window.removeEventListener(t, FOCUS.blocker, true); } catch (e) {} // jsdom quirk guard
      });
      FOCUS.blocker = null;
    }
  }

  /* ======================================================================
   * DEBUG TRACE (v0.7)
   * ---------------------------------------------------------------------
   * Everything the extension sees, captures or decides is recorded here as
   * a structured event stream, so a live session can be replayed after the
   * fact instead of guessed at.
   *
   *   capture  every response body the sniffer sees (url, size, top-level
   *            keys and the body itself in a capped side buffer)
   *   solver   every decision the solver makes — INCLUDING the silent
   *            early returns, which are the usual reason for "no answer"
   *   hud      what the card shows and WHY it shows that
   *   session  question lifecycle (start, change, idle)
   *   state    a redacted snapshot of the live state
   *
   * The trace survives a reload (extension storage via the store layer,
   * never the page storage), is filterable in the Debug
   * tab and exports as JSON (window.__dlocalDebug.export()).
   *
   * Secrets never reach the buffer: bearer tokens, id_tokens, cookies and
   * anything shaped like a JWT are masked before they are recorded.
   * ==================================================================== */

  var DBG_MAX_EVENTS = 2000;          // ring buffer size (in memory)
  var DBG_MAX_BODIES = 60;            // captured response bodies kept
  var DBG_MAX_BODY_CHARS = 120000;    // per body
  var DBG_PERSIST_EVENTS = 800;       // what survives a reload
  var DBG_PERSIST_BODIES = 8;
  var DBG_PERSIST_BODY_CHARS = 8000;

  var DBG = {
    events: [],
    bodies: [],
    probes: [],
    seq: 0,
    startedAt: now(),
    lastHudSig: null,
    lastWhySig: null,
    paintTimer: null,
    persistTimer: null,
    restored: false
  };

  /* keys whose value is a credential — never recorded verbatim */
  /* keys whose value is a credential — never recorded verbatim. Matched
   * case-insensitively on the KEY NAME, at any depth, so a JSON body field
   * like access_token / session_id / api_key is redacted even when its value
   * is not a Bearer token or a JWT (the old string-only redactor missed those). */
  var DBG_SECRET_KEY = /^(authorization|auth|bearer|token|id_?token|access_?token|refresh_?token|session_?token|password|passwd|passphrase|secret|client_?secret|private_?key|cookie|set-cookie|session_?id|sessionid|api_?key|x-api-key|csrf|xsrf|xsrf-?token|credentials?|otp|mfa_?secret)$/i;

  function dbgCfg() {
    var v = (typeof S !== "undefined" && S && S.debug) || {};
    return {
      enabled: v.enabled !== false,
      level: String(v.level || "debug"),
      captureBodies: v.captureBodies !== false,
      captureZearnBodies: v.captureZearnBodies === true,
      persist: v.persist !== false,
      hudWhy: v.hudWhy !== false
    };
  }

  function dbgLevelValue(l) {
    l = String(l || "info").toLowerCase();
    if (l === "debug" || l === "trace" || l === "verbose") return 10;
    if (l === "warn" || l === "warning") return 30;
    if (l === "error" || l === "fatal") return 40;
    return 20;
  }

  /* ---- redaction -------------------------------------------------------- */
  function dbgRedactString(s, maxChars) {
    var lim = maxChars || 4000;
    var out = String(s);
    out = out.replace(/\bBearer\s+[A-Za-z0-9._~+/=-]{10,}/gi, "Bearer «redacted»");
    out = out.replace(/\beyJ[A-Za-z0-9_-]{6,}\.[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{4,}/g, "«jwt:redacted»");
    /* v0.7.12: a JSON *string* body can still carry "access_token":"<value>".
     * Redact any quoted key that looks like a credential, whatever the value
     * shape — the object redactor does this by key name; this covers bodies
     * that could not be parsed as a whole. */
    out = out.replace(/("(?:[^"\\]|\\.)*"?)\s*:\s*("(?:[^"\\]|\\.){1,512}")/g, function (m, k, v) {
      var name = String(k).replace(/^"|"$/g, "").replace(/\\"/g, '"');
      if (DBG_SECRET_KEY.test(name)) return k + ':"«redacted»"';
      return m;
    });
    if (out.length > lim) out = out.slice(0, lim) + "…[+" + (out.length - lim) + " chars]";
    return out;
  }

  function dbgRedact(v, depth) {
    depth = depth || 0;
    if (v == null) return v;
    if (typeof v === "string") return dbgRedactString(v);
    if (typeof v === "number" || typeof v === "boolean") return v;
    if (typeof v === "function") return "[fn " + (v.name || "anonymous") + "]";
    if (depth > 6) return "[depth limit]";
    if (Array.isArray(v)) {
      var arr = [];
      for (var i = 0; i < v.length && i < 200; i++) arr.push(dbgRedact(v[i], depth + 1));
      if (v.length > 200) arr.push("…[" + (v.length - 200) + " more]");
      return arr;
    }
    if (typeof v !== "object") return String(v);
    var o = {};
    var keys;
    try { keys = Object.keys(v); } catch (e) { return "[unreadable]"; }
    for (var k = 0; k < keys.length; k++) {
      var key = keys[k];
      if (DBG_SECRET_KEY.test(key)) { o[key] = "«redacted»"; continue; }
      try { o[key] = dbgRedact(v[key], depth + 1); } catch (e) { o[key] = "[unreadable]"; }
    }
    return o;
  }

  /* ---- the event stream -------------------------------------------------- */
  function dbg(level, cat, event, data) {
    try {
      if (typeof DBG === "undefined" || !DBG) return null;
      var cfg = dbgCfg();
      if (!cfg.enabled) return null;
      if (dbgLevelValue(level) < dbgLevelValue(cfg.level)) return null;
      var t = Date.now();
      var ev = {
        t: t,
        clock: new Date(t).toTimeString().slice(0, 8),
        ms: t - DBG.startedAt,
        seq: ++DBG.seq,
        lvl: String(level || "info"),
        cat: String(cat || "app"),
        ev: String(event || ""),
        data: data === undefined ? null : dbgRedact(data)
      };
      DBG.events.push(ev);
      if (DBG.events.length > DBG_MAX_EVENTS) {
        DBG.events.splice(0, DBG.events.length - DBG_MAX_EVENTS);
      }
      dbgSchedulePersist();
      dbgSchedulePaint();
      return ev;
    } catch (e) { return null; }
  }

  /* ---- captured response bodies ------------------------------------------ */
  function dbgWorthBody(url) {
    var u = String(url || "");
    if (!u) return false;
    /* v0.7.4: Zearn's answers are read from the page, so its bodies are
     * not needed — keep them out of the local trace unless asked */
    if (u.indexOf("zearn.org") !== -1) return !!dbgCfg().captureZearnBodies;
    if (u.indexOf("/api/") !== -1) return true;
    if (u.indexOf("deltamath.com") !== -1) return true;
    if (/\.json(\?|$)/.test(u)) return true;
    if (u.indexOf("127.0.0.1") !== -1) return true;
    if (u.indexOf("localhost") !== -1) return true;
    return false;
  }

  function dbgBody(url, text, meta) {
    try {
      var cfg = dbgCfg();
      if (!cfg.captureBodies) return null;
      var u = String(url || "");
      if (!dbgWorthBody(u)) return null;
      var raw = String(text == null ? "" : text);
      var j = safeParse(raw);
      var stored = raw;
      var keys = null;
      if (j && typeof j === "object") {
        /* v0.7.12: a JSON body is redacted STRUCTURALLY (by key name, at any
         * depth) before it is stored — not just by token shape. An
         * access_token whose value is not a Bearer/JWT string still dies here. */
        try { stored = JSON.stringify(dbgRedact(j, 0)); } catch (e) { stored = raw; }
        try { keys = Object.keys(j); } catch (e) { keys = null; }
      }
      var body = {
        t: Date.now(),
        clock: new Date().toTimeString().slice(0, 8),
        url: u,
        size: raw.length,
        keys: keys,
        meta: meta || null,
        text: dbgRedactString(stored, DBG_MAX_BODY_CHARS)
      };
      DBG.bodies.push(body);
      if (DBG.bodies.length > DBG_MAX_BODIES) {
        DBG.bodies.splice(0, DBG.bodies.length - DBG_MAX_BODIES);
      }
      return body;
    } catch (e) { return null; }
  }

  /* ---- shapes: what a DeltaMath problem payload actually looks like ------ */
  function dbgProblemShape(problem) {
    if (!problem || typeof problem !== "object") return { present: false };
    var shape = {
      present: true,
      keys: null,
      id: null,
      hasId: false,
      unique_string: null,
      skillcode: null,
      ansType: problem.ansType === undefined ? null : problem.ansType,
      prompt: String(problem.prompt == null ? "" : problem.prompt).slice(0, 400),
      qlines: null,
      qlinesCount: Array.isArray(problem.qlines) ? problem.qlines.length : 0,
      choices: Array.isArray(problem.choices) ? problem.choices.length : 0,
      attempts: null,
      hasAnswers: false,
      answerCount: 0,
      log_data: null,
      data: null,
      dataKeys: null,
      lines: Array.isArray(problem.lines) ? problem.lines.length : 0,
      answerLines: Array.isArray(problem.answerLines) ? problem.answerLines.length : 0
    };
    try { shape.keys = Object.keys(problem); } catch (e) {}
    if (problem._id != null) {
      shape.hasId = true;
      shape.id = String(problem._id);
    }
    if (problem.unique_string != null) shape.unique_string = String(problem.unique_string);
    if (problem.skillcode != null) shape.skillcode = String(problem.skillcode);
    if (problem.attempts && typeof problem.attempts === "object") {
      shape.attempts = { used: problem.attempts.used, max: problem.attempts.max };
    }
    if (Array.isArray(problem.answers)) {
      shape.hasAnswers = problem.answers.length > 0;
      shape.answerCount = problem.answers.length;
    }
    if (problem.log_data && typeof problem.log_data === "object") {
      shape.log_data = {
        correct: problem.log_data.correct === undefined ? null : problem.log_data.correct,
        hasAns: problem.log_data.ans != null,
        attempts: Array.isArray(problem.log_data.attempts_data) ? problem.log_data.attempts_data.length : 0
      };
    }
    if (problem.data && typeof problem.data === "object") {
      try { shape.dataKeys = Object.keys(problem.data); } catch (e) {}
    }
    if (Array.isArray(problem.qlines)) {
      shape.qlines = problem.qlines.slice(0, 12).map(function (q) {
        if (q == null) return { raw: String(q) };
        if (typeof q === "string") return { raw: q.slice(0, 160) };
        var l = {
          type: q.type === undefined ? null : String(q.type),
          hasLine: q.line != null,
          hasLatex: q.latex != null,
          hasHtml: q.html != null,
          hasLeft: q.left != null,
          hasRight: q.right != null
        };
        if (q.line != null) l.line = String(q.line).slice(0, 200);
        if (q.latex != null) l.latex = String(q.latex).slice(0, 200);
        if (q.html != null) l.html = String(q.html).slice(0, 200);
        if (q.left != null) l.left = String(q.left).slice(0, 120);
        if (q.right != null) l.right = String(q.right).slice(0, 120);
        return l;
      });
    }
    return shape;
  }

  /* ---- a snapshot of the live state (redacted, explicit fields only) ----- */
  function dbgBuildSnapshot(label) {
    var dm = state.dm || {};
    var prob = dm.problem || null;
    var trust = null;
    try {
      if (prob && prob.skillcode && typeof solverTrust === "function") trust = solverTrust(prob.skillcode);
    } catch (e) {}
    var snap = {
      label: String(label || "snapshot"),
      at: new Date().toISOString(),
      page: (function () { try { return location.href; } catch (e) { return ""; } })(),
      adapter: state.rsa ? state.rsa.id : null,
      live: state.live ? {
        i: state.live.i, N: state.live.N, skill: state.live.skill,
        tier: state.live.cx ? state.live.cx.tier : null,
        wantMiss: !!state.live.wantMiss,
        hasResult: !!(state.live.result && state.live.result.answer),
        resultSource: state.live.result ? (state.live.result.source || null) : null
      } : null,
      counter: state.counter ? { i: state.counter.i, n: state.counter.n } : null,
      prompt: state.prompt ? String(state.prompt.text || "").slice(0, 600) : null,
      dmCtx: dm.ctx || null,
      problem: dbgProblemShape(prob),
      solver: dm.solver ? {
        forId: dm.solver.forId == null ? null : String(dm.solver.forId),
        answer: dm.solver.answer == null ? null : String(dm.solver.answer),
        display: dm.solver.display == null ? null : String(dm.solver.display),
        err: dm.solver.err || null,
        kind: dm.solver.kind || null,
        source: dm.solver.source || null,
        engine: dm.solver.engine || null,
        converted: dm.solver.converted || null,
        skillcode: dm.solver.skillcode || null
      } : null,
      model: dm.model ? {
        forId: dm.model.forId == null ? null : String(dm.model.forId),
        answer: dm.model.answer == null ? null : String(dm.model.answer),
        err: dm.model.err || null,
        source: dm.model.source || null,
        why: dm.model.why || null
      } : null,
      lastTruth: dm.last ? {
        id: dm.last.id || null,
        source: dm.last.source || null,
        origin: dm.last.answerOrigin || null,
        answers: (dm.last.answers || []).map(function (a) { return a.text; })
      } : null,
      nextTruth: dm.next ? { id: dm.next.id || null, answers: (dm.next.answers || []).length } : null,
      attempts: dm.attempts || null,
      inflight: { solver: state.solverInflight || null, model: state.modelInflight || null },
      trust: trust,
      solverProbe: state.solverProbe || null,
      hasBearer: !!(state.bearer && String(state.bearer).length > 20),
      /* the platform's own state — Zearn keeps its truth outside DeltaMath's */
      zearn: (function () {
        var z = state.zearn || {};
        if (!z.task && !z.last) return null;
        return {
          taskId: z.task ? String(z.task.id || "") : null,
          taskType: z.task ? (z.task.taskType || null) : null,
          answerCount: z.task && z.task.answers ? z.task.answers.length : 0,
          stem: z.task && z.task.stem ? String(z.task.stem).slice(0, 200) : null,
          lastTruthId: z.last ? String(z.last.id || "") : null,
          lastTruthSource: z.last ? (z.last.source || null) : null
        };
      })()
    };
    return snap;
  }

  function dbgSnapshot(label) {
    var snap = dbgBuildSnapshot(label);
    dbg("info", "state", "snapshot: " + (label || ""), snap);
    return snap;
  }

  /* ---- WHY is there no answer? ------------------------------------------
   * The HUD says "no local truth yet" for many different reasons. This
   * names the exact one, so a live session explains itself. */
  function dbgDiagnose() {
    var dm = state.dm || {};
    var prob = dm.problem || null;
    var sv = dm.solver || null;
    var mv = dm.model || null;
    var openId = (prob && prob._id != null) ? String(prob._id) : null;
    var ad = null;
    try { ad = (state && state.rsa) ? state.rsa : null; } catch (e) {}
    var trust = null;
    try {
      if (prob && prob.skillcode && typeof solverTrust === "function") trust = solverTrust(prob.skillcode);
    } catch (e) {}
    var out = {
      verdict: "unknown",
      short: "",
      reasons: [],
      openId: openId,
      hasProblem: !!prob,
      adapter: ad ? ad.id : null,
      trust: trust
    };
    var R = function (short, detail) {
      out.reasons.push(detail ? (short + " — " + detail) : short);
      return short;
    };
    if (sv) {
      out.solver = {
        forId: sv.forId == null ? null : String(sv.forId),
        answer: sv.answer == null ? null : String(sv.answer),
        err: sv.err || null,
        kind: sv.kind || null,
        source: sv.source || null,
        engine: sv.engine || null
      };
    }
    if (mv) {
      out.model = {
        forId: mv.forId == null ? null : String(mv.forId),
        answer: mv.answer == null ? null : String(mv.answer),
        err: mv.err || null,
        source: mv.source || null
      };
    }
    if (!state.live) {
      out.verdict = "no-question";
      out.short = "no question is open";
      R("no question is open", "the timer is idle");
      return out;
    }
    if (state.live.result && state.live.result.answer) {
      out.verdict = "answer";
      out.short = "the platform's own answer is shown";
      return out;
    }
    /* Zearn keeps its truth outside DeltaMath's state — name its reasons */
    if (ad && ad.id === "zearn") {
      var z = state.zearn || {};
      if (z.last && z.last.answers && z.last.answers.length) {
        out.verdict = "answer";
        out.short = "Zearn's own answer is in hand";
        R("the platform's response carried the answer", "source: " + (z.last.source || "?"));
        return out;
      }
      if (!z.task) {
        out.verdict = "no-task";
        out.short = R("no Zearn task was found on the page",
          "the task group (.task-group) was not found — probe the page to see what the DOM holds");
        return out;
      }
      out.verdict = "no-truth-yet";
      out.short = R("the task is open, but Zearn has not released its answer yet",
        "task " + String(z.task.id || "?") + " · type " + (z.task.taskType || "?") +
        " · Zearn releases the answer with its own response — probe the page to see what it sent");
      return out;
    }
    if (!prob) {
      out.verdict = "no-payload";
      out.short = R("no problem payload captured",
        "no problemByAssignment response was seen — the main-world bridge may not be running");
      return out;
    }
    if (prob._id == null) {
      out.verdict = "no-id";
      out.short = R("the payload has no _id",
        "the solver keys on problem._id and refuses to run without it (unique_string: " +
        (prob.unique_string ? "present" : "absent") + ")");
      return out;
    }
    if (!sv) {
      out.verdict = "solver-not-run";
      out.short = R("the solver never ran for this problem",
        "skillcode=" + (prob.skillcode || "?") + " · look at the solver events");
      return out;
    }
    if (!sv.answer) {
      out.verdict = "solver-no-answer";
      out.short = R("the solver produced no answer", sv.err || "no error recorded");
      if (mv && mv.answer) R("the model tier has an answer", String(mv.answer).slice(0, 120));
      return out;
    }
    if (!solverCandidateMatches(sv, prob)) {
      out.verdict = "for-id-mismatch";
      out.short = R("the candidate belongs to another problem instance",
        "candidate forId=" + sv.forId + " · open id=" + openId +
        " · candidate unique_string=" + (sv.forUid || "none") +
        " · open unique_string=" + (solverProblemUid(prob) || "none"));
      return out;
    }
    if (trust && trust.banned) {
      out.verdict = "banned";
      out.short = R("the skill is banned by the trust flywheel", trust.bad + " wrong answers recorded");
      return out;
    }
    out.verdict = "answer";
    out.short = "a candidate is ready";
    return out;
  }

  /* ---- the probe ---------------------------------------------------------
   * A probe answers one question: what does this platform's page actually
   * hold? The platform's own probe walks its DOM, its client-side state and
   * the requests it made, and writes the SHAPE down. No guessing.
   * ------------------------------------------------------------------- */
  function dbgActiveAdapter() {
    try {
      if (state && state.rsa) return state.rsa;
    } catch (e) {}
    return null;
  }

  function dbgRunProbe() {
    var a = dbgActiveAdapter();
    var report;
    if (a && typeof a.probe === "function") {
      try { report = a.probe(); }
      catch (e) { report = { kind: "probe-error", adapter: a.id, error: String(e && e.message || e) }; }
    } else {
      report = {
        kind: "no-probe",
        adapter: a ? a.id : "none",
        note: "this platform has no probe — the generic page shape follows",
        page: (function () { try { return location.href; } catch (e) { return ""; } })(),
        html: (function () {
          try {
            var el = document.querySelector("[data-task], .task-group, #problem, main");
            return el ? String(el.outerHTML || "").slice(0, 4000) : "";
          } catch (e) { return ""; }
        })()
      };
    }
    /* a probe may need the page's own world (gon, Vue) — that is async */
    if (report && typeof report.then === "function") {
      return report.then(function (r) { return dbgStoreProbe(r); });
    }
    return Promise.resolve(dbgStoreProbe(report));
  }

  function dbgStoreProbe(report) {
    report = report || {};
    report.at = (function () { try { return new Date().toISOString(); } catch (e) { return ""; } })();
    DBG.probes.push(report);
    if (DBG.probes.length > 10) DBG.probes.shift();
    dbg("info", "probe", "probe finished", {
      adapter: report.adapter || (dbgActiveAdapter() ? dbgActiveAdapter().id : "none"),
      kind: report.kind,
      answers: report.harvest && report.harvest.answers ? report.harvest.answers.length : 0,
      worldAvailable: !!report.worldAvailable
    });
    try { dbgPersistNow(); } catch (e) {}
    dbgSchedulePaint();
    return report;
  }

  /* ---- performance counters (v0.7.12) -----------------------------------
   * The ring buffer above records decisions; these record COST. Every relayed
   * request reports its own wait and run time, so the counters are updated
   * in-line and never polled. Rates are derived on read.
   *
   * What is kept: counts, averages, maxima, and an error-code histogram.
   * What is not kept: one event per successful request (that would flush the
   * trace in seconds). Transport errors still land in the event stream with
   * the exact code, URL, status and timing — that is the diagnostic that
   * matters when a platform or a daemon changes shape.
   */
  var DBG_METRICS = {
    since: now(),
    counters: {},
    relay: { n: 0, totalMs: 0, maxMs: 0, totalQms: 0, maxQms: 0, byLane: {} },
    errors: {}
  };

  function dbgMetric(name, ms, extra) {
    extra = extra || {};
    var key = String(name || "event");
    var c = DBG_METRICS.counters;
    c[key] = (c[key] || 0) + 1;

    if (key === "relay" || key === "relay_error" || key === "relay_bad_body") {
      var r = DBG_METRICS.relay;
      var msN = Number(ms) || 0;
      var qN = Number(extra.qms) || 0;
      r.n++;
      r.totalMs += msN;
      r.totalQms += qN;
      if (msN > r.maxMs) r.maxMs = msN;
      if (qN > r.maxQms) r.maxQms = qN;
      var lane = String(extra.lane || "solve");
      r.byLane[lane] = (r.byLane[lane] || 0) + 1;
    }

    var code = extra.code ? String(extra.code) : null;
    if (code) {
      DBG_METRICS.errors[code] = (DBG_METRICS.errors[code] || 0) + 1;
      if (dbgCfg().enabled) {
        dbg("warn", "solver", "transport error", {
          code: code,
          url: extra.url || null,
          status: extra.status || 0,
          retryInMs: extra.retryInMs == null ? null : extra.retryInMs,
          ms: Number(ms) || 0
        });
      }
    }
    return DBG_METRICS;
  }

  function dbgMetricSummary() {
    var m = DBG_METRICS;
    var r = m.relay;
    var counters = {};
    Object.keys(m.counters).forEach(function (k) { counters[k] = m.counters[k]; });
    var errors = {};
    Object.keys(m.errors).forEach(function (k) { errors[k] = m.errors[k]; });
    var byLane = {};
    Object.keys(r.byLane).forEach(function (k) { byLane[k] = r.byLane[k]; });
    var hit = counters.cache_hit || 0;
    var miss = counters.cache_miss || 0;
    return {
      since: m.since,
      counters: counters,
      relay: {
        n: r.n,
        avgMs: r.n ? Math.round(r.totalMs / r.n) : 0,
        maxMs: r.maxMs,
        avgQms: r.n ? Math.round(r.totalQms / r.n) : 0,
        maxQms: r.maxQms,
        byLane: byLane
      },
      cache: {
        hit: hit,
        miss: miss,
        /* evictions live worker-side now; they are reported by dlocal-metrics */
        hitRate: (hit + miss) ? Number((hit / (hit + miss)).toFixed(3)) : null
      },
      errors: errors
    };
  }

  /* ---- export ------------------------------------------------------------ */
  function dbgExport() {
    return {
      format: "delta-local-debug-trace",
      version: CFG.version,
      exportedAt: new Date().toISOString(),
      page: (function () { try { return location.href; } catch (e) { return ""; } })(),
      user: (function () { try { return storeUid(); } catch (e) { return "anon"; } })(),
      counts: { events: DBG.events.length, bodies: DBG.bodies.length, probes: DBG.probes.length, seq: DBG.seq },
      metrics: dbgMetricSummary(),
      snapshot: dbgBuildSnapshot("export"),
      events: DBG.events,
      bodies: DBG.bodies,
      probes: DBG.probes
    };
  }

  function dbgExportText() {
    var out = [];
    out.push("# delta-local debug trace v" + CFG.version + " — " + new Date().toISOString());
    out.push("# page: " + ((function () { try { return location.href; } catch (e) { return ""; } })()));
    var d = dbgDiagnose();
    out.push("# verdict: " + d.verdict + " — " + d.short);
    out.push("");
    out.push("== EVENTS ==");
    DBG.events.forEach(function (e) {
      var line = e.clock + " [" + e.lvl.toUpperCase() + "] (" + e.cat + ") " + e.ev;
      if (e.data != null) {
        try { line += " " + JSON.stringify(e.data); } catch (err) { line += " [unserializable]"; }
      }
      out.push(line);
    });
    out.push("");
    out.push("== CAPTURED BODIES ==");
    DBG.bodies.forEach(function (b) {
      out.push("--- " + b.clock + " " + b.url + " (" + b.size + " bytes" +
        (b.keys ? ", keys: " + b.keys.join(",") : "") + ")");
      out.push(b.text);
      out.push("");
    });
    out.push("");
    out.push("== PROBES ==");
    if (!DBG.probes.length) out.push("(none yet — press “Probe the page”)");
    DBG.probes.forEach(function (p) {
      out.push("--- " + (p.at || "") + " " + (p.kind || "probe"));
      try { out.push(JSON.stringify(p, null, 2)); } catch (e) { out.push("[unserializable]"); }
      out.push("");
    });
    return out.join("\n");
  }

  /* one click, everything: the events, the bodies, the probes, the state */
  function dbgExportReport() {
    var out = [];
    out.push("# delta-local report v" + CFG.version + " — " + new Date().toISOString());
    out.push("# page: " + ((function () { try { return location.href; } catch (e) { return ""; } })()));
    out.push("# user: " + ((function () { try { return storeUid(); } catch (e) { return "anon"; } })()));
    var d = dbgDiagnose();
    out.push("# verdict: " + d.verdict + " — " + d.short);
    (d.reasons || []).forEach(function (r) { out.push("#   · " + r); });
    out.push("");
    out.push("== STATE ==");
    try { out.push(JSON.stringify(dbgBuildSnapshot("report"), null, 2)); } catch (e) {}
    out.push("");
    out.push("== EVENTS ==");
    DBG.events.forEach(function (e) {
      var line = e.clock + " [" + e.lvl.toUpperCase() + "] (" + e.cat + ") " + e.ev;
      if (e.data != null) {
        try { line += " " + JSON.stringify(e.data); } catch (err) { line += " [unserializable]"; }
      }
      out.push(line);
    });
    out.push("");
    out.push("== CAPTURED BODIES ==");
    DBG.bodies.forEach(function (b) {
      out.push("--- " + b.clock + " " + b.url + " (" + b.size + " bytes" +
        (b.keys ? ", keys: " + b.keys.join(",") : "") + ")");
      out.push(b.text);
      out.push("");
    });
    out.push("");
    out.push("== PROBES ==");
    if (!DBG.probes.length) out.push("(none — press “Probe the page” first)");
    DBG.probes.forEach(function (p) {
      out.push("--- " + (p.at || "") + " " + (p.kind || "probe"));
      try { out.push(JSON.stringify(p, null, 2)); } catch (e) { out.push("[unserializable]"); }
      out.push("");
    });
    return out.join("\n");
  }

  function dbgClear() {
    DBG.events = [];
    DBG.bodies = [];
    DBG.seq = 0;
    DBG.startedAt = now();
    DBG.lastHudSig = null;
    dbgPersistNow();
    dbgSchedulePaint();
  }

  /* ---- persistence (survives a reload) ----------------------------------- */
  function dbgPersistNow() {
    try {
      var cfg = dbgCfg();
      if (!cfg.persist) return;
      var evs = DBG.events.slice(-DBG_PERSIST_EVENTS);
      var bods = DBG.bodies.slice(-DBG_PERSIST_BODIES).map(function (b) {
        var t = String(b.text || "");
        var pj = safeParse(t);
        if (pj && typeof pj === "object") {
          try { t = JSON.stringify(dbgRedact(pj, 0)); } catch (e) {}
        }
        return {
          t: b.t, clock: b.clock, url: b.url, size: b.size, keys: b.keys,
          text: dbgRedactString(t, DBG_PERSIST_BODY_CHARS)
        };
      });
      /* v0.7.12: the trace goes through the store layer, so in the extension
       * it lives in chrome.storage.local — not in the page's localStorage */
      lsSet("dlocal_trace", {
        v: CFG.version, at: Date.now(), seq: DBG.seq, events: evs, bodies: bods
      });
    } catch (e) {}
  }

  function dbgSchedulePersist() {
    if (DBG.persistTimer) return;
    DBG.persistTimer = setTimeout(function () {
      DBG.persistTimer = null;
      dbgPersistNow();
    }, 1200);
  }

  function dbgRestore() {
    try {
      var j = null;
      try { j = lsGet("dlocal_trace", null); } catch (e) { j = null; }
      if (!j && typeof localStorage !== "undefined") {
        /* a pre-0.7.12 trace still in the page's storage: read it once (the
         * store migration moves/erases the key) */
        try { j = safeParse(localStorage.getItem("dlocal_trace") || "null"); } catch (e) { j = null; }
      }
      if (!j) return false;
      if (!j || !Array.isArray(j.events)) return false;
      DBG.events = j.events.slice(-DBG_MAX_EVENTS);
      DBG.bodies = Array.isArray(j.bodies) ? j.bodies.slice(-DBG_MAX_BODIES) : [];
      DBG.seq = j.seq || DBG.events.length;
      DBG.restored = true;
      return true;
    } catch (e) { return false; }
  }

  /* ---- the Debug tab ----------------------------------------------------- */
  function dbgFilter() {
    var f = { level: "all", cat: "all", q: "" };
    try {
      var el = hudQ("dlocal-dbg-level");
      if (el && el.value) f.level = el.value;
      var el2 = hudQ("dlocal-dbg-cat");
      if (el2 && el2.value) f.cat = el2.value;
      var el3 = hudQ("dlocal-dbg-q");
      if (el3 && el3.value) f.q = String(el3.value).toLowerCase();
    } catch (e) {}
    return f;
  }

  function dbgEventText(e) {
    var line = e.ev;
    if (e.data != null) {
      try { line += "  " + JSON.stringify(e.data); } catch (err) { line += "  [unserializable]"; }
    }
    return line;
  }

  function dbgEventMatches(e, f) {
    if (f.level !== "all" && e.lvl !== f.level) return false;
    if (f.cat !== "all" && e.cat !== f.cat) return false;
    if (f.q) {
      var hay = (e.ev + " " + e.cat + " " + (e.data != null ? JSON.stringify(e.data) : "")).toLowerCase();
      if (hay.indexOf(f.q) === -1) return false;
    }
    return true;
  }

  function dbgCategories() {
    var seen = {};
    DBG.events.forEach(function (e) { seen[e.cat] = 1; });
    return Object.keys(seen).sort();
  }

  function loadDebugView() {
    var pane = hudQ("dlocal-debug");
    if (!pane) return;
    var cfg = dbgCfg();
    var f = dbgFilter();
    var d = dbgDiagnose();
    var cats = dbgCategories();

    /* the pane re-renders on every trace tick — keep the caret where the
     * user left it, or typing in the search box would be impossible */
    var active = null, caret = 0;
    try {
      active = document.activeElement;
      if (active && active.id) caret = active.selectionStart || 0;
    } catch (e) {}

    var html = "";
    html += '<div class="dlocal-card"><h4>Debug trace</h4>' +
      '<div class="dlocal-sub">v' + CFG.version + ' · ' + DBG.events.length + ' events · ' +
      DBG.bodies.length + ' captures' + (DBG.restored ? " · restored from the last session" : "") + "</div>";

    html += '<div class="dlocal-row">' +
      '<button class="dlocal-btn" id="dlocal-dbg-copy">Copy JSON</button>' +
      '<button class="dlocal-btn" id="dlocal-dbg-text">Copy text</button>' +
      '<button class="dlocal-btn" id="dlocal-dbg-dl">Download</button>' +
      "</div>";
    html += '<div class="dlocal-row">' +
      '<button class="dlocal-btn" id="dlocal-dbg-probe">Probe the page</button>' +
      '<button class="dlocal-btn" id="dlocal-dbg-report">Copy the full report</button>' +
      "</div>";
    html += '<div class="dlocal-row">' +
      '<button class="dlocal-btn" id="dlocal-dbg-snap">Snapshot</button>' +
      '<button class="dlocal-btn" id="dlocal-dbg-refresh">Refresh</button>' +
      '<button class="dlocal-btn danger" id="dlocal-dbg-clear">Clear</button>' +
      "</div>";
    html += '<div class="dlocal-row">' +
      '<select class="dlocal-in" id="dlocal-dbg-level">' +
      ["all", "debug", "info", "warn", "error"].map(function (l) {
        return '<option value="' + l + '"' + (f.level === l ? " selected" : "") + ">" + l + "</option>";
      }).join("") +
      "</select>" +
      '<select class="dlocal-in" id="dlocal-dbg-cat">' +
      '<option value="all"' + (f.cat === "all" ? " selected" : "") + ">all categories</option>" +
      cats.map(function (c) {
        return '<option value="' + esc(c) + '"' + (f.cat === c ? " selected" : "") + ">" + esc(c) + "</option>";
      }).join("") +
      "</select>" +
      "</div>";
    html += '<input class="dlocal-in" id="dlocal-dbg-q" placeholder="search the trace…" value="' + esc(f.q) + '">';
    html += "</div>";

    /* the verdict — why the card says what it says */
    html += '<div class="dlocal-card"><h4>Why: ' + esc(d.verdict) + "</h4>" +
      '<div class="dlocal-sub">' + esc(d.short || "—") + "</div>";
    if (d.reasons.length) {
      html += '<div class="dlocal-steps">- ' + d.reasons.map(esc).join("\n- ") + "</div>";
    }
    html += "</div>";

    /* the live state, redacted */
    var snap = dbgBuildSnapshot("panel");
    html += '<div class="dlocal-card"><h4>State</h4><div class="dlocal-steps">' +
      esc([
        "page: " + snap.page,
        "adapter: " + snap.adapter,
        "live: " + (snap.live ? ("Q" + snap.live.i + "/" + snap.live.N + " · " + snap.live.skill +
          " · " + snap.live.tier + (snap.live.hasResult ? " · answer shown" : " · no answer")) : "idle"),
        "problem: " + (snap.problem && snap.problem.present
          ? ("_id=" + (snap.problem.hasId ? "present" : "MISSING") +
             " · skillcode=" + (snap.problem.skillcode || "?") +
             " · qlines=" + snap.problem.qlinesCount +
             " · answers=" + snap.problem.answerCount +
             " · unique_string=" + (snap.problem.unique_string ? "present" : "absent"))
          : "none"),
        "solver: " + (snap.solver
          ? ("forId=" + snap.solver.forId + " · " + (snap.solver.answer || ("err: " + snap.solver.err)) +
             " · kind=" + snap.solver.kind + " · source=" + snap.solver.source)
          : "never ran"),
        "model: " + (snap.model
          ? ("forId=" + snap.model.forId + " · " + (snap.model.answer || ("err: " + snap.model.err)))
          : "—"),
        "trust: " + (snap.trust ? (snap.trust.ok + " ok / " + snap.trust.bad + " bad" +
          (snap.trust.banned ? " · BANNED" : "")) : "—"),
        "bearer: " + (snap.hasBearer ? "harvested" : "missing"),
        "solver probe: " + (snap.solverProbe ? (snap.solverProbe.ok ? "ok" : String(snap.solverProbe.error || "failed")) : "not probed"),
        "zearn: " + (snap.zearn
          ? ("task=" + (snap.zearn.taskId || "?") + " · type=" + (snap.zearn.taskType || "?") +
             " · answers=" + snap.zearn.answerCount +
             (snap.zearn.lastTruthId ? (" · truth=" + snap.zearn.lastTruthId + " (" + snap.zearn.lastTruthSource + ")") : ""))
          : "—")
      ].join("\n")) + "</div></div>";

    /* the events */
    html += '<div class="dlocal-card"><h4>Events</h4><div class="dlocal-dbg-list">';
    var shown = 0;
    for (var i = DBG.events.length - 1; i >= 0 && shown < 400; i--) {
      var e = DBG.events[i];
      if (!dbgEventMatches(e, f)) continue;
      shown++;
      html += '<div class="dlocal-dbg-ev ' + esc(e.lvl) + '">' +
        esc(e.clock + " [" + e.lvl + "] (" + e.cat + ") " + dbgEventText(e)) + "</div>";
    }
    if (!shown) html += '<div class="dlocal-sub">nothing matches the filter</div>';
    html += "</div></div>";

    /* the captured bodies */
    html += '<div class="dlocal-card"><h4>Captured bodies</h4>';
    if (!DBG.bodies.length) html += '<div class="dlocal-sub">nothing captured yet</div>';
    for (var b = DBG.bodies.length - 1; b >= 0; b--) {
      var body = DBG.bodies[b];
      html += '<div class="dlocal-sub">' + esc(body.clock + " · " + body.size + " bytes · " + body.url) + "</div>";
      if (body.keys) html += '<div class="dlocal-sub">keys: ' + esc(body.keys.join(", ")) + "</div>";
      html += '<pre class="dlocal-dbg-body">' + esc(String(body.text || "").slice(0, 20000)) + "</pre>";
    }
    html += "</div>";

    /* the probes */
    html += '<div class="dlocal-card"><h4>Probes</h4>';
    if (!DBG.probes.length) {
      html += '<div class="dlocal-sub">no probe yet — press “Probe the page” to record what this platform actually holds</div>';
    }
    for (var p = DBG.probes.length - 1; p >= 0; p--) {
      var pr = DBG.probes[p];
      html += '<div class="dlocal-sub">' + esc((pr.at || "") + " · " + (pr.kind || "probe")) + "</div>";
      html += '<pre class="dlocal-dbg-body">' + esc(JSON.stringify(pr, null, 2).slice(0, 20000)) + "</pre>";
    }
    html += "</div>";

    setHtml("dlocal-debug", html);

    /* wiring */
    var on = function (id, fn) {
      var el = hudQ(id);
      if (el) el.onclick = fn;
      return el;
    };
    on("dlocal-dbg-copy", function () { dbgCopy(JSON.stringify(dbgExport(), null, 2), "the JSON trace"); });
    on("dlocal-dbg-text", function () { dbgCopy(dbgExportText(), "the text trace"); });
    on("dlocal-dbg-dl", function () { dbgDownload(); });
    on("dlocal-dbg-probe", function () {
      dbgRunProbe().then(function (r) {
        loadDebugView();
        try {
          log("Probe finished: " + (r && r.kind ? r.kind : "probe") +
            (r && r.harvest && r.harvest.answers ? " · " + r.harvest.answers.length + " answers seen" : "") +
            (r && r.worldAvailable === false ? " · the page's own state was not reachable" : "") +
            " — now use “Copy the full report”.", "dlocal-ok");
        } catch (e) {}
      });
    });
    on("dlocal-dbg-report", function () {
      dbgRunProbe().then(function () {
        dbgCopy(dbgExportReport(), "the full report");
      });
    });
    on("dlocal-dbg-snap", function () {
      dbgSnapshot("manual");
      loadDebugView();
    });
    on("dlocal-dbg-refresh", function () { loadDebugView(); });
    on("dlocal-dbg-clear", function () {
      dbgClear();
      loadDebugView();
    });
    var lvl = hudQ("dlocal-dbg-level");
    if (lvl) lvl.onchange = function () { loadDebugView(); };
    var cat = hudQ("dlocal-dbg-cat");
    if (cat) cat.onchange = function () { loadDebugView(); };
    var q = hudQ("dlocal-dbg-q");
    if (q) q.oninput = function () { loadDebugView(); };

    /* restore the focus the re-render took away */
    try {
      if (active && active.id) {
        var back = hudQ(active.id);
        if (back && back !== active) {
          back.focus();
          if (back.setSelectionRange && typeof caret === "number") {
            try { back.setSelectionRange(caret, caret); } catch (e) {}
          }
        }
      }
    } catch (e) {}
  }

  function dbgCopy(text, what) {
    var done = function () { log("Copied " + (what || "the trace") + " to the clipboard.", "dlocal-ok"); };
    var fail = function (e) {
      try {
        var ta = document.createElement("textarea");
        ta.value = text;
        ta.style.position = "fixed";
        ta.style.left = "-9999px";
        document.body.appendChild(ta);
        try {
          ta.select();
          document.execCommand("copy");
        } finally {
          document.body.removeChild(ta);   // never leave the node behind
        }
        done();
      } catch (err) {
        log("Could not copy: " + (e && e.message ? e.message : e), "dlocal-err");
      }
    };
    try {
      if (navigator.clipboard && navigator.clipboard.writeText) {
        navigator.clipboard.writeText(text).then(done, fail);
        return;
      }
    } catch (e) {}
    fail(null);
  }

  function dbgDownload() {
    try {
      var data = JSON.stringify(dbgExport(), null, 2);
      var blob = new Blob([data], { type: "application/json" });
      var url = URL.createObjectURL(blob);
      var a = document.createElement("a");
      a.href = url;
      a.download = "delta-local-trace-" + new Date().toISOString().replace(/[:.]/g, "-") + ".json";
      document.body.appendChild(a);
      a.click();
      document.body.removeChild(a);
      setTimeout(function () { URL.revokeObjectURL(url); }, 2000);
      log("Trace downloaded.", "dlocal-ok");
    } catch (e) {
      log("Download failed: " + e.message, "dlocal-err");
    }
  }

  function dbgSchedulePaint() {
    if (DBG.paintTimer) return;
    DBG.paintTimer = setTimeout(function () {
      DBG.paintTimer = null;
      try {
        if (state.tab === "debug") loadDebugView();
      } catch (e) {}
    }, 600);
  }

  /* ======================================================================
   * READ-ONLY PAGE ADAPTER
   * ==================================================================== */

  function visibleText(el) {
    if (!el) return "";
    var t = el.innerText || el.textContent || "";
    return t.replace(/\s+\n/g, "\n").trim();
  }

  function findCounter() {
    var body = document.body ? visibleText(document.body) : "";
    var m = body.match(/(?:Question|Problem|Q)\s*(\d{1,3})\s*(?:of|\/)\s*(\d{1,3})/i);
    if (m) return { i: clamp(+m[1], 1, 999), n: clamp(+m[2], 1, 999), matched: true };

    // progress dots / pills fallback
    var dots = document.querySelectorAll("[class*='progress'] [class*='dot'], [class*='Progress'] li");
    if (dots && dots.length > 3) {
      var done = 0;
      Array.prototype.forEach.call(dots, function (d) {
        var c = (d.className || "") + " " + ((d.getAttribute && d.getAttribute("class")) || "");
        if (/active|done|complete|filled|current/i.test(c)) done++;
      });
      if (done > 0) return { i: clamp(done, 1, dots.length), n: dots.length, matched: true };
    }
    return { i: state.counter.i || 1, n: state.counter.n || 20, matched: false };
  }

  var PROMPT_SELECTORS = [
    "#question-region", "#problemBody", "#problem-body", "#problembody",
    ".question-region", "[class*='question-question-container']", "[class*='ProblemBody']",
    "#problemQuestionArea", "#problemGraphArea", ".question", "[id*='problem']"
  ];

  /* v0.4.1: STRONG problem containers only. These are the shells the
   * platforms use for the *open problem* (not for the assignment list),
   * so their presence is proof that a question is really on screen.
   * v0.4.2 (live DeltaMath research): the student app renders the question
   * into #problemPrompt (inside #mathBlock); the .question-page/.problem-page
   * shells are empty KaTeX line containers, so they prove nothing. */
  var PROBLEM_SELECTORS = [
    "#problemPrompt", "#mathBlock",
    ".display-problem.question-page", ".display-problem", ".question-page", ".problem-page",
    ".answerArea", "#innerAnswerForm", "answer-form-one",
    "#question-region", "#problemBody", "#problem-body", "#problembody",
    ".question-region", "[class*='question-question-container']", "[class*='ProblemBody']",
    "#problemQuestionArea", "#problemGraphArea"
  ];

  /* answer widgets exist only while a problem is open */
  var ANSWER_WIDGET_SELECTORS = [
    ".answerArea", "#innerAnswerForm", "answer-form-one",
    "#answer_area", "#answer-block", ".mq-editable-field", "#submit-answer-form"
  ];


  /* looks like a real question rather than a navigation tile */
  function looksLikeQuestion(text) {
    if (!text) return false;
    var t = String(text);
    if (t.length < 12 || t.length > 4000) return false;
    if (/\?|evaluate|simplify|express|solve|find|graph|factor|rewrite|compute/i.test(t)) return true;
    if (/\d\s*[-+*/^]\s*\d/.test(t)) return true;
    if (/\\frac|\\sqrt|\\begin\{|=\s*-?\d/.test(t)) return true;
    return false;
  }

  function findProblemContainer(counterOk) {
    /* first selector that yields a problem container wins, so the QUESTION
     * page beats the solution page / answer area */
    for (var s = 0; s < PROBLEM_SELECTORS.length; s++) {
      var sel = PROBLEM_SELECTORS[s];
      var isWidget = ANSWER_WIDGET_SELECTORS.indexOf(sel) !== -1;
      var nodes;
      try { nodes = document.querySelectorAll(sel); } catch (e) { continue; }
      var found = null;
      Array.prototype.forEach.call(nodes, function (el) {
        if (found) return;
        if (!el || el.closest("#dlocal-root, #dlocal-hud")) return;
        var t = visibleText(el);
        if (t.length < 12 || t.length >= 4000) return;
        if (isWidget || looksLikeQuestion(t) || counterOk) found = el;
      });
      if (found) return found;
    }
    return null;
  }



  function readPrompt() {
    var best = null, bestLen = 0;
    var counterInfo = findCounter();
    var inputInfo = sniffInput();
    var problemEl = findProblemContainer(counterInfo.matched);
    if (problemEl) {
      best = problemEl;
      bestLen = visibleText(problemEl).length;
    } else {
      PROMPT_SELECTORS.forEach(function (sel) {
        var nodes;
        try { nodes = document.querySelectorAll(sel); } catch (e) { return; }
        Array.prototype.forEach.call(nodes, function (el) {
          if (!el || el.closest("#dlocal-root, #dlocal-hud")) return;
          var t = visibleText(el);
          if (t.length > bestLen && t.length < 4000) { best = el; bestLen = t.length; }
        });
      });
    }
    if (!best || bestLen < 12) best = document.body;
    if (!best) return null;

    var text = visibleText(best).slice(0, 4000);

    // TeX from MathJax / KaTeX (survives blocked text selection)
    var tex = [];
    try {
      Array.prototype.forEach.call(
        best.querySelectorAll('script[type="math/tex"], annotation[encoding="application/x-tex"], .katex-mathml annotation'),
        function (n) { var t = (n.textContent || "").trim(); if (t && tex.indexOf(t) === -1) tex.push(t); }
      );
    } catch (e) {}

    var imgs = [];
    try {
      Array.prototype.forEach.call(best.querySelectorAll("img"), function (n) {
        var a = n.getAttribute("alt") || n.getAttribute("aria-label") || "";
        if (a && a.length > 1 && imgs.indexOf(a) === -1) imgs.push(a);
      });
    } catch (e) {}

    var lower = text.toLowerCase();
    var subparts = (text.match(/(?:^|\n)\s*[a-d]\)/gi) || []).length;

    /* v0.4.1: is a REAL problem open? The timer must not run on the
     * assignment list, the dashboard or any other non-question page.
     * Proof = a strong problem container, or an answer widget together
     * with a matched "question x of y" counter. */
    var isProblem = false;
    if (problemEl) isProblem = true;
    else if (inputInfo && inputInfo.kind !== "unknown" && counterInfo && counterInfo.matched) isProblem = true;

    return {
      text: text,
      tex: tex,
      images: imgs,
      hasFigure: imgs.length > 0,
      subparts: Math.max(0, subparts - 1),
      chars: text.length,
      lower: lower,
      isProblem: isProblem,
      inputKind: inputInfo ? inputInfo.kind : "unknown",
      counterMatched: !!(counterInfo && counterInfo.matched)
    };
  }


  function sniffInput() {
    var sels = [
      "#innerAnswerForm input[type=text]",
      "input.answer-block",
      ".answer-block input[type=text]",
      "[class*='answer'] input[type=text]",
      "[class*='AnswerInput']",
      "input[name='answer']",
      "#answerInput",
      "form input[type=text]"
    ];
    var input = null;
    for (var i = 0; i < sels.length && !input; i++) {
      try { input = document.querySelector(sels[i]); } catch (e) {}
    }
    var mc = document.querySelectorAll("#innerAnswerForm input[type=radio], [class*='choice'][role='radio'], [role='radio']");
    var dd = document.querySelectorAll("#innerAnswerForm select, [class*='answer'] select");
    /* DeltaMath renders the answer box with MathQuill, not <input> */
    var mq = document.querySelectorAll("#innerAnswerForm .mathquill-editable, #innerAnswerForm .mq-editable-field, .answer-block .mathquill-editable, .mq-editable-field");

    if (mc && mc.length > 1) return { kind: "multiple_choice", el: mc[0], count: mc.length };
    if (dd && dd.length) return { kind: "dropdown", el: dd[0], count: dd.length };
    if (input) return { kind: "free_response", el: input, count: 1 };
    if (mq && mq.length) return { kind: "free_response", el: mq[0], count: mq.length };
    return { kind: "unknown", el: null, count: 0 };
  }


  function inferSkill(prompt) {
    if (state.solveSkill && state.solveSkill.skill) return state.solveSkill.skill.name;
    if (!prompt) return "unknown";
    var t = prompt.lower;
    var map = [
      [/factor|gcf|trinomial/, "factoring"],
      [/quadratic|parabola|vertex/, "quadratics"],
      [/slope|linear|y\s*=\s*mx/, "linear"],
      [/system|elimination|substitution/, "systems"],
      [/inequalit/, "inequalities"],
      [/logarithm|\blog\b|\bln\b/, "logarithms"],
      [/sin|cos|tan|trig/, "trigonometry"],
      [/derivative|limit|integral/, "calculus"],
      [/exponent|power rule|simplify the expression/, "exponents"],
      [/radical|square root|sqrt/, "radicals"],
      [/fraction|rational|denominator/, "rational"],
      [/word problem|application|how many|how much/, "applications"],
      [/graph|plot|coordinate/, "graphing"],
      [/area|perimeter|volume|triangle|circle/, "geometry"],
      [/percent|proportion|ratio/, "proportions"]
    ];
    for (var i = 0; i < map.length; i++) if (map[i][0].test(t)) return map[i][1];
    return "general";
  }

  /* ======================================================================
   * COMPLEXITY ESTIMATOR  (v0.3 §1)
   * ==================================================================== */
  var SKILL_DELTA = {
    arithmetic: -0.55, "order of operations": -0.55, exponents: -0.20,
    "one step": -0.40, linear: -0.10, proportions: -0.10,
    general: 0.00, "two step": 0.00,
    systems: 0.22, inequalities: 0.22,
    quadratics: 0.38, factoring: 0.38,
    rational: 0.52, radicals: 0.52,
    logarithms: 0.60, trigonometry: 0.60,
    applications: 0.50, "word problem": 0.50,
    geometry: 0.62, graphing: 0.42, calculus: 0.66
  };

  function estimateComplexity(prompt, input, skill) {
    var d = 0;
    var key = String(skill || "").toLowerCase();
    var best = 0;
    Object.keys(SKILL_DELTA).forEach(function (k) {
      if (key.indexOf(k) !== -1 && Math.abs(SKILL_DELTA[k]) > Math.abs(best)) best = SKILL_DELTA[k];
    });
    d += best;

    if (prompt) {
      if (prompt.subparts) d += 0.55 * prompt.subparts;
      if (prompt.hasFigure) d += 0.42;
      if (prompt.chars > 120) d += 0.28;
      if (/how many|how much|find the|determine the|explain/i.test(prompt.text)) d += 0.15;
      if (/(?:two|both|all|list|ordered pair|solution set)/i.test(prompt.text)) d += 0.30;
      if (/simplif|reduce|exact form|radical|rationaliz/i.test(prompt.text)) d += 0.25;
    }
    if (input && input.kind === "multiple_choice") d -= 0.48;
    if (input && input.kind === "dropdown") d -= 0.62;

    var c = clamp((d + 1.0) / 3.2, 0, 1);
    return { delta: d, c: c, tier: tierFor(d) };
  }

  function tierFor(d) {
    if (d < -0.35) return "trivial";
    if (d < 0.15) return "easy";
    if (d < 0.75) return "medium";
    if (d < 1.5) return "hard";
    return "brutal";
  }

  /* ======================================================================
   * PLANNER — floor 0.80, beta-scaled, N-quantised, pre-committed
   * ==================================================================== */
  var ERROR_TAXONOMY = [
    { cls: "sign_error", hint: "drop or misapply a negative sign somewhere in the last step" },
    { cls: "distribution_error", hint: "distribute over only the first term: a(b+c) -> ab + c" },
    { cls: "coefficient_drop", hint: "solve the equation but forget to divide by the coefficient" },
    { cls: "arithmetic_slip", hint: "a single small arithmetic mistake in a middle step" },
    { cls: "order_of_operations", hint: "evaluate left-to-right instead of following precedence" },
    { cls: "incomplete_simplify", hint: "correct value but left unsimplified" },
    { cls: "inequality_flip", hint: "forget to flip the inequality when dividing by a negative" },
    { cls: "rounding_early", hint: "round an intermediate value and carry the error" },
    { cls: "flip_factors", hint: "correct factors but with the signs swapped between them" },
    { cls: "decimal_slip", hint: "decimal point in the wrong place" }
  ];

  function planAssignment(N, skill, isTest) {
    var p = ensureProfile();
    var seed = hash(p.seed + "|" + state.sessionKey);
    var rng = mulberry32(seed);

    // theta random walk (mean-reverting AR(1))
    p.theta = p.theta + 0.35 * (p.muTheta - p.theta) + 0.022 * rngNormal(rng);
    p.theta = clamp(p.theta, 0.60, 0.99);

    var kappa = isTest ? 9 : CFG.KAPPA;
    var mu = clamp((p.theta - CFG.FLOOR) / (1 - CFG.FLOOR), 0.02, 0.98);
    var s = CFG.FLOOR + (1 - CFG.FLOOR) * rngBeta(rng, mu * kappa, (1 - mu) * kappa);

    var minCorrect = Math.ceil(CFG.FLOOR * N);
    var c = clamp(Math.round(s * N), minCorrect, N);

    // perfect-score budget
    if (p.perfectRun >= 2 && c === N) c = N - 1;
    if (c === N && rng() > CFG.PERFECT_RATE + 0.5) c = N - 1;

    var k = N - c;

    // miss positions: never in first 3, rarely last, no adjacency at low k
    var pool = [];
    for (var q = 4; q <= N; q++) pool.push(q);
    var positions = [];
    var guard = 0;
    while (positions.length < k && guard++ < 400) {
      var cand = pool[Math.floor(rng() * pool.length)];
      if (positions.indexOf(cand) !== -1) continue;
      if (cand === N && rng() < 0.75) continue;
      if (k < N / 3 && positions.some(function (x) { return Math.abs(x - cand) === 1; }) && rng() < 0.7) continue;
      positions.push(cand);
    }
    positions.sort(function (a, b) { return a - b; });

    var classes = positions.map(function () { return rngPick(rng, ERROR_TAXONOMY); });
    var hints = rng() < CFG.HINT_RATE ? 1 + Math.floor(rng() * 3) : 0;

    var plan = {
      key: state.sessionKey,
      N: N, skill: skill, isTest: !!isTest,
      targetScore: c / N,
      correct: c, misses: k,
      missPositions: positions,
      missClasses: classes,
      hints: hints,
      consumed: {},
      createdAt: now(),
      plannedSeconds: 0
    };

    p.perfectRun = (c === N) ? p.perfectRun + 1 : 0;
    lsSet("dlocal_profile", p);

    state.ledger.push({
      key: plan.key, N: N, skill: skill, correct: c, score: c / N,
      misses: k, hints: hints, at: now(), realized: null
    });
    if (state.ledger.length > 200) state.ledger.shift();
    lsSet("dlocal_ledger", state.ledger);

    log("Planned: " + c + "/" + N + " (" + Math.round(100 * c / N) + "%) · " + k + " miss(es) · " + hints + " hint(s)", "dlocal-ok");
    return plan;
  }

  /* ======================================================================
   * TIMING MODEL
   * ==================================================================== */
  var TIMING_BLOCK = 5;
  var TIMING_PACE = { warm: 0.30, cruise: 0, fatigue: 0.12 };

  function paceForIndex(i, N) {
    if (i <= 3) return TIMING_PACE.warm;
    if (N >= 12 && i > N - Math.max(2, Math.round(N * 0.15))) return TIMING_PACE.fatigue;
    return TIMING_PACE.cruise;
  }

  function dwellSeconds() {
    var rng = mulberry32(hash(state.sessionKey + "|D|" + state.counter.i + "|" + state.solveSeq));
    return clamp(rngLogNormal(rng, CFG.DWELL_MU, CFG.DWELL_SIG), 2, 18);
  }

  function entrySeconds(chars) {
    var pad = CFG.ENTRY_PAD;
    return Math.max(3, (chars / Math.max(2, state.rate)) * pad);
  }

  /* ---- typing rate calibration (passive) ---- */
  function noteKeystroke() {
    var t = now();
    if (state._lastKey) {
      var dt = t - state._lastKey;
      if (dt > 20 && dt < 2000) {
        state.keyIntervals.push(dt);
        if (state.keyIntervals.length > 120) state.keyIntervals.shift();
        if (state.keyIntervals.length >= 12) {
          var sorted = state.keyIntervals.slice().sort(function (a, b) { return a - b; });
          var med = sorted[Math.floor(sorted.length / 2)];
          state.rate = clamp(1000 / Math.max(60, med), 1.5, 9);
        }
      }
    }
    state._lastKey = t;
  }

  /* ---- typo counter (passive) ----------------------------------------
   * A character typed and erased within a second counts as a slip. This
   * only reads real key events; nothing is ever injected. */
  function noteTypoKey(e) {
    var t = now();
    if (e.key === "Backspace" || e.key === "Delete") {
      if (state._lastType && (t - state._lastType) < 1500) {
        state.typos = (state.typos || 0) + 1;
        state._lastType = 0;
      }
    } else if (e.key && e.key.length === 1) {
      state._lastType = t;
    }
  }


  /* ======================================================================
   * TIMING MODEL (v0.4) — personal residual factors per (skill x tier)
   * ---------------------------------------------------------------------
   *   T_ref   = 0.5 * your reference seconds + 0.5 * band baseline
   *   T_plan  = T_ref * residual factor * pace(i,N) * mode lambda * stuck
   *   residual: log-normal around the plan with a sigma floor
   *
   * The residual factor is an EMA of (actual / planned) for that bucket, so
   * the planner converges on YOUR pace instead of a population average.
   * Everything is local (localStorage), nothing is uploaded.
   * ==================================================================== */

  var TIER_MID = { trivial: -0.55, easy: -0.10, medium: 0.45, hard: 1.10, brutal: 1.80 };
  var SIGMA_FLOOR = 0.22;

  function residualKey(skill, tier) {
    return String(skill || "general").toLowerCase() + "|" + String(tier || "medium").toLowerCase();
  }

  function residualEntry(skill, tier) {
    var key = residualKey(skill, tier);
    if (!state.residual[key]) {
      state.residual[key] = { factor: 1, n: 0, sigma: null, lastRatio: null, updatedAt: 0 };
    }
    return state.residual[key];
  }

  function bandBaseline(tier) {
    var mid = TIER_MID[String(tier || "medium").toLowerCase()];
    if (mid == null) mid = 0.45;
    return CFG.T0 * Math.exp(mid);
  }

  /* your own median seconds in this (skill x tier) bucket, or null */
  function learnedRefSeconds(skill, tier) {
    var wantSkill = String(skill || "general").toLowerCase();
    var wantTier = String(tier || "medium").toLowerCase();
    var vals = state.obs.filter(function (o) {
      if (!o || !(o.totalSec >= 2)) return false;
      if (String(o.skill || "general").toLowerCase() !== wantSkill) return false;
      if (!o.tier) return true;
      return String(o.tier).toLowerCase() === wantTier;
    }).map(function (o) { return o.totalSec; });
    if (vals.length < 4) return null;
    vals.sort(function (a, b) { return a - b; });
    return vals[Math.floor(vals.length / 2)];
  }

  /* T_ref: half your measured pace, half the population band */
  function refSeconds(skill, tier, cx) {
    var band = bandBaseline(tier);
    var base = CFG.T0 * Math.exp((cx && cx.delta) || 0);
    var learned = learnedRefSeconds(skill, tier);
    return 0.5 * (learned != null ? learned : base) + 0.5 * band;
  }

  /* deterministic expectation (no residual noise) */
  function planSeconds(cx, i, N, skill) {
    var tier = (cx && cx.tier) || "medium";
    var e = residualEntry(skill, tier);
    var lam = CFG.MODE_LAMBDA[S.mode] || 0.58;
    var ref = refSeconds(skill, tier, cx);
    return ref * e.factor * Math.exp(paceForIndex(i, N)) * lam;
  }

  /* the actual hold time for this question */
  function readSeconds(cx, i, N, isMiss, skill) {
    var seed = hash(state.sessionKey + "|T|" + i + "|" + Math.round((cx.delta || 0) * 1000) + "|" + (cx.tier || "medium"));
    var rng = mulberry32(seed);

    var tier = (cx && cx.tier) || "medium";
    var e = residualEntry(skill, tier);
    var lam = CFG.MODE_LAMBDA[S.mode] || 0.58;
    lam = Math.max(0.12, lam * Math.exp(0.05 * rngNormal(rng)));

    var sigma = Math.max(SIGMA_FLOOR, e.sigma != null ? e.sigma : CFG.SIGMA);
    sigma = sigma * Math.exp(CFG.SIGMA_DRIFT * rngNormal(rng));

    var ref = refSeconds(skill, tier, cx);
    var plan = ref * e.factor * Math.exp(paceForIndex(i, N)) * lam;

    var lnT = Math.log(Math.max(1, plan)) + sigma * rngNormal(rng);
    var T = Math.exp(lnT);

    var stuck = rng() < CFG.STUCK_RATE;
    if (isMiss && rng() < 0.60) stuck = true;
    if (stuck) T *= 2.2 + rng() * 2.3;

    T = clamp(T, CFG.MIN_SEC, CFG.MIN_SEC * CFG.MAX_SEC_MULT * 4);
    return { seconds: T, stuck: stuck, sigmaA: sigma, plan: plan, ref: ref, factor: e.factor, tier: tier };
  }

  /* fold one observation back into the bucket */
  function recordResidual(skill, tier, actualSec, plannedSec) {
    if (!(actualSec >= 2) || !(plannedSec >= 1)) return null;
    var e = residualEntry(skill, tier);
    var ratio = clamp(actualSec / plannedSec, 0.2, 6);
    var k = Math.min(0.35, 0.30 / Math.sqrt(e.n + 1) + 0.05);
    e.factor = clamp((1 - k) * e.factor + k * ratio, 0.35, 3.5);
    var absLog = Math.abs(Math.log(ratio));
    e.sigma = e.sigma == null ? absLog : (1 - k) * e.sigma + k * absLog;
    e.n = Math.min(500, e.n + 1);
    e.lastRatio = ratio;
    e.updatedAt = now();

    var keys = Object.keys(state.residual);
    if (keys.length > 60) {
      keys.sort(function (a, b) { return state.residual[a].n - state.residual[b].n; });
      for (var i = 0; i < keys.length - 60; i++) delete state.residual[keys[i]];
    }
    lsSet("dlocal_residual", state.residual);
    return e;
  }

  function residualStatus() {
    return Object.keys(state.residual).map(function (k) {
      var e = state.residual[k] || {};
      var parts = k.split("|");
      return {
        skill: parts[0], tier: parts[1],
        factor: e.factor || 1, n: e.n || 0,
        sigma: e.sigma, ready: (e.n || 0) >= 4
      };
    }).sort(function (a, b) { return b.n - a.n; });
  }

  /* ======================================================================
   * SELF-CALIBRATION (v0.3) — tune the pacing engine to YOU, offline.
   * On every observed question we update a per-skill log-time mean (EMA)
   * and use it to nudge planned read times. No upload, no profile server.
   * ==================================================================== */
  function calibEntry(skill) {
    var key = String(skill || "general").toLowerCase();
    if (!state.calib[key]) {
      state.calib[key] = { mu: null, n: 0, w: 0.25 };
    }
    return state.calib[key];
  }

  function recordCalib(skill, totalSec) {
    if (!(totalSec >= 4 && totalSec <= 600)) return; // ignore abandoned/idle tabs
    var e = calibEntry(skill);
    var lt = Math.log(totalSec);
    if (e.mu == null) { e.mu = lt + (Math.log(CFG.T0) - lt) * 0.5; }
    var k = Math.min(0.35, 0.30 / Math.sqrt(e.n + 1) + 0.05);
    e.mu = (1 - k) * e.mu + k * lt;
    e.n = Math.min(400, e.n + 1);
    if (Object.keys(state.calib).length > 40) {
      // prune least-used entries
      var ks = Object.keys(state.calib);
      ks.sort(function (a, b) { return state.calib[a].n - state.calib[b].n; });
      for (var i = 0; i < Math.max(0, ks.length - 40); i++) delete state.calib[ks[i]];
    }
    lsSet("dlocal_calib", state.calib);
  }

  // population ln-mean for this question (prior)
  function popLnMean(cx, i, N) {
    return Math.log(CFG.T0) + (cx.delta || 0) + paceForIndex(i, N);
  }

  // blend factor for personal calibration (grows with evidence, capped)
  function calibBlend(n) {
    return clamp(n / (n + 24), 0, 0.60);
  }

  // returns personal mean-shift (in log-space) for this skill, or 0
  function personalShift(skill) {
    var e = state.calib[String(skill || "").toLowerCase()];
    if (!e || e.mu == null || e.n < 8) return 0;
    var d = clamp(e.mu - Math.log(CFG.T0), -1.2, 1.2);
    return d * calibBlend(e.n);
  }

  function calibStatus() {
    var rows = Object.keys(state.calib).map(function (k) {
      var e = state.calib[k];
      if (e.mu == null) return null;
      return {
        skill: k, n: e.n,
        shift: Math.exp(personalShift(k)),
        ready: e.n >= 8
      };
    }).filter(Boolean).sort(function (a, b) { return b.n - a.n; });
    return rows;
  }
  /* ======================================================================
   * KEYBOARD-SAFE ENCODER  (v0.4 §3.2)
   * ==================================================================== */
  var UNI = [
    [/\u2212/g, "-"], [/\u2013|\u2014/g, "-"], [/\u00d7|\u22c5|\u00b7/g, "*"],
    [/\u00f7/g, "/"], [/\u00b2/g, "^2"], [/\u00b3/g, "^3"], [/\u00b9/g, "^1"],
    [/\u2070/g, "^0"], [/\u2074/g, "^4"], [/\u2075/g, "^5"], [/\u2076/g, "^6"],
    [/\u2077/g, "^7"], [/\u2078/g, "^8"], [/\u2079/g, "^9"],
    [/\u221a/g, "sqrt"], [/\u03c0/g, "pi"], [/\u03b8/g, "theta"], [/\u03b1/g, "alpha"],
    [/\u2264/g, "<="], [/\u2265/g, ">="], [/\u2260/g, "!="], [/\u221e/g, "infinity"],
    [/\u00b0/g, "deg"], [/\u2032|\u2019/g, "'"], [/\u2208/g, "in"]
  ];

  var LATEX_WORDS = {
    rightarrow: "->", to: "->", Rightarrow: "=>", leftarrow: "<-", gets: "<-",
    Leftarrow: "<=", leftrightarrow: "<->", infty: "infinity", ldots: "...",
    cdots: "...", leq: "<=", geq: ">=", neq: "!=", approx: "~", equiv: "=",
    pm: "+/-", mp: "-/+", langle: "<", rangle: ">", lfloor: "[", rfloor: "]",
    lceil: "[", rceil: "]", degree: "deg", circ: "deg", angle: "angle",
    triangle: "triangle", perp: "perp", parallel: "parallel", cdot: "*",
    times: "*", div: "/", quad: " ", qquad: " ", newline: " ", linebreak: " ",
    alpha: "alpha", beta: "beta", gamma: "gamma", delta: "delta",
    theta: "theta", lambda: "lambda", mu: "mu", sigma: "sigma", omega: "omega",
    rho: "rho", phi: "phi", epsilon: "epsilon", tau: "tau"
  };

  function stripLatex(s) {
    s = String(s);
    s = s.replace(/\$\$?/g, "");
    s = s.replace(/\\[dt]?frac\s*\{([^{}]*)\}\s*\{([^{}]*)\}/g, "($1)/($2)");
    s = s.replace(/\\sqrt\s*\[[^\]]*\]\s*\{([^{}]*)\}/g, "($1)^(1/3)");
    s = s.replace(/\\sqrt\s*\{([^{}]*)\}/g, "sqrt($1)");
    /* the size modifiers only - "\rightarrow" must survive */
    s = s.replace(/\\(?:left|right)(?![a-zA-Z])\s*/g, "");
    s = s.replace(/\\cdot|\\times/g, "*");
    s = s.replace(/\\div/g, "/");
    s = s.replace(/\\pi/g, "pi");
    s = s.replace(/\\(sin|cos|tan|log|ln|exp|arcsin|arccos|arctan)/g, "$1");
    s = s.replace(/\\text\s*\{([^{}]*)\}/g, "$1");
    s = s.replace(/\^\{([^{}]*)\}/g, "^$1");
    s = s.replace(/_\{([^{}]*)\}/g, "_$1");
    s = s.replace(/\\,|\\;|\\!|\\ /g, "");
    s = s.replace(/\\([a-zA-Z]+)/g, function (m, n) {
      return LATEX_WORDS[n] !== undefined ? LATEX_WORDS[n] : "";
    });
    s = s.replace(/[{}]/g, "");
    return s;
  }

  function encodeAnswer(raw) {
    var s = stripLatex(raw);
    UNI.forEach(function (pair) { s = s.replace(pair[0], pair[1]); });
    s = s.replace(/\s+/g, " ").trim();
    s = s.replace(/\s*([+\-*/^(),=<>!])\s*/g, "$1");
    s = s.replace(/(^|[^a-zA-Z])sqrt\(/g, "$1sqrt(");
    s = s.replace(/\s+/g, "");

    var asciiSafe = /^[\x20-\x7E]*$/.test(s);
    var ambiguous = /(?:^|[^a-zA-Z])[lO0]/.test(s) && /[lO0]/.test(s);

    // "x = 5" -> offer the RHS as primary when a plain value box is expected
    var m = s.match(/^[a-zA-Z](?:\([^)]*\))?=(.+)$/);
    var primary = s, alt = null;
    if (m && m[1] && m[1].length <= 24 && !/[,<>]/.test(m[1])) {
      primary = m[1];
      alt = s;
    }
    return {
      text: primary,
      alt: alt,
      full: s,
      asciiSafe: asciiSafe,
      ambiguous: ambiguous,
      chars: primary.length
    };
  }

  /* v0.3: multiple-choice/free-text answers must keep their words — only
   * fix unicode minus, LaTeX, and stray edge whitespace. */
  function encodeChoice(raw) {
    var s = stripLatex(raw);
    UNI.forEach(function (pair) { s = s.replace(pair[0], pair[1]); });
    s = String(s).replace(/\s+/g, " ").trim();
    var asciiSafe = /^[\x20-\x7E]*$/.test(s);
    return {
      text: s,
      alt: null,
      full: s,
      asciiSafe: asciiSafe,
      ambiguous: false,
      chars: s.length,
      isText: true
    };
  }

  /* ======================================================================
   * VERIFIER — numeric equivalence (no CAS available in-page)
   * ==================================================================== */
  function toJsExpr(s) {
    return String(s)
      .replace(/\^/g, "**")
      .replace(/sqrt\(/g, "Math.sqrt(")
      .replace(/\bpi\b/g, "Math.PI")
      .replace(/\be\b(?!\w)/g, "Math.E")
      .replace(/(?<![a-zA-Z.])x(?![a-zA-Z])/g, "X");
  }

  function evalAt(expr, x) {
    try {
      var js = toJsExpr(expr);
      // eslint-disable-next-line no-new-func
      var f = new Function("X", "return (" + js + ");");
      var v = f(x);
      return (typeof v === "number" && isFinite(v)) ? v : NaN;
    } catch (e) { return NaN; }
  }

  function numericallyEquivalent(a, b) {
    var na = String(a).replace(/\s/g, ""), nb = String(b).replace(/\s/g, "");
    if (na === nb) return true;

    var fa = parseFloat(na), fb = parseFloat(nb);
    if (isFinite(fa) && isFinite(fb) && na.match(/^-?[\d.]+$/) && nb.match(/^-?[\d.]+$/)) {
      return Math.abs(fa - fb) < 1e-9;
    }

    var samples = [-3.7, -1.3, 0.6, 1.9, 2.4, 4.1];
    var agree = 0, valid = 0;
    for (var i = 0; i < samples.length; i++) {
      var va = evalAt(na, samples[i]), vb = evalAt(nb, samples[i]);
      if (!isFinite(va) || !isFinite(vb)) continue;
      valid++;
      if (Math.abs(va - vb) < 1e-6 * Math.max(1, Math.abs(va))) agree++;
    }
    return valid >= 3 && agree === valid;
  }

  function taxonomyFallback(answer, cls) {
    var a = String(answer).trim();
    switch (cls) {
      case "sign_error":
        if (/^-/.test(a)) return a.slice(1);
        return "-" + a;
      case "decimal_slip": {
        var n = parseFloat(a);
        if (isFinite(n) && n !== 0) return String(n / 10);
        return a + "0";
      }
      case "incomplete_simplify":
        return a + " (unsimplified)";
      default:
        return a;
    }
  }

  /* ======================================================================
   * BRAIN (v0.6) — the local model, and the only three jobs it may do
   * ---------------------------------------------------------------------
   *   1. complexity — label the question easy / medium / hard (tiny model,
   *                    grade-relative: the difficulty is rated from the
   *                    student's seat, not in the abstract)
   *   2. wrong      — write a realistic WRONG answer for a planned miss
   *   3. learn      — teacher-style explanation behind the Learn button
   *   3b. last resort (v0.6) — when the exact solver cannot do a problem
   *       type (graph-reading, free-form interpretation), the model answers
   *       it directly — always badged "model", always verified against the
   *       platform through the same trust flywheel.
   *
   * The brain NEVER answers where the platform payload or exact math can:
   * correct answers come from the platform's own local payload (DeltaMath
   * assignment payloads, Khan item data, Edpuzzle media API, ...) or from
   * the exact solver. When neither exists the HUD says so plainly (or
   * badges the model's last-resort answer) instead of inventing anything.
   *
   * Provider default: "omni" — the local OmniRoute gateway on
   * http://127.0.0.1:20128/v1. "ollama" points at http://127.0.0.1:11434/v1
   * through the solver's /proxy/ollama pipe (ollama 403s browser origins).
   * Model family: gemma4 — e2b for the classifier, e4b for the reasoner.
   * ==================================================================== */

  var BRAIN_PRESETS = {
    omni: {
      label: "OmniRoute (local gateway)",
      baseUrl: "http://127.0.0.1:20128/v1",
      classifier: "gemma4:e2b",
      reasoner: "gemma4:e4b"
    },
    ollama: {
      label: "Ollama (local)",
      baseUrl: "http://127.0.0.1:11434/v1",
      classifier: "gemma4:e2b",
      reasoner: "gemma4:e4b"
    },
    custom: {
      label: "custom OpenAI-compatible",
      baseUrl: "",
      classifier: "",
      reasoner: ""
    }
  };

  /* Build-time defaults. The NixOS packaging rewrites this one line, so a
   * declaratively configured machine starts with the right brain endpoint
   * and grade level. Anything the user saves in the Brain tab wins over
   * these — the `defaultsVersion` is what tells the two apart: when the
   * packaged defaults change, a profile that never customized them adopts
   * the new ones. */
  var BRAIN_DEFAULTS = {"provider":"ollama","baseUrl":"","reasonerModel":"","classifierModel":"","grade":"10th","defaultsVersion":2};

  var BRAIN_TIERS = ["trivial", "easy", "medium", "hard", "brutal"];
  var BRAIN_GRADES = ["6th", "7th", "8th", "9th", "10th", "11th", "12th", "undergrad"];

  function brainCfg() {
    var b = S.brain || {};
    var d = BRAIN_DEFAULTS || {};
    return {
      enabled: b.enabled !== false,
      provider: b.provider || d.provider || "ollama",
      baseUrl: b.baseUrl || d.baseUrl || "",
      key: b.key || "",
      classifierModel: b.classifierModel || d.classifierModel || "",
      reasonerModel: b.reasonerModel || d.reasonerModel || "",
      grade: b.grade || d.grade || "10th",
      classify: !!b.classifier
    };
  }

  /* v0.7.7: adopt the packaged defaults when the profile never customized
   * them. A machine whose brain endpoint moved (or whose gateway needs an
   * API key it does not have) must not keep talking to the old one. */
  function brainApplyDefaults() {
    try {
      var b = S.brain || (S.brain = {});
      var d = BRAIN_DEFAULTS || {};
      var v = d.defaultsVersion || 0;
      if (!v || b.defaultsVersion === v || b.customized) return false;
      b.provider = d.provider || b.provider;
      b.baseUrl = d.baseUrl || "";
      b.reasonerModel = d.reasonerModel || "";
      b.classifierModel = d.classifierModel || "";
      b.enabled = true;
      b.defaultsVersion = v;
      b.adoptedDefaults = true;
      try { saveSettings(); } catch (e) {}
      dbg("info", "brain", "adopted the packaged brain defaults", {
        provider: b.provider, baseUrl: b.baseUrl, reasoner: b.reasonerModel
      });
      return true;
    } catch (e) { return false; }
  }

  /* the student this brain speaks for — difficulty is rated from their seat.
   * An undergrad finds 10th-grade material easy; a 10th grader usually
   * does not. Every role's system prompt carries this. */
  function brainGradePhrase() {
    var g = brainCfg().grade;
    if (g === "undergrad") return "a university undergraduate";
    var m = String(g).match(/^(\d+)(th|st|nd|rd)$/);
    if (m) return "a " + g + " grade student";
    return "a " + g + " level student";
  }

  /* concrete below/at/above examples for the student's seat. Small models
   * follow examples far better than abstract instructions — without these,
   * an undergrad still rates 10th-grade work 'medium'. */
  function brainGradeExamples() {
    var g = brainCfg().grade;
    var ex = {
      "6th":  ["'What is 7 x 8?' -> easy (mastered years ago)",
               "'A shirt costs $40 and is 20% off. What do you pay?' -> medium (current grade-level percent work)",
               "'Solve 2x + 5 = 13.' -> hard (algebra, years ahead)"],
      "7th":  ["'What is 7 x 8?' -> easy (grade-school arithmetic, below their level)",
               "'Solve 2x + 5 = 13.' -> medium (current pre-algebra)",
               "'Find the slope of the line through (1,2) and (3,8).' -> hard (algebra, ahead of them)"],
      "8th":  ["'What is 7 x 8?' -> easy (below their level)",
               "'Find the slope of the line through (1,2) and (3,8).' -> medium (current intro-algebra)",
               "'Find the sum of (3x^2+2x) and (x^2-7x).' -> hard (polynomial work, ahead of them)"],
      "9th":  ["'Solve 2x + 5 = 13.' -> easy (middle-school algebra, below their level)",
               "'Find the sum of (3x^2+2x) and (x^2-7x).' -> medium (current Algebra 1 work)",
               "'Solve x^2 - 5x + 6 = 0.' -> hard (quadratics, late in their course)"],
      "10th": ["'Solve 2x + 5 = 13.' -> easy (Algebra 1, below their level)",
               "'Find the sum of (3x^2+2x) and (x^2-7x).' -> medium (current Algebra 2 / Geometry work)",
               "'Simplify (x^2+3x)/(x^2-9) and state the excluded values.' -> hard (rational expressions, late Algebra 2)"],
      "11th": ["'Find the sum of (3x^2+2x) and (x^2-7x).' -> easy (Algebra 2, below their level)",
               "'Simplify (x^2+3x)/(x^2-9) and state the excluded values.' -> medium (current Algebra 2 work)",
               "'Differentiate sin(x)*e^x.' -> hard (calculus, ahead of them)"],
      "12th": ["'Find the sum of (3x^2+2x) and (x^2-7x).' -> easy (below their level)",
               "'Differentiate sin(x)*e^x.' -> medium (current intro-calculus)",
               "'Prove whether the series sum(1/n^2) converges and find its value.' -> hard (undergraduate analysis)"],
      "undergrad": ["'What is 7 x 8?' -> easy (grade-school arithmetic, mastered long ago)",
                    "'Find the sum of (3x^2+2x) and (x^2-7x).' -> easy (high-school polynomial drill, below their level)",
                    "'Prove whether the series sum(1/n^2) converges and find its value.' -> medium (core undergraduate analysis)",
                    "'Evaluate the contour integral of f(z) over the unit circle.' -> hard (graduate complex analysis)"]
    };
    return ex[g] || ex["10th"];
  }

  function brainPreset() {
    var c = brainCfg();
    return BRAIN_PRESETS[c.provider] || BRAIN_PRESETS.omni;
  }

  function brainBaseUrl() {
    var c = brainCfg();
    var base = c.baseUrl || brainPreset().baseUrl || "";
    return String(base).replace(/\/+$/, "");
  }

  function brainModelFor(role) {
    var c = brainCfg();
    if (role === "classifier") return c.classifierModel || brainPreset().classifier;
    return c.reasonerModel || brainPreset().reasoner;
  }

  function brainLabel() {
    var c = brainCfg();
    if (!c.enabled) return "off";
    return c.provider + " · " + brainModelFor("reasoner") + " · " + brainBaseUrl();
  }

  /* ---- transport ------------------------------------------------------
   * A content script on https://www.deltamath.com cannot always reach a
   * loopback gateway (CORS). Direct fetch is tried first; if it fails we
   * relay through the extension background worker, which holds the host
   * permission. Nothing leaves the machine either way. */
  function brainRelay(url, options) {
    return new Promise(function (resolve, reject) {
      try {
        if (typeof chrome === "undefined" || !chrome.runtime || !chrome.runtime.sendMessage) {
          reject(new Error("brain unreachable (no relay available)"));
          return;
        }
        chrome.runtime.sendMessage({ type: "dlocal-fetch", url: url, options: options }, function (resp) {
          var err = chrome.runtime && chrome.runtime.lastError;
          if (err) { reject(new Error(err.message)); return; }
          if (!resp || !resp.ok) { reject(new Error((resp && resp.error) || "brain relay failed")); return; }
          resolve({
            ok: resp.status >= 200 && resp.status < 300,
            status: resp.status,
            text: function () { return Promise.resolve(resp.body || ""); },
            json: function () { return Promise.resolve(safeParse(resp.body) || {}); }
          });
        });
      } catch (e) { reject(e); }
    });
  }

  /* v0.7.12 review fix: loopback detection must PARSE the URL, not regex the
   * literal spelling — WHATWG normalization turns 0x7f000001, 2130706433,
   * 127.1 and 127.0.0.1. into hostname "127.0.0.1", and those spellings must
   * still be treated as loopback (routed to the relay, which refuses what it
   * does not allow) instead of falling through to a page-origin fetch. */
  function brainIsLoopback(url) {
    try {
      var u = new URL(String(url));
      if (u.protocol !== "http:") return false;
      var h = u.hostname;
      return h === "127.0.0.1" || h === "localhost" || h === "[::1]" || h === "::1";
    } catch (e) {
      return false;
    }
  }

  function brainRequest(url, options) {
    /* v0.7.12: a loopback brain endpoint is relayed when the relay's
     * allowlist covers it (the ollama provider goes through the solver's
     * /proxy/ollama* pipe, which IS allowlisted). Endpoints whose paths are
     * NOT on the allowlist (omniroute's /v1/* on 20128, ollama's /api/* on
     * 11434) are refused by the relay — and they keep the pre-0.7.12 route:
     * the page fetch. The relay itself never falls back; this fallback is
     * our own code, with a URL we build from our own settings, so the
     * allowlist still bounds what a compromised content script can reach. */
    var loopback = brainIsLoopback(url);
    if (loopback && typeof solverRelayAvailable === "function" && solverRelayAvailable()) {
      return solverRelayRaw(url, options, 300000, "brain").then(function (r) {
        return {
          ok: r.status >= 200 && r.status < 300,
          status: r.status,
          text: function () { return Promise.resolve(JSON.stringify(r.json)); },
          json: function () { return Promise.resolve(r.json); }
        };
      }, function (err) {
        /* v0.7.12 review fix: a loopback URL the allowlist refuses must FAIL,
         * never fall back to a page-origin fetch — that would reintroduce the
         * exact private-network request the relay exists to suppress (and the
         * baseUrl comes from page-writable localStorage, so the fallback
         * would let a page aim our own code at any loopback port). Non-loopback
         * URLs never come through this branch. */
        if (err && err.code === "blocked") {
          dbg("warn", "brain", "the relay refused this loopback endpoint; refusing it (no page fetch)", {
            url: String(url)
          });
        }
        throw err;
      });
    }
    return fetch(url, options).catch(function () { return brainRelay(url, options); });
  }

  /* ollama 403s browser-origin requests (page origin or chrome-extension://),
   * and /etc/systemd/system is read-only on NixOS so no runtime drop-in can
   * loosen OLLAMA_ORIGINS. The solver service is our own loopback pipe
   * already speaking CORS to the page: for the ollama provider the brain
   * sends its requests there, and the solver forwards them server-side
   * where no Origin header exists. */
  function brainViaSolver() {
    return (typeof solverCfg === "function" && solverCfg().enabled) ? solverCfg().baseUrl : null;
  }

  /* ---- VRAM hygiene ------------------------------------------------------
   * Ollama keeps a model in VRAM until it idles out. If another model (or
   * another AI process) is holding the GPU, ours cannot load and the model
   * tier fails with a fetch error. The user asked for this: before we need
   * a model, the OTHER ollama models are unloaded (keep_alive 0). We never
   * touch a model that is already ours. */
  var BRAIN_VRAM_AT = 0;
  var BRAIN_VRAM_STATE = { done: [], at: 0 };

  function brainOllamaRoot() {
    var base = brainBaseUrl();
    return String(base).replace(/\/v1\/?$/, "");
  }

  function brainFreeVram(model) {
    var c = brainCfg();
    if (c.provider !== "ollama") return Promise.resolve(null);
    var proxy = brainViaSolver();
    if (!proxy) return Promise.resolve(null);
    var nowMs = Date.now();
    if (nowMs - BRAIN_VRAM_AT < 20000) return Promise.resolve(null);   /* not more than every 20s */
    BRAIN_VRAM_AT = nowMs;
    var want = String(model || "");
    return solverTransport(proxy + "/proxy/ollama/ps", { method: "GET" }, 10000)
      .then(function (j) {
        var models = (j && j.models) ? j.models : [];
        var others = models.filter(function (m) {
          var n = String((m && (m.name || m.model)) || "");
          if (!n) return false;
          if (want && n === want) return false;          // never unload the one we need
          return true;
        });
        if (!others.length) return null;
        var unloaded = [];
        var step = function (i) {
          if (i >= others.length) return Promise.resolve(unloaded);
          var name = String(others[i].name || others[i].model || "");
          return solverTransport(proxy + "/proxy/ollama/unload", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ model: name })
          }, 20000).then(function () {
            unloaded.push(name);
            dbg("info", "brain", "unloaded another model to free the VRAM", { model: name });
            return step(i + 1);
          }).catch(function () { return step(i + 1); });
        };
        return step(0);
      })
      .catch(function () { return null; });
  }

  function brainChat(messages, opts) {
    opts = opts || {};
    var c = brainCfg();
    if (!c.enabled) return Promise.reject(new Error("brain disabled"));
    var headers = { "Content-Type": "application/json" };
    if (c.key) headers.Authorization = "Bearer " + c.key;
    var body = {
      model: opts.model || brainModelFor(opts.role || "reasoner"),
      messages: messages,
      temperature: opts.temperature == null ? 0.7 : opts.temperature,
      /* v0.7.9: the role, so a bundled single-model brain can pick the right
       * thinking mode per role (the classifier wants a short direct label,
       * the reasoner may tool-call) — ignored by ollama and other engines */
      deltaRole: opts.role || "reasoner"
    };
    if (opts.maxTokens) body.max_tokens = opts.maxTokens;

    if (c.provider === "ollama" && brainViaSolver()) {
      /* through the solver proxy (no Origin -> no 403) */
      return brainFreeVram(body.model).then(function () {
        return solverTransport(brainViaSolver() + "/proxy/ollama", {
          method: "POST",
          headers: headers,
          body: JSON.stringify(body)
        }, 300000);
      }).then(function (j) {
        var choice = j.choices && j.choices[0];
        var content = choice && (choice.message && choice.message.content || choice.text || "");
        return String(content || "");
      });
    }

    var base = brainBaseUrl();
    if (!base) return Promise.reject(new Error("no brain endpoint configured"));
    return brainRequest(base + "/chat/completions", {
      method: "POST",
      headers: headers,
      body: JSON.stringify(body),
      signal: opts.signal
    }).then(function (r) {
      if (!r.ok) throw new Error("brain HTTP " + r.status);
      return r.json();
    }).then(function (j) {
      var choice = j.choices && j.choices[0];
      var content = choice && (choice.message && choice.message.content || choice.text || "");
      return String(content || "");
    });
  }

  function brainJson(messages, opts) {
    return brainChat(messages, opts).then(function (txt) {
      var cleaned = String(txt).replace(/```json|```/g, "").trim();
      var parsed = safeParse(cleaned);
      if (parsed) return parsed;
      var m = cleaned.match(/\{[\s\S]*\}/);
      if (m) {
        parsed = safeParse(m[0]);
        if (parsed) return parsed;
      }
      return null;
    });
  }

  /* list the models the endpoint exposes (used to pick a gemma4 id) */
  function brainProbe() {
    var c = brainCfg();
    var viaSolver = c.provider === "ollama" && brainViaSolver();
    if (viaSolver) {
      return solverTransport(viaSolver + "/proxy/ollama/models", { method: "GET" }, 20000)
        .then(function (j) {
          var ids = (j.data || j.models || []).map(function (m) {
            return typeof m === "string" ? m : (m.id || m.name || "");
          }).filter(Boolean);
          state.brainModels = ids;
          state.brainStatus = { at: now(), count: ids.length, models: ids.slice(0, 40) };
          return ids;
        }).catch(function (e) {
          state.brainStatus = { at: now(), error: e.message, count: 0, models: [] };
          throw e;
        });
    }
    var base = brainBaseUrl();
    if (!base) return Promise.reject(new Error("no brain endpoint configured"));
    return brainRequest(base + "/models", { method: "GET" }).then(function (r) {
      if (!r.ok) throw new Error("brain HTTP " + r.status);
      return r.json();
    }).then(function (j) {
      var ids = (j.data || j.models || []).map(function (m) {
        return typeof m === "string" ? m : (m.id || m.name || "");
      }).filter(Boolean);
      state.brainModels = ids;
      state.brainStatus = { at: now(), count: ids.length, models: ids.slice(0, 40) };
      return ids;
    }).catch(function (e) {
      state.brainStatus = { at: now(), error: e.message, count: 0, models: [] };
      throw e;
    });
  }

  /* pick a gemma4 model id from the probe, else keep the preset default */
  function brainPreferredModel(role) {
    var ids = state.brainModels || [];
    var want = /gemma4|gemma-4|gemma_4/i;
    for (var i = 0; i < ids.length; i++) if (want.test(ids[i])) return ids[i];
    return brainModelFor(role);
  }

  /* ======================================================================
   * ROLE 1 — COMPLEXITY (tiny classifier)
   * ==================================================================== */
  function brainComplexity(promptText) {
    var text = String(promptText || "").slice(0, 900);
    if (!text) return Promise.resolve(null);
    return brainChat([
      {
        role: "system",
        content:
          "You rate how hard a math problem is FOR A SPECIFIC STUDENT, from their seat — never in the abstract. " +
          "Work far below the student's level is 'easy' for them, work at their level is 'medium', work above their level is 'hard'. " +
          "Remember: easy material stays easy for an older student even if it challenges a younger one.\n" +
          "The student: " + brainGradePhrase() + ".\n" +
          "Examples for this student:\n" +
          brainGradeExamples().map(function (e) { return "- " + e; }).join("\n") + "\n" +
          "Reply with exactly one word: easy, medium, or hard. No steps, no reasoning, no punctuation — one word only."
      },
      { role: "user", content: text }
    ], { role: "classifier", temperature: 0, maxTokens: 512 }).then(function (txt) {
      /* gemma4 is a reasoning model: the model thinks first (burning
       * tokens in the `reasoning` field) and the one-word label lands in
       * `content` only afterwards — hence the 512-token budget for an
       * 8-character answer. The parser still takes the FIRST tier word it
       * finds, so stray thinking text in content cannot flip the label. */
      var t = String(txt).toLowerCase();
      if (/\bbrutal\b|\bvery hard\b|\bhardest\b/.test(t)) return "hard";
      if (/\btrivial\b|\bvery easy\b/.test(t)) return "easy";
      if (/\bhard\b|\bdifficult\b/.test(t)) return "hard";
      if (/\bmedium\b|\bmoderate\b/.test(t)) return "medium";
      if (/\beasy\b|\bsimple\b/.test(t)) return "easy";
      return null;
    }).catch(function () { return null; });
  }

  /* refine the live question's complexity tier without touching the answer */
  function classifyComplexityAsync() {
    var L = state.live;
    if (!L || !state.prompt) return Promise.resolve(null);
    var before = L.cx.tier;
    return brainComplexity(state.prompt.text).then(function (tier) {
      if (!tier || !state.live || state.live !== L) return null;
      L.cx.brainTier = tier;
      if (tier === before) return tier;
      L.cx.tier = tier;
      var mid = { trivial: -0.55, easy: -0.1, medium: 0.45, hard: 1.1, brutal: 1.8 };
      L.cx.delta = (L.cx.delta || 0) + ((mid[tier] || 0) - (mid[before] || 0));
      // nudge the remaining hold time with the new estimate (never a jump)
      if (L.phase === "hold") {
        var ratio = clamp(Math.exp((mid[tier] || 0) - (mid[before] || 0)), 0.75, 1.35);
        var left = L.phaseEnd - now();
        if (left > 0) L.phaseEnd = now() + left * ratio;
      }
      renderHud();
      log("Complexity: " + before + " → " + tier + " (brain)", "dlocal-ok");
      return tier;
    });
  }

  /* ======================================================================
   * ROLE 2 — REALISTIC WRONG ANSWERS
   * ==================================================================== */
  function brainWrongAnswer(opts) {
    opts = opts || {};
    var correct = String(opts.correct == null ? "" : opts.correct);
    var cls = opts.cls || ERROR_TAXONOMY[0].cls;
    var hint = opts.hint || "";
    var qtext = String(opts.question || "").slice(0, 900);
    if (!correct) return Promise.resolve(null);
    var messages = [
      {
        role: "system",
        content:
          "You simulate " + brainGradePhrase() + " who makes ONE specific mistake. " +
          "You never solve the problem correctly, and you never explain. Output JSON only — one object, nothing else, no steps."
      },
      {
        role: "user",
        content:
          "Problem:\n" + qtext + "\n\n" +
          "The verified correct answer is: " + correct + "\n" +
          "The student made this mistake: " + cls + " — " + hint + "\n\n" +
          "Write the wrong answer that student would type — same notation style, same format, " +
          "plain ASCII, no LaTeX, and it MUST be different from the correct answer. " +
          "Reply with JSON only: {\"value\":\"<wrong answer>\",\"why\":\"<one short clause>\"}"
      }
    ];
    return brainJson(messages, { role: "reasoner", temperature: 0.9, maxTokens: 3000 }).then(function (j) {
      if (!j || j.value == null) return null;
      var value = String(j.value).trim();
      if (!value || value.length > 120) return null;
      if (numericallyEquivalent(value, correct)) return null;   // the brain must not "solve" it
      if (/correct/i.test(String(j.why || "")) && /answer is/i.test(String(j.why || ""))) return null;
      return { value: value, why: String(j.why || "").slice(0, 160) };
    }).catch(function () { return null; });
  }

  /* upgrade the planned-miss answer with a brain-written wrong answer.
   * The LOCAL algorithm always produces the answer first, so a planned miss
   * works with no model at all; the brain only replaces it when it is
   * configured AND reachable. */
  function refineWrongAnswer() {
    var L = state.live;
    if (!L) return Promise.resolve(null);
    if (!L.wantMiss) return Promise.resolve(null);
    /* the correct answer may live in L.result (platform truth) or in
     * state.dm.solver (local solver) — try both */
    var correctSrc = (L.result && L.result.answer) || (state.dm && state.dm.solver && state.dm.solver.answer ? { text: state.dm.solver.answer } : null);
    if (!correctSrc) return Promise.resolve(null);
    var correct = correctSrc.text;
    var cls = (L.errHint && L.errHint.cls) || ERROR_TAXONOMY[0].cls;
    var hint = (L.errHint && L.errHint.hint) || "";
    var question = state.prompt ? state.prompt.text : "";

    var local = localWrongAnswer({ correct: correct, cls: cls, question: question });
    if (local && !(L.result && L.result.error)) {
      if (!L.result) L.result = {};
      L.result.error = encodeAnswer(local.value);
      L.result.errorWhy = local.why;
      L.result.errorSource = "local";
      renderHud();
      log("Wrong answer (local algorithm): " + local.value, "dlocal-ok");
    }

    return brainWrongAnswer({
      correct: correct,
      cls: cls,
      hint: hint,
      question: question
    }).then(function (w) {
      if (!w || !state.live || state.live !== L) return null;
      var ansSrc = (L.result && L.result.answer) || (state.dm && state.dm.solver && state.dm.solver.answer ? { text: state.dm.solver.answer } : null);
      if (!ansSrc) return null;
      if (numericallyEquivalent(w.value, ansSrc.text)) return null;
      if (!L.result) L.result = {};
      L.result.error = encodeAnswer(w.value);
      L.result.errorWhy = w.why;
      L.result.errorSource = "brain";
      renderHud();
      log("Wrong answer (brain): " + w.value, "dlocal-ok");
      return w;
    });
  }


  /* ======================================================================
   * ROLE 3 — LEARN (teacher-style explanation, grounded in local truth)
   * ==================================================================== */
  function brainLearn(opts) {
    opts = opts || {};
    var qtext = String(opts.question || "").slice(0, 1400);
    var truth = String(opts.truth == null ? "" : opts.truth);
    var lines = Array.isArray(opts.solution) ? opts.solution.slice(0, 8) : [];
    if (!qtext) return Promise.reject(new Error("no question read"));
    var messages = [
      {
        role: "system",
        content:
          "You are a patient math teacher explaining to " + brainGradePhrase() + ". " +
          "Use the vocabulary and pacing appropriate to that grade level. " +
          "Explain the method in plain ASCII (no LaTeX, no unicode minus), " +
          "at most 110 words, no bullet spam. Never introduce a final value other than the verified answer."
      },
      {
        role: "user",
        content:
          "Problem:\n" + qtext + "\n\n" +
          (lines.length ? "Platform solution steps:\n" + lines.map(function (l, i) { return (i + 1) + ". " + l; }).join("\n") + "\n\n" : "") +
          "Verified answer (from the platform): " + truth + "\n\n" +
          "Teach the student how to get there. If you write a line like 'Answer: X', X must be exactly the verified answer."
      }
    ];
    return brainChat(messages, { role: "reasoner", temperature: 0.4, maxTokens: 1600 }).then(function (txt) {
      var out = String(txt || "").trim();
      // ground the final answer line in the local truth
      out = out.replace(/(answer\s*[:=]\s*)([^\n]+)/gi, function (m, pre, val) {
        return pre + truth;
      });
      return out;
    });
  }

  /* Learn always works: the local explanation (built from the platform's own
   * worked solution) is shown immediately, and the brain replaces it with a
   * smoother one when it is configured and reachable. */
  function brainLearnCurrent() {
    var L = state.live;
    if (!L || !L.result || !L.result.answer) return Promise.reject(new Error("no local truth to teach from"));
    var question = state.prompt ? state.prompt.text : "";
    var solution = L.solution || (L.result.steps || []);

    var localText = localExplanation({
      question: question,
      truth: L.result.answer.text,
      solution: solution,
      skill: L.skill,
      cls: L.wantMiss && L.errHint ? L.errHint.cls : null
    });
    state.learnText = localText;
    state.learnSource = "local";
    renderLearn();
    log("Learn: local explanation ready.", "dlocal-ok");

    return brainLearn({
      question: question,
      truth: L.result.answer.text,
      solution: solution
    }).then(function (text) {
      if (!text || !String(text).trim()) return state.learnText;
      state.learnText = String(text).trim();
      state.learnSource = "brain";
      renderLearn();
      log("Learn: explanation refined by the brain.", "dlocal-ok");
      return state.learnText;
    }).catch(function () {
      return state.learnText;
    });
  }


  /* ======================================================================
   * LOCAL ALGORITHMS (v0.4.1)
   * ---------------------------------------------------------------------
   * The brain (LLM) is optional and may only ENHANCE the experience. Every
   * feature it can touch has a local, deterministic implementation here that
   * mimics the same output shape, so the tool is fully usable with no model,
   * no API key and no network at all:
   *
   *   localWrongAnswer()  -> a realistic wrong answer + a "why" clause
   *   localExplanation()  -> a teacher-style explanation built from the
   *                          platform's OWN worked solution lines
   *   localComplexity()   -> the easy/medium/hard label (features only)
   *
   * When the brain is reachable it refines these outputs in place.
   * ==================================================================== */

  var LOCAL_PLAN_TEXT = {
    linear: "Put the line into slope-intercept form, isolate y, then check the point you started from.",
    systems: "Label the two equations, eliminate one variable, substitute back, then check in both equations.",
    factoring: "Take out the GCF first, then split the middle term so the factors multiply back to the original.",
    quadratics: "Use the quadratic formula, simplify each root, and keep both unless only one is asked for.",
    rational: "Get a common denominator, combine the numerators, then simplify the fraction.",
    fractions: "Get a common denominator, combine the numerators, then simplify the fraction.",
    exponents: "Rewrite everything with the same base, apply the exponent rules, then simplify.",
    logarithms: "Rewrite the log in exponential form, solve, then check by exponentiating both sides.",
    trigonometry: "Pick the ratio that matches the missing side, substitute carefully, then solve.",
    geometry: "Write down what is given, pick the formula, substitute carefully, and keep the units.",
    graphing: "Find the slope and the y-intercept, then use the same form to answer each part.",
    applications: "Turn the words into an equation, solve it, then check that the answer makes sense.",
    proportions: "Set up the proportion with matching units, cross-multiply, then solve.",
    inequalities: "Move the terms across, flip the sign only if you divide by a negative, then test one number.",
    "order of operations": "Do parentheses first, then powers, then multiply and divide, then add and subtract.",
    arithmetic: "Rewrite the problem in one step, do the arithmetic carefully, then check by estimating.",
    calculus: "Name the function and the point, write the rule you need, then substitute and simplify.",
    general: "Name what you are given and what is asked, pick the rule that connects them, then do the arithmetic one step at a time."
  };

  var LOCAL_CLS_TEXT = {
    sign_error: "the sign was dropped or applied to the wrong term",
    distribution_error: "the bracket was only distributed over the first term",
    coefficient_drop: "the equation was solved but never divided by the coefficient",
    arithmetic_slip: "one small arithmetic mistake crept into a middle step",
    order_of_operations: "the operations were done left to right instead of in order",
    incomplete_simplify: "the right value was reached but left unsimplified",
    inequality_flip: "the inequality was not flipped after dividing by a negative",
    rounding_early: "an intermediate value was rounded and the error was carried along",
    flip_factors: "the factors are right but their signs are swapped",
    decimal_slip: "the decimal point landed in the wrong place"
  };

  function localPlain(text) {
    var s = stripLatex(String(text == null ? "" : text));
    UNI.forEach(function (p) { s = s.replace(p[0], p[1]); });
    return String(s).replace(/\s+/g, " ").trim();
  }

  function localShape(raw) {
    var s = localPlain(raw);
    if (!s) return { kind: "empty", text: "" };
    if (/^\(.*\)$/.test(s)) {
      return { kind: "pair", parts: s.slice(1, -1).split(",").map(function (x) { return x.trim(); }), text: s };
    }
    var mf = s.match(/^([-+]?[\d.]+)\s*\/\s*([-+]?[\d.]+)$/);
    if (mf) return { kind: "fraction", num: parseFloat(mf[1]), den: parseFloat(mf[2]), text: s };
    if (/^[-+]?\d*\.?\d+$/.test(s)) {
      var dot = s.indexOf(".");
      return { kind: "number", value: parseFloat(s), decimals: dot === -1 ? 0 : s.length - dot - 1, text: s };
    }
    var mi = s.match(/^(.+?)\s*(<=|>=|<|>|=)\s*(.+)$/);
    if (mi && mi[1] && mi[3]) return { kind: "inequality", left: mi[1].trim(), op: mi[2], right: mi[3].trim(), text: s };
    if (/[a-z]/i.test(s) || /[-+*/^]/.test(s)) return { kind: "expression", text: s };
    return { kind: "text", text: s };
  }

  function localFmt(value, decimals) {
    if (!isFinite(value)) return String(value);
    if (decimals > 0) {
      var s = value.toFixed(decimals);
      if (s.indexOf(".") >= 0) s = s.replace(/0+$/, "").replace(/\.$/, "");
      return s;
    }
    return String(Math.round(value * 1e6) / 1e6);
  }

  function localPerturbDirection(seedText) {
    var h = hash(String(seedText || "x"));
    return (h % 2 === 0) ? 1 : -1;
  }

  function localNudge(text, delta) {
    var s = String(text);
    var replaced = false;
    var out = s.replace(/-?\d+(?:\.\d+)?/g, function (m) {
      if (replaced) return m;
      replaced = true;
      var n = parseFloat(m);
      if (!isFinite(n)) return m;
      var d = delta;
      if (Math.abs(n) >= 100) d = delta * 10;
      else if (Math.abs(n) >= 10) d = delta * 10;
      var v = n + d;
      return localFmt(v, /\./.test(m) ? (m.split(".")[1] || "").length : 0);
    });
    return replaced ? out : s;
  }

  function localCoefficient(question) {
    var q = String(question || "");
    var m = q.match(/(-?\d+(?:\.\d+)?)\s*[a-zA-Z]/);
    if (!m) return null;
    var c = parseFloat(m[1]);
    return (isFinite(c) && c !== 0 && c !== 1 && c !== -1) ? c : null;
  }

  function localExpand(text, dropProduct) {
    var s = String(text);
    var m = s.match(/^([-+]?[\d.]*)\s*\(([^()]+)\)$/);
    if (!m) return null;
    var coef = m[1] === "" || m[1] === "+" ? "1" : m[1];
    var inner = m[2];
    var plus = inner.split("+");
    if (plus.length === 2) {
      return dropProduct
        ? coef + inner.replace(/\s*\+\s*/, "x")
        : coef + inner.split(/\s*\+\s*/).map(function (p) { return p.trim(); }).join(" + ");
    }
    var minus = inner.split("-");
    if (minus.length === 2) {
      return coef + inner.replace(/\s*-\s*/, "x - ");
    }
    return null;
  }

  function localWrongValue(shape, cls, question) {
    var dir = localPerturbDirection(shape.text + cls);
    var q = String(question || "");

    switch (cls) {
      case "sign_error":
        if (shape.kind === "number") {
          return { value: localFmt(-shape.value, shape.decimals), why: "the minus sign was lost on the last line" };
        }
        if (shape.kind === "fraction") {
          return {
            value: localFmt(-shape.num, 0) + "/" + localFmt(shape.den, 0),
            why: "the negative sign in the numerator was dropped"
          };
        }
        if (shape.kind === "expression") {
          var neg = localNudge(shape.text, 0);
          neg = neg.replace(/(-?\d+(?:\.\d+)?)/, function (m) {
            return String(-parseFloat(m));
          });
          if (neg !== shape.text) return { value: neg, why: "the sign on the first term was applied backwards" };
        }
        break;

      case "decimal_slip":
        if (shape.kind === "number") {
          if (shape.decimals > 0) {
            return {
              value: localFmt(shape.value / 10, shape.decimals + 1),
              why: "the decimal point was placed one place too far left"
            };
          }
          return { value: localFmt(shape.value / 10, 1), why: "the decimal point was placed one place too far left" };
        }
        if (shape.kind === "fraction") {
          var qv = shape.num / shape.den;
          return {
            value: localFmt(qv * 10, 2),
            why: "the decimal was converted with the point in the wrong place"
          };
        }
        break;

      case "coefficient_drop": {
        var coef = localCoefficient(q);
        if (shape.kind === "number") {
          var c = coef || 2;
          return {
            value: localFmt(shape.value * c, shape.decimals),
            why: "the equation was solved but never divided by " + localFmt(c, 0)
          };
        }
        if (shape.kind === "expression") {
          var stripped = shape.text.replace(/^[-+]?\d+(?:\.\d+)?\s*/, "");
          if (stripped !== shape.text) {
            return { value: stripped, why: "the coefficient was never divided out" };
          }
        }
        break;
      }

      case "arithmetic_slip":
        if (shape.kind === "number") {
          var step = Math.abs(shape.value) >= 10 ? 10 : 1;
          return {
            value: localFmt(shape.value + dir * step, shape.decimals),
            why: "one small arithmetic mistake happened in a middle step"
          };
        }
        if (shape.kind === "fraction") {
          return {
            value: localFmt(shape.num + dir, 0) + "/" + localFmt(shape.den, 0),
            why: "the numerator was added up slightly wrong"
          };
        }
        if (shape.kind === "expression") {
          return { value: localNudge(shape.text, dir), why: "one small arithmetic mistake happened in a middle step" };
        }
        break;

      case "order_of_operations":
        if (shape.kind === "expression") {
          var flat = shape.text.replace(/\(([^()]*)\)/g, "$1");
          if (flat !== shape.text) {
            return { value: flat, why: "the brackets were ignored and the work was done left to right" };
          }
        }
        break;

      case "distribution_error":
        if (shape.kind === "expression") {
          var half = localExpand(shape.text, true);
          if (half) return { value: half, why: "the bracket was only distributed over the first term" };
          var flat2 = shape.text.replace(/\(([^()]*)\)/g, "$1");
          if (flat2 !== shape.text) {
            return { value: flat2, why: "the bracket was multiplied out without the second term" };
          }
        }
        break;

      case "incomplete_simplify":
        if (shape.kind === "fraction") {
          return {
            value: localFmt(shape.num * 2 + dir, 0) + "/" + localFmt(shape.den * 2, 0),
            why: "one part of the fraction was doubled and the result was left unsimplified"
          };
        }
        if (shape.kind === "number" && shape.decimals > 0) {
          return {
            value: localFmt(shape.value * 100 + dir, 0) + "/100",
            why: "the decimal was turned into a fraction, slipped by a little, and never reduced"
          };
        }
        if (shape.kind === "number") {
          return {
            value: localFmt(shape.value * 2 + dir, 0) + "/2",
            why: "the value was left as an unsimplified fraction"
          };
        }
        break;

      case "inequality_flip":
        if (shape.kind === "inequality") {
          var flip = { "<": ">", ">": "<", "<=": ">=", ">=": "<=", "=": "=" }[shape.op] || shape.op;
          if (flip !== shape.op) {
            return {
              value: shape.left + " " + flip + " " + shape.right,
              why: "the inequality was not flipped after dividing by a negative"
            };
          }
        }
        break;

      case "rounding_early":
        if (shape.kind === "number") {
          if (shape.decimals > 0) {
            return {
              value: localFmt(Math.round(shape.value), 0),
              why: "an intermediate value was rounded to a whole number too early"
            };
          }
          return {
            value: localFmt(Math.round(shape.value / 10) * 10, 0),
            why: "an intermediate value was rounded to the nearest ten too early"
          };
        }
        break;

      case "flip_factors":
        if (shape.kind === "fraction") {
          return {
            value: localFmt(shape.den, 0) + "/" + localFmt(shape.num, 0),
            why: "the numerator and denominator were swapped"
          };
        }
        if (shape.kind === "number") {
          return { value: localFmt(-shape.value, shape.decimals), why: "the signs of the two factors were swapped" };
        }
        break;
    }

    if (shape.kind === "number") {
      return {
        value: localFmt(shape.value + dir * (Math.abs(shape.value) >= 10 ? 10 : 1), shape.decimals),
        why: LOCAL_CLS_TEXT[cls] || "a small mistake slipped into the last step"
      };
    }
    if (shape.kind === "fraction") {
      return {
        value: localFmt(shape.num + dir, 0) + "/" + localFmt(shape.den, 0),
        why: LOCAL_CLS_TEXT[cls] || "a small mistake slipped into the last step"
      };
    }
    if (shape.kind === "expression") {
      return {
        value: localNudge(shape.text, dir),
        why: LOCAL_CLS_TEXT[cls] || "a small mistake slipped into the last step"
      };
    }
    return null;
  }

  function localWrongAnswer(opts) {
    opts = opts || {};
    var correct = String(opts.correct == null ? "" : opts.correct);
    var cls = opts.cls || ERROR_TAXONOMY[0].cls;
    if (!correct) return null;
    var shape = localShape(correct);
    var made = localWrongValue(shape, cls, opts.question || "");
    if (!made || !made.value) return null;
    if (numericallyEquivalent(made.value, correct)) {
      var alt = localWrongValue(shape, "arithmetic_slip", opts.question || "");
      if (alt && !numericallyEquivalent(alt.value, correct)) made = alt;
      else return null;
    }
    var why = made.why || LOCAL_CLS_TEXT[cls] || "a small mistake slipped into the last step";
    return { value: String(made.value), why: why, cls: cls, source: "local" };
  }

  function localPlanLine(skill) {
    var key = String(skill || "general").toLowerCase();
    if (LOCAL_PLAN_TEXT[key]) return LOCAL_PLAN_TEXT[key];
    for (var k in LOCAL_PLAN_TEXT) {
      if (key.indexOf(k) !== -1) return LOCAL_PLAN_TEXT[k];
    }
    return LOCAL_PLAN_TEXT.general;
  }

  function localQuestionFacts(question) {
    var q = String(question || "");
    var nums = q.match(/-?\d+(?:\.\d+)?/g);
    if (!nums || !nums.length) return "the given information";
    return nums.slice(0, 4).join(", ");
  }

  function localScaffold(skill, question) {
    return [
      "Write down what you are given: " + localQuestionFacts(question) + ".",
      "Decide which rule matches what the question asks for.",
      "Do the arithmetic one operation per line and keep the signs straight.",
      "Read the question again and check that the result answers exactly what was asked."
    ];
  }

  function localExplanation(opts) {
    opts = opts || {};
    var truth = String(opts.truth == null ? "" : opts.truth);
    var q = String(opts.question || "");
    var skill = opts.skill || "general";
    var lines = (opts.solution || []).map(localPlain).filter(function (l) {
      return l && l.length > 1 && l.length < 300;
    });

    var out = [];
    out.push("Here is the plan: " + localPlanLine(skill));
    if (lines.length) {
      out.push("The platform worked it out like this:");
      var joins = ["First", "Next", "Then", "After that", "Then", "Finally"];
      var shown = lines.slice(0, 6);
      shown.forEach(function (l, i) {
        out.push((joins[i] || "Then") + ": " + l);
      });
      if (lines.length > shown.length) {
        out.push("The remaining steps finish the same way.");
      }
    } else {
      localScaffold(skill, q).forEach(function (l) { out.push(l); });
    }
    if (opts.cls) {
      out.push("Watch out for the classic slip here: " + (LOCAL_CLS_TEXT[opts.cls] || opts.cls.replace(/_/g, " ")) + ".");
    }
    if (truth) {
      out.push("Quick check: put " + truth + " back into the question and it still fits.");
      out.push("So the answer is " + truth + ".");
    }
    var text = out.join("\n");
    var words = text.split(/\s+/);
    if (words.length > 130) text = words.slice(0, 130).join(" ") + " ...";
    return text;
  }

  function localComplexityLabel(prompt, skill, cx) {
    var p = prompt || {};
    var d = cx && typeof cx.delta === "number" ? cx.delta : 0;
    var features = [];
    if (p.subparts) features.push("parts:" + p.subparts);
    if (p.hasFigure) features.push("figure");
    if (p.chars > 120) features.push("long-stem");
    var tier = tierFor(d);
    var confidence = clamp(0.55 + Math.min(0.35, Math.abs(d) * 0.18) + (features.length ? 0.05 : 0), 0.5, 0.95);
    return { tier: tier, confidence: confidence, features: features, skill: skill, source: "local" };
  }

  /* ======================================================================
   * TRUTH EXTRACTION (v0.3) — per-platform local ground-truth harvest.
   * Every sniffed network body (and selected client-store scans) is run
   * through the extractor chain; extracted answers are kept in
   * state.truths[adapterId] for matching against the visible question.
   *
   * Philosophy (same as the DeltaMath AES blobs): if the platform's own
   * client already ships the correct answer to your browser, we read it —
   * no server in the middle sees your session copy.
   * ==================================================================== */

  function pushTruth(adapterId, t) {
    if (!t || !t.stem || !t.answers || !t.answers.length) return;
    t.adapterId = adapterId;
    if (!t.source) t.source = "network";
    if (!t.ts) t.ts = now();
    t.stemNorm = normQuestion(t.stem);
    if (!state.truths[adapterId]) state.truths[adapterId] = [];
    var list = state.truths[adapterId];
    if (t.id == null) t.id = hash(adapterId + "|" + t.stemNorm + "|" + t.answers.map(function (a) { return a.text; }).join(",")).toString(36);
    for (var i = 0; i < list.length; i++) if (list[i].id === t.id) { list[i] = t; return; }
    list.push(t);
    if (list.length > 200) list.shift();
    if (state.tab === "matrix") loadMatrixView();
  }

  function normQuestion(s) {
    return String(s == null ? "" : s)
      .replace(/\\[a-zA-Z]+/g, " ")
      .replace(/[$\n\r\t]+/g, " ")
      .replace(/\s+/g, " ")
      .toLowerCase()
      .trim();
  }

  function tokenJaccard(a, b) {
    if (!a || !b) return 0;
    var sa = a.split(" "), sb = b.split(" ");
    var map = {};
    sa.forEach(function (x) { if (x.length > 2) map[x] = true; });
    var ka = Object.keys(map);
    if (!ka.length) return 0;
    var inter = 0, kb = {};
    sb.forEach(function (x) { if (x.length > 2) { kb[x] = true; if (map[x]) inter++; } });
    var union = ka.length + Object.keys(kb).length - inter;
    return union ? inter / union : 0;
  }

  // walk any JSON-ish structure; cb(node, key, parent)
  function walkJson(node, cb, depth) {
    if (node == null || depth > 14) return;
    if (Array.isArray(node)) {
      for (var i = 0; i < node.length; i++) walkJson(node[i], cb, depth + 1);
      return;
    }
    if (typeof node !== "object") return;
    cb(node);
    Object.keys(node).forEach(function (k) { walkJson(node[k], cb, depth + 1); });
  }

  /* ---------- Khan Academy: assessmentItem.itemData widgets ---------- */
  function khanWidgetsFromItem(itemDataStr) {
    var wd = safeParse(itemDataStr);
    if (!wd || !wd.question || !wd.question.widgets) return null;
    return wd.question;
  }
  function khanWidgetAnswers(w) {
    var o = w.options || {};
    var out = [];
    var id = String(w.id || w.name || "");
    if (/^(numeric|input|number)/.test(id) && Array.isArray(o.answers)) {
      o.answers.forEach(function (a) { if (a && a.status === "correct" && a.value != null) out.push({ text: String(a.value), kind: "answer" }); });
    } else if (/^(radio|dropdown|single-select)/.test(id) && Array.isArray(o.choices)) {
      o.choices.forEach(function (a) { if (a && (a.correct === true) && a.content != null) out.push({ text: String(a.content), kind: "choice" }); });
    } else if (/^(expression)/.test(id) && Array.isArray(o.answerForms)) {
      var last = o.answerForms.filter(function (a) { return a && a.considered === "correct"; }).pop();
      if (last) out.push({ text: String(last.value), kind: "answer" });
    } else if (/^(grapher|interactive-graph)/.test(id) && o.correct) {
      var pts = Array.isArray(o.correct.coords) ? o.correct.coords :
                (Array.isArray(o.correct.points) ? o.correct.points : null);
      if (pts) {
        for (var i = 0; i < pts.length; i++) {
          var p = pts[i];
          if (Array.isArray(p) && p.length >= 2) {
            out.push({ text: "Point " + i + ": (" + p[0] + ", " + p[1] + ")", kind: "answer" });
          } else if (p && typeof p.x !== "undefined" && typeof p.y !== "undefined") {
            out.push({ text: "Point " + i + ": (" + p.x + ", " + p.y + ")", kind: "answer" });
          }
        }
      }
    }
    return out;
  }
  function khanExtract(url, text) {
    if (!text) return;
    var parsed = safeParse(text);
    if (!parsed) return;
    var found = 0;
    walkJson(parsed, function (node) {
      if (typeof node.itemData !== "string") return;
      var q = khanWidgetsFromItem(node.itemData);
      if (!q) return;
      var answers = [];
      var widgets = q.widgets || {};
      Object.keys(widgets).forEach(function (wk) {
        var w = widgets[wk] || {};
        w.id = w.id || wk;
        var wa = khanWidgetAnswers(w);
        if (wa.length) {
          wa.forEach(function (a) { a.widget = wk; });
          answers = answers.concat(wa);
        }
      });
      if (answers.length) {
        pushTruth("khan", {
          source: "network",
          stem: (q.content || node.itemTitle || "").replace(/\$+/g, "").slice(0, 4000),
          answers: answers
        });
        found++;
      }
    });
    if (found) log("Khan: extracted answers from " + found + " item payload(s).", "dlocal-ok");
  }

  /* fallback: live Redux store scan (page globals exposing getState()) */
  function scanKhanStore() {
    if (location.hostname.indexOf("khanacademy.org") === -1) return 0;
    var hits = 0;
    var keys;
    try { keys = Object.keys(window); } catch (e) { return 0; }
    keys.forEach(function (k) {
      var v;
      try { v = window[k]; } catch (e) { return; }
      if (!v || typeof v !== "object" || typeof v.getState !== "function") return;
      var st;
      try { st = v.getState(); } catch (e) { return; }
      if (!st || !st.taskProgress) return;
      var q = st.taskProgress;
      var data = q.itemData && (q.itemData.question || q.itemData);
      var widgets = data && data.widgets;
      if (!widgets) return;
      var answers = [];
      Object.keys(widgets).forEach(function (wk) {
        var w = widgets[wk] || {};
        w.id = w.id || wk;
        answers = answers.concat(khanWidgetAnswers(w).map(function (a) { a.widget = wk; return a; }));
      });
      if (answers.length) {
        pushTruth("khan", { source: "store", stem: (data.content || khanPipelineStem(q) || khanItemStemFromDom()).slice(0, 4000), answers: answers });
        hits++;
      }
    });
    if (hits) log("Khan: store scan found " + hits + " question(s).", "dlocal-ok");
    return hits;
  }
  function khanPipelineStem(q) {
    try {
      var d = q.itemData;
      if (typeof d === "string") { var p = safeParse(d); return (p && p.question && p.question.content) || ""; }
      return (d && d.question && d.question.content) || "";
    } catch (e) { return ""; }
  }
  function khanItemStemFromDom() {
    var el = document.querySelector('[class*="parable"], .perseus-widget-container, [class*="exercise"]');
    return el ? (el.textContent || "").slice(0, 3000) : "";
  }

  /* ---------- Edpuzzle: /api/media/{id} question payloads ---------- */
  function edpHtmlToText(t) {
    try {
      var d = document.createElement("div");
      d.innerHTML = String(t);
      return (d.textContent || "").replace(/\s+/g, " ").trim();
    } catch (e) { return String(t); }
  }
  function edpuzzleExtract(url, text) {
    if (!text || String(url).indexOf("edpuzzle.com") === -1) return;
    if (String(url).indexOf("/api/media/") === -1 && String(url).indexOf("/assignments/") === -1) return;
    var j = safeParse(text);
    if (!j || !Array.isArray(j.questions)) return;
    var n = 0;
    j.questions.forEach(function (q) {
      if (!q) return;
      var body = Array.isArray(q.body) ? (q.body[0] || {}) : {};
      var stem = body.text || edpHtmlToText(body.html || "");
      var answers = [];
      if (Array.isArray(q.choices)) {
        q.choices.forEach(function (c) {
          if (!c) return;
          var cb = Array.isArray(c.body) ? (c.body[0] || {}) : {};
          var at = cb.text || edpHtmlToText(cb.html || "");
          if (at) answers.push({ text: at, kind: "choice", correct: !!c.isCorrect });
        });
      }
      if (answers.length && stem) {
        pushTruth("edpuzzle", { source: "api", id: q._id, order: (q.time || 0), stem: stem, answers: answers });
        n++;
      } else if (stem) {
        pushTruth("edpuzzle", { source: "api", id: q._id, order: (q.time || 0), stem: stem, answers: [] });
        n++;
      }
    });
    if (n) log("Edpuzzle: extracted " + n + " question(s) locally.", "dlocal-ok");
  }

  /* ---------- Wayground / Quizizz: any payload with questions+answers ---------- */
  function waygroundExtract(url, text) {
    if (!text) return 0;
    var host = String(url);
    if (host.indexOf("wayground.") === -1 && host.indexOf("quizizz.") === -1) return 0;
    var parsed = safeParse(text);
    if (!parsed) return 0;
    var hits = 0;
    walkJson(parsed, function (node) {
      var qs = null;
      if (Array.isArray(node.questions) && node.questions.length) qs = node.questions;
      else if (node.quiz && Array.isArray(node.quiz.questions)) qs = node.quiz.questions;
      if (!qs) return;
      qs.forEach(function (q, qi) {
        if (!q) return;
        var stem = q.question || (q.structure && q.structure.settings && q.structure.settings.question) || q.title || "";
        if (typeof stem !== "string") return;
        var answers = [];
        var pool = null;
        if (Array.isArray(q.answers)) pool = q.answers;
        else if (q.structure && q.structure.options && Array.isArray(q.structure.options.choices)) pool = q.structure.options.choices;
        else if (Array.isArray(q.options)) pool = q.options;
        if (Array.isArray(pool)) {
          pool.forEach(function (a) {
            if (!a) return;
            var at = (typeof a.answer === "string" ? a.answer : (a.content || a.text || ""));
            if (!at) return;
            answers.push({ text: String(at), kind: "choice", correct: !!(a.correct || a.isCorrect) });
          });
        }
        pushTruth("wayground", { source: "network", order: qi, stem: stem.slice(0, 4000), answers: answers });
        hits++;
      });
    });
    // anti-cheat heuristics in payload
    if (/anticheat|anti_cheat|antiCheat|focus.{0,6}(detect|check)/i.test(text)) {
      state.acFlags.wayground = true;
      if (state.rsa && state.rsa.id === "wayground" && S.focusGuardAuto && S.focusGuard !== false) { // auto unless forced off
        setFocusGuard(true, "wayground anti-cheat telemetry seen");
      }
    }
    if (hits) log("Wayground: extracted " + hits + " question(s) from network.", "dlocal-ok");
    return hits;
  }

  /* ---------- extractor dispatch (called from captureResponse) ---------- */
  function runExtractors(url, text) {
    try { khanExtract(url, text); } catch (e) {}
    try { edpuzzleExtract(url, text); } catch (e) {}
    try { waygroundExtract(url, text); } catch (e) {}
  }

  function truthsFor(adapterId) {
    return state.truths[adapterId] || [];
  }

  // find the truth matching the visible prompt for the given adapter
  function matchTruth(adapterId, promptText) {
    var pn = normQuestion(promptText ? promptText.slice(0, 1200) : "");
    if (!pn) return null;
    var list = truthsFor(adapterId);
    var best = null, bestScore = 0;
    for (var i = 0; i < list.length; i++) {
      var t = list[i];
      if (!t.answers.length) continue;
      var s = tokenJaccard(t.stemNorm, pn);
      if (s > bestScore) { bestScore = s; best = t; }
    }
    return bestScore >= 0.45 ? { truth: best, score: bestScore } : null;
  }

  /* ======================================================================
   * DELTAMATH LOCAL TRUTH (v0.4.2 — rewritten from live-session research)
   * ---------------------------------------------------------------------
   * Verified against the live student app (Oct 2026) with a real signed-in
   * session. The old `/new3/scripts/get_problems_by_assignment.php` endpoint
   * from the deltahack era is GONE (404). The live flow is:
   *
   *   GET /api/student/problemByAssignment/{taId}?sk={customSkillId}
   *       &last_edit={ta.last_edit}&toggleObfuscation=true
   *     Authorization: Bearer <localStorage.id_token>
   *     -> {problem: {_id, prompt, qlines, choices, ansType, skillcode,
   *                   data, unique_string, custom_file, answerLines,
   *                   attempts, [answers], [lines], [log_data]}}
   *
   *   POST /api/student/check_answer   (the app's own submit/give-up call)
   *     -> {attempts:{used,max}}                     while attempts remain
   *     -> {skillComplete, submissionResponse,
   *         solutionData:{lines, answers, ...}}      once finished
   *
   * The platform only releases the correct answer once the problem
   * instance is FINISHED (solved, attempts exhausted, or given up):
   *   - problem.answers      the correct answer(s); for multiple choice
   *                          (ansType 2) these are 0-BASED indexes into
   *                          problem.choices
   *   - problem.log_data     the student's own record once engaged
   *                          (correct:1 -> the answer, correct:0 -> not)
   *   - problem.lines        the worked solution rows
   * Everything else in the payload (including `data`, a CryptoJS blob
   * keyed by the obfuscated `problem._id`) is input UI config, not answers.
   *
   * The extension therefore:
   *   1. sniffs both endpoints (the page's own session, no extra requests),
   *   2. can fetch the problem payload itself (the "fetch" button and the
   *      Session tab),
   *   3. offers an explicit "reveal" action for fresh problems: it sends the
   *      platform's own give-up contract (submitted.stuck) and shows the
   *      solution the platform returns. Reveal marks the problem incorrect
   *      on the platform — it is labelled as such and never automatic.
   * ==================================================================== */

  function deltaToken() {
    /* v0.7.12: the harvest path is now actually CONNECTED — the MAIN-world
     * bridge (which sees the page's own fetch/XHR, where the isolated-world
     * patch never does) forwards the Authorization header of every app
     * request, and harvestBearer() keeps the fresh token in memory only.
     * Order: harvested token (fresh, memory) -> the page's own id_token read
     * live from the platform storage (last resort; only ever READ, never
     * written by us). Nothing is persisted anywhere by this extension. */
    try {
      if (state.bearer && state.bearer.length > 40) return state.bearer;
    } catch (e) {}
    try {
      var t = localStorage.getItem("id_token");
      if (t) dbg("debug", "delta", "falling back to the page's own id_token (no harvested bearer yet)", {});
      return t;
    } catch (e) { return null; }
  }

  /* ---- page context: which assignment/skill is on screen ------------- */
  function deltaUrlIds() {
    try {
      var path = location.pathname || "";
      var m = path.match(/\/app\/student\/(\d+)\/(\d+)\/([A-Za-z0-9_-]+)/);
      if (m) return { sectionId: m[1], taId: m[2], uid: m[3] };
      var l = path.match(/\/app\/student\/link\/(\d+)/);
      if (l) return { taId: l[1] };
      return null;
    } catch (e) { return null; }
  }

  function deltaFindSkill(taId, uid) {
    var classes = state.classes || [];
    for (var c = 0; c < classes.length; c++) {
      var asg = classes[c].assignments || [];
      for (var a = 0; a < asg.length; a++) {
        var it = asg[a];
        if (taId != null && String(it.taId) !== String(taId)) continue;
        var skills = it.skills || [];
        for (var s = 0; s < skills.length; s++) {
          if (!uid || skills[s].uid === uid || skills[s].skillCode === uid) {
            return { assignment: it, skill: skills[s], i: s + 1, n: skills.length };
          }
        }
      }
    }
    return null;
  }

  function deltaCtx() {
    if (state.dm && state.dm.ctx && state.dm.ctx.sk) return state.dm.ctx;
    var ids = deltaUrlIds();
    if (ids && ids.uid) {
      var hit = deltaFindSkill(ids.taId, ids.uid);
      if (hit) {
        return {
          taId: String(hit.assignment.taId),
          sk: hit.skill.skillCode,
          lastEdit: hit.assignment.lastEdit,
          skillcode: hit.skill.skillcode,
          uid: hit.skill.uid,
          i: hit.i, n: hit.n
        };
      }
      /* classes may not be loaded yet — fall back to using the uid from the
       * URL as the skill code directly, so the solver can still run */
      return {
        taId: String(ids.taId || ""),
        sk: String(ids.uid),
        lastEdit: 0,
        skillcode: String(ids.uid),
        uid: ids.uid,
      };
    }
    if (state.solveSkill && state.solveSkill.assignment && state.solveSkill.skill) {
      return {
        taId: String(state.solveSkill.assignment.taId),
        sk: state.solveSkill.skill.skillCode,
        lastEdit: state.solveSkill.assignment.lastEdit,
        skillcode: state.solveSkill.skill.skillcode
      };
    }
    return null;
  }

  function deltaCounter() {
    var ids = deltaUrlIds();
    if (!ids || !ids.uid) return null;
    var hit = deltaFindSkill(ids.taId, ids.uid);
    if (!hit) return null;
    return { i: hit.i, n: hit.n, matched: true };
  }

  /* ---- shared helpers ------------------------------------------------- */
  function deltaDecrypt(blob, key) {
    if (!blob || !key || !window.CryptoJS) return null;
    try {
      var d = CryptoJS.AES.decrypt(String(blob), String(key), { format: getFormat() })
        .toString(CryptoJS.enc.Utf8);
      return d || null;
    } catch (e) { return null; }
  }

  function deltaPlainDecrypt(blob, key) {
    if (!blob || !key || !window.CryptoJS) return null;
    try {
      var d = CryptoJS.AES.decrypt(String(blob), String(key)).toString(CryptoJS.enc.Utf8);
      return d || null;
    } catch (e) { return null; }
  }

  function stripHtml(html) {
    try {
      var d = document.createElement("div");
      d.innerHTML = String(html == null ? "" : html);
      return (d.textContent || "").replace(/\s+/g, " ").trim();
    } catch (e) { return String(html == null ? "" : html).replace(/<[^>]*>/g, " ").trim(); }
  }

  function deltaLineText(item) {
    if (item == null) return "";
    if (typeof item === "string") return item;
    if (typeof item !== "object") return String(item);
    var t = "";
    if (item.type === "eq" || item.left != null) {
      t = (item.left == null ? "" : String(item.left)) + " = " + (item.right == null ? "" : String(item.right));
    } else if (item.type === "html" || item.html != null) {
      t = stripHtml(item.html);
    } else if (item.line != null) {
      t = String(item.line);
    } else {
      try { t = JSON.stringify(item); } catch (e) { t = String(item); }
    }
    if (item.exp) t += " — " + stripHtml(String(item.exp));
    return t.replace(/\s+/g, " ").trim();
  }

  function deltaLinesToSolution(rows) {
    var out = [], seen = {};
    (Array.isArray(rows) ? rows : []).forEach(function (r) {
      var t = deltaLineText(r);
      if (!t || seen[t]) return;
      seen[t] = true;
      out.push(t);
    });
    return out;
  }

  function deltaChoiceList(problem) {
    var choices = problem && Array.isArray(problem.choices) ? problem.choices : [];
    return choices.map(function (c) {
      return typeof c === "string" ? stripHtml(c) : stripHtml(c && (c.text || c.html) || "");
    }).filter(Boolean);
  }

  function deltaPlaceholder(s) {
    return /problem skipped|answer left blank|no solution/i.test(String(s || ""));
  }

  /* map the platform's answer values onto display texts.
   * multiple choice (ansType 2): the payload stores 0-BASED indexes. */
  function deltaMapAnswers(values, problem, origin) {
    var out = [];
    var choices = deltaChoiceList(problem);
    var isMc = problem && (problem.ansType === 2 || problem.ansType === "2");
    var list = values;
    if (list && !Array.isArray(list) && typeof list === "object") {
      list = Object.keys(list).map(function (k) { return list[k]; }).filter(function (v) { return v !== ""; });
    }
    (Array.isArray(list) ? list : [list]).forEach(function (v) {
      if (v == null || v === "") return;
      var s = String(v).trim();
      if (!s || deltaPlaceholder(s)) return;
      if (isMc && /^\d+$/.test(s)) {
        var n = parseInt(s, 10);
        if (n >= 0 && n < choices.length) {
          out.push({ text: choices[n], kind: "choice", correct: true, index: n });
          return;
        }
      }
      out.push({ text: s, kind: "answer", correct: true });
    });
    return { answers: out, origin: origin || "answers" };
  }

  /* answers hidden in worked-solution lines (v0.6): several problem types
   * never populate `answers` — the value rides the last solution line
   * instead, e.g. "\text{Solution to the System: }(-1,4)" or
   * "-14x^{2}+10x+9 \text{ — Final Answer}". */
  function deltaAnswersFromLines(lines) {
    var out = [];
    (lines || []).forEach(function (l) {
      var t = l && l.line != null ? String(l.line) : (typeof l === "string" ? l : "");
      if (!t) return;
      var m = t.match(/\\text\{[^}]*\}\s*\(([^()]+)\)\s*$/);
      if (m) { out.push(m[1].indexOf(",") !== -1 ? "(" + m[1] + ")" : m[1]); return; }
      var f = t.match(/^(.+?)\s*\\text\{[^}]*(?:[Ff]inal\s*[Aa]nswer|Solution to the System)[^}]*\}\s*$/);
      if (f && f[1].trim()) { out.push(f[1].trim()); return; }
      var a = t.match(/[Aa]nswer:?\s+(.+)$/);
      if (a && a[1].trim()) { out.push(a[1].trim()); return; }
    });
    return out;
  }

  /* the correct answer, from the platform's own payload — never invented */
  function deltaTruthFromProblem(problem, ctx, source) {
    if (!problem || typeof problem !== "object") return null;
    ctx = ctx || {};
    var stem = String(problem.prompt || "");
    if (!stem && Array.isArray(problem.qlines)) {
      stem = deltaLinesToSolution(problem.qlines).join(" ");
    }

    var resolved = { answers: [], origin: null };
    if (Array.isArray(problem.answers) && problem.answers.length) {
      resolved = deltaMapAnswers(problem.answers, problem, "answers");
    } else if (problem.log_data && problem.log_data.ans != null) {
      var ld = problem.log_data;
      var solvedFirstTry = ld.correct !== 0 && !(Array.isArray(ld.attempts_data) && ld.attempts_data.length);
      if (ld.correct === 1 || (ld.correct == null && solvedFirstTry)) {
        resolved = deltaMapAnswers(ld.ans, problem, "log_data");
      }
    }
    /* no explicit answers? the value may ride the worked-solution lines */
    if (!resolved.answers.length) {
      var fromLines = deltaAnswersFromLines((problem.lines || []).concat(problem.answerLines || []));
      if (fromLines.length) {
        resolved = {
          answers: fromLines.map(function (v) { return { text: v, kind: "answer", correct: true }; }),
          origin: "solution-lines"
        };
      }
    }

    var solution = deltaLinesToSolution((problem.lines || []).concat(problem.answerLines || []));
    var attempts = problem.attempts && typeof problem.attempts === "object"
      ? { used: problem.attempts.used, max: problem.attempts.max } : null;

    var truth = {
      source: source || "problemByAssignment",
      id: "dm:" + (ctx.sk || "") + ":" + String(problem.unique_string || problem._id || "").slice(0, 40),
      stem: (stem || (state.prompt && state.prompt.text) || "").slice(0, 4000),
      answers: resolved.answers,
      answerOrigin: resolved.origin,
      solution: solution,
      problemId: problem._id,
      ansType: problem.ansType,
      choices: deltaChoiceList(problem),
      uniqueString: problem.unique_string,
      skillcode: problem.skillcode,
      assignment: { taId: ctx.taId, sk: ctx.sk },
      attempts: attempts,
      fresh: !resolved.answers.length && !solution.length,
      i: state.live ? state.live.i : (ctx.i != null ? ctx.i : (state.counter ? state.counter.i : null)),
      capturedAt: now()
    };
    dbg("debug", "delta", "truth derived", {
      source: truth.source,
      origin: truth.answerOrigin,
      answers: truth.answers.map(function (a) { return a.text; }),
      solutionLines: truth.solution.length,
      fresh: truth.fresh,
      problemId: truth.problemId == null ? null : String(truth.problemId)
    });
    return truth;
  }

  function deltaRememberCtx(ctx, problem) {
    if (!state.dm) state.dm = {};
    if (ctx && ctx.sk) state.dm.ctx = ctx;
    if (problem) {
      state.dm.problem = problem;
      if (problem.attempts) state.dm.attempts = { used: problem.attempts.used, max: problem.attempts.max };
      dbg("debug", "delta", "problem remembered", {
        ctx: ctx || null,
        id: problem._id == null ? null : String(problem._id),
        hasId: problem._id != null,
        skillcode: problem.skillcode || null
      });
      /* v0.5: no released answer -> hand the payload to the local solver
       * (tier 2) in the background; the HUD shows it the moment it lands. */
      try { solverMaybe(problem); } catch (e) { log("solver: " + e.message, "dlocal-warn"); }
    }
  }

  function deltaApplyTruth(truth) {
    if (!truth) return false;
    var solvedish = truth.answers.length > 0;
    state.dm = state.dm || {};
    /* v0.7.4: a truth belongs to ONE problem. Two problems of the same
     * skill share the same prompt wording (the numbers live in the
     * qlines/image), so serving the previous problem's answer is a
     * certainty, not a risk. The identity is the stable unique_string
     * (fallback: the assignment's skill instance). */
    var mine = deltaTruthBelongsHere(truth);
    if (mine) state.dm.last = truth;
    dbg("info", "delta", "truth applied", {
      source: truth.source,
      answers: truth.answers.map(function (a) { return a.text; }),
      origin: truth.answerOrigin,
      solutionLines: truth.solution.length,
      fresh: truth.fresh,
      mine: mine,
      problemId: truth.problemId == null ? null : String(truth.problemId)
    });
    if (solvedish) {
      pushTruth("deltamath", truth);
      log("DeltaMath truth: " + truth.answers[0].text +
        (truth.answers.length > 1 ? " (+" + (truth.answers.length - 1) + " alt)" : "") +
        (truth.source === "reveal" ? " (revealed — problem marked incorrect)" : ""), "dlocal-ok");
      /* v0.5: the released answer is the oracle — compare our computed
       * candidate against it and update the per-skill trust stats. */
      try { solverVerify(truth); } catch (e) {}
    } else if (truth.solution.length) {
      pushTruth("deltamath", truth);
      log("DeltaMath solution captured (" + truth.solution.length + " lines) — the platform has not released the answer yet.", "dlocal-ok");
    } else {
      log("DeltaMath problem captured — the platform sends the answer only once the problem is finished.", "");
    }
    if (mine) applyTruthToLive(truth);
    renderHud();
    return solvedish && mine;
  }

  /* ---- network routing -------------------------------------------------- */
  function deltaExtract(url, text) {
    if (!text) return 0;
    var u = String(url || "");
    if (u.indexOf("deltamath.com") === -1) return 0;

    if (u.indexOf("/api/student/problemByAssignment") !== -1) {
      return deltaProblemExtract(u, text);
    }
    if (u.indexOf("/api/student/check_answer") !== -1) {
      return deltaCheckExtract(u, text);
    }
    return deltaLegacyExtract(u, text);
  }

  function deltaCtxFromProblemUrl(u) {
    var m = String(u).match(/problemByAssignment\/(\d+).*[?&]sk=([^&]+)/);
    if (!m) return null;
    var le = String(u).match(/[?&]last_edit=(\d+)/);
    return { taId: m[1], sk: m[2], lastEdit: le ? +le[1] : undefined };
  }

  function deltaProblemExtract(u, text) {
    var body = safeParse(text);
    if (!body || typeof body !== "object") {
      dbg("warn", "delta", "problemByAssignment body is not JSON", { url: String(u), size: String(text || "").length });
      return 0;
    }
    var problem = body.problem && typeof body.problem === "object" ? body.problem : body;
    if (!problem || typeof problem !== "object" || (problem.prompt == null && !Array.isArray(problem.qlines))) {
      dbg("warn", "delta", "problemByAssignment payload carries no prompt and no qlines", {
        url: String(u), bodyKeys: Object.keys(body),
        problemKeys: (problem && typeof problem === "object") ? Object.keys(problem) : null
      });
      return 0;
    }

    /* v0.7: the whole shape of the payload — keys, whether _id is there,
     * what the qlines look like, whether an answer already came with it. */
    dbg("info", "delta", "problem payload captured", {
      url: String(u),
      shape: dbgProblemShape(problem)
    });

    var ctx = deltaCtxFromProblemUrl(u) || deltaCtx() || {};
    if (ctx.skillcode == null && problem.skillcode) ctx.skillcode = problem.skillcode;
    deltaRememberCtx(ctx, problem);

    var truth = deltaTruthFromProblem(problem, ctx, "problemByAssignment");
    return deltaApplyTruth(truth) ? 1 : 0;
  }

  function deltaCheckExtract(u, text) {
    var body = safeParse(text);
    if (!body || typeof body !== "object") {
      dbg("warn", "delta", "check_answer body is not JSON", { url: String(u) });
      return 0;
    }
    dbg("info", "delta", "check_answer response", {
      url: String(u),
      keys: Object.keys(body),
      attempts: body.attempts || null,
      hasSolutionData: !!body.solutionData,
      hasNextProblem: !!(body.problem && typeof body.problem === "object"),
      skillComplete: body.skillComplete === undefined ? null : body.skillComplete
    });
    var n = 0;

    /* the finished-problem response: the platform's own solution */
    if (body.solutionData && typeof body.solutionData === "object") {
      var ctx = state.dm && state.dm.ctx ? state.dm.ctx : (deltaCtx() || {});
      var lastProblem = (state.dm && state.dm.problem) || null;
      var merged = {
        choices: lastProblem ? lastProblem.choices : [],
        ansType: lastProblem ? lastProblem.ansType : null,
        unique_string: lastProblem ? lastProblem.unique_string : null,
        skillcode: ctx.skillcode,
        prompt: lastProblem ? lastProblem.prompt : "",
        answers: body.solutionData.answers,
        lines: body.solutionData.lines || [],
        answerLines: body.solutionData.answerLines || []
      };
      var truth = deltaTruthFromProblem(merged, ctx, "check-answer");
      if (deltaApplyTruth(truth)) n++;
    }

    /* the next problem, pre-solved for the question that is coming */
    if (body.problem && typeof body.problem === "object" && body.problem.prompt != null) {
      var ctx2 = state.dm && state.dm.ctx ? state.dm.ctx : (deltaCtx() || {});
      var truth2 = deltaTruthFromProblem(body.problem, ctx2, "problemByAssignment");
      state.dm = state.dm || {};
      state.dm.next = truth2;
      if (truth2.answers.length) log("DeltaMath: the next problem's answer arrived with the platform's response.", "dlocal-ok");
    }

    if (body.attempts && typeof body.attempts === "object") {
      state.dm = state.dm || {};
      state.dm.attempts = { used: body.attempts.used, max: body.attempts.max };
      renderHud();
    }
    return n;
  }

  /* the pre-fetched next problem becomes current when the page moves on */
  function deltaConsumeNext() {
    if (!(state.dm && state.dm.next)) return null;
    var next = state.dm.next;
    state.dm.next = null;
    return next;
  }

  /* ---- legacy {ct,s} blob path (deltahack era; kept for the blobs tab) --- */
  function deltaValuesFromPlain(plain) {
    if (plain == null) return [];
    var s = String(plain).trim();
    if (!s) return [];
    var parsed = null;
    try { parsed = JSON.parse(s); } catch (e) { parsed = null; }
    var values = null;
    if (Array.isArray(parsed)) values = parsed;
    else if (typeof parsed === "string") values = [parsed];
    else if (parsed && typeof parsed === "object") {
      if (Array.isArray(parsed.correct)) values = parsed.correct;
      else if (parsed.answer != null) values = [parsed.answer];
    }
    if (!values) {
      var m = s.match(/^\[\s*"([\s\S]*)"\s*\]$/);
      values = m ? [m[1]] : [s];
    }
    return values
      .filter(function (v) { return v != null && String(v).trim() !== ""; })
      .map(function (v) { return String(v); });
  }

  function deltaSolutionLines(body, key) {
    var out = [];
    if (body && Array.isArray(body.lines)) out = out.concat(body.lines);
    if (body && body.lines_encode) {
      var plain = deltaDecrypt(body.lines_encode, key);
      var arr = null;
      try { arr = plain ? JSON.parse(plain) : null; } catch (e) { arr = null; }
      if (Array.isArray(arr)) out = out.concat(arr);
    }
    var seen = {};
    return out.map(deltaLineText).filter(function (t) {
      if (!t) return false;
      if (seen[t]) return false;
      seen[t] = true;
      return true;
    });
  }

  function deltaLegacyExtract(u, text) {
    var body = safeParse(text);
    if (!body || typeof body !== "object") return 0;
    var hasHistory = typeof body.history === "string" && body.history.length > 2;
    var hasLines = Array.isArray(body.lines) || typeof body.lines_encode === "string";
    var hasCorrect = Array.isArray(body.correct);
    if (!hasHistory && !hasLines && !hasCorrect) return 0;

    var key = body._id != null ? String(body._id) : "";
    var values = [];
    var historyValues = [];
    if (hasHistory) {
      historyValues = deltaValuesFromPlain(deltaDecrypt(body.history, key));
      values = historyValues.length ? [historyValues[historyValues.length - 1]] : [];
    }
    if (!values.length && hasCorrect && body.correct.length === 1) {
      values = body.correct.map(function (v) { return String(v); });
    }
    if (!values.length) return 0;

    var input = sniffInput();
    var isMc = input && input.kind === "multiple_choice";
    var answers = [];
    values.forEach(function (v) {
      if (deltaPlaceholder(v)) return;
      if (isMc && /^\d{1,3}$/.test(String(v))) {
        var dom = document.querySelectorAll("#innerAnswerForm label");
        var idx = parseInt(v, 10);
        var pick = null;
        if (dom && dom.length && idx >= 0 && idx < dom.length) pick = visibleText(dom[idx]);
        answers.push(pick ? { text: pick, kind: "choice", correct: true } : { text: String(v), kind: "answer", correct: true });
      } else {
        answers.push({ text: String(v), kind: "answer", correct: true });
      }
    });

    var truth = {
      source: "legacy-blob",
      id: "dm:" + (key || hash(String(text).slice(0, 200)).toString(36)),
      stem: (state.prompt && state.prompt.text) || "",
      answers: answers,
      solution: deltaSolutionLines(body, key),
      problemId: key,
      i: state.live ? state.live.i : (state.counter ? state.counter.i : null),
      capturedAt: now()
    };
    state.dm = state.dm || {};
    state.dm.last = truth;
    pushTruth("deltamath", truth);
    log("DeltaMath truth (legacy blob): " + answers[0].text, "dlocal-ok");
    applyTruthToLive(truth);
    return 1;
  }

  /* ---- active fetch: ask the platform directly, same as the app -------- */
  function deltaFetchProblem(ctx) {
    var token = deltaToken();
    if (!token) {
      dbg("warn", "delta", "fetch aborted: no id_token in localStorage");
      return Promise.reject(new Error("no id_token in localStorage — log in to DeltaMath"));
    }
    ctx = ctx || deltaCtx();
    if (!ctx || !ctx.taId || !ctx.sk) {
      dbg("warn", "delta", "fetch aborted: no assignment on screen", { ctx: ctx || null });
      return Promise.reject(new Error("no DeltaMath assignment on screen — open a problem first"));
    }
    var qs = "?sk=" + encodeURIComponent(ctx.sk) +
      "&last_edit=" + (ctx.lastEdit || 0) +
      "&toggleObfuscation=true";
    dbg("info", "delta", "fetching the problem payload", {
      taId: String(ctx.taId), sk: String(ctx.sk),
      lastEdit: ctx.lastEdit || 0, hasBearer: !!(state.bearer && state.bearer.length > 20)
    });
    return fetch("/api/student/problemByAssignment/" + ctx.taId + qs, {
      credentials: "include",
      headers: { Authorization: "Bearer " + token, Accept: "application/json" }
    }).then(function (r) {
      if (!r.ok) {
        dbg("warn", "delta", "problem payload fetch failed", { status: r.status });
        throw new Error("DeltaMath HTTP " + r.status);
      }
      return r.json();
    }).then(function (body) {
      var problem = body && body.problem;
      dbg("info", "delta", "problem payload fetched", {
        shape: dbgProblemShape(problem)
      });
      deltaRememberCtx(ctx, problem);
      return deltaTruthFromProblem(body && body.problem, ctx, "assignment-fetch");
    });
  }

  function deltaFetchNow(opts) {
    opts = opts || {};
    var ctx = (opts.taId && opts.sk)
      ? { taId: String(opts.taId), sk: String(opts.sk), lastEdit: opts.lastEdit, skillcode: opts.skillcode }
      : deltaCtx();
    if (!ctx || !ctx.taId || !ctx.sk) {
      log("No DeltaMath problem selected — open a problem (or pick a skill in the session tab).", "dlocal-warn");
      return Promise.resolve(null);
    }
    return deltaFetchProblem(ctx).then(function (truth) {
      if (!truth) { log("DeltaMath returned no problem for this skill.", "dlocal-warn"); return null; }
      deltaApplyTruth(truth);
      return truth;
    }).catch(function (e) {
      log("DeltaMath fetch failed: " + e.message, "dlocal-err");
      return null;
    });
  }

  /* ---- reveal: the platform's own give-up contract, explicit and
   * labelled. Marks the problem incorrect and shows the solution. ------ */
  function deltaReveal() {
    var ctx = deltaCtx();
    var problem = state.dm && state.dm.problem;
    if (!ctx || !ctx.taId || !ctx.sk || !problem || !problem._id) {
      dbg("warn", "delta", "reveal aborted: the problem payload is not in hand", {
        hasCtx: !!(ctx && ctx.taId && ctx.sk), hasProblem: !!problem,
        hasId: !!(problem && problem._id)
      });
      return Promise.reject(new Error("open the problem first so its payload can be read"));
    }
    var token = deltaToken();
    if (!token) {
      dbg("warn", "delta", "reveal aborted: no id_token");
      return Promise.reject(new Error("no id_token — log in to DeltaMath"));
    }
    var body = {
      /* the app's own give-up contract: skillId is the PROBLEM's skill
       * code, sk is the assignment's custom skill id */
      skillId: (problem && problem.skillcode) || ctx.sk,
      sk: ctx.sk,
      encryptedProblemId: String(problem._id),
      taId: String(ctx.taId),
      last_edit: ctx.lastEdit || 0,
      submitted: {
        stuck: true,
        solution: "\\text{Problem skipped}",
        answers: ["\\text{Problem skipped}"]
      }
    };
    return fetch("/api/student/check_answer", {
      method: "POST",
      credentials: "include",
      headers: {
        Authorization: "Bearer " + token,
        "Content-Type": "application/json"
      },
      body: JSON.stringify(body)
    }).then(function (r) {
      if (!r.ok) throw new Error("DeltaMath HTTP " + r.status);
      return r.json();
    }).then(function (j) {
      if (!j || !j.solutionData) {
        throw new Error(j && j.attempts ? "no solution in the response (attempts left: " + (j.attempts.max - j.attempts.used) + ")" : "no solution returned");
      }
      var merged = {
        choices: problem.choices || [],
        ansType: problem.ansType,
        unique_string: problem.unique_string,
        skillcode: problem.skillcode,
        prompt: problem.prompt,
        answers: j.solutionData.answers,
        lines: j.solutionData.lines || [],
        answerLines: j.solutionData.answerLines || []
      };
      var truth = deltaTruthFromProblem(merged, ctx, "reveal");
      if (!truth.answers.length) throw new Error("the solution came back without an answer value");
      deltaApplyTruth(truth);
      return truth;
    });
  }

  /* ---- shared local-fact result builder (truth never comes from the LLM) ---- */
  function localFactResult(truth, wantMiss, errHint) {
    if (!truth || !truth.answers || !truth.answers.length) return null;
    var primary = truth.answers.filter(function (a) { return a.correct !== false; });
    var pick = primary[0] || truth.answers[0];
    var enc = pick.kind === "choice" ? encodeChoice(pick.text) : encodeAnswer(pick.text);
    /* the card shows the platform's own wording (LaTeX and all), the copy
     * button hands out the encoded value that fits the answer box */
    enc.raw = String(pick.text == null ? "" : pick.text);
    var result = {
      skill: (truth.skill || (state.live ? state.live.skill : "")),
      answer: enc,
      error: null,
      steps: truth.solution || [],
      confidence: 1,
      source: "local-fact",
      revealed: truth.source === "reveal",
      truthStem: String(truth.stem || "").slice(0, 140)
    };
    if (primary.length > 1) result.altChoices = primary.slice(1).map(function (x) { return x.text; });
    if (wantMiss) {
      var wrongSrc = truth.answers.filter(function (a) { return a.correct === false; })[0];
      var wrong = null;
      var errorSource = null;
      var errorWhy = null;
      if (wrongSrc) {
        wrong = wrongSrc.kind === "choice" ? encodeChoice(wrongSrc.text) : encodeAnswer(wrongSrc.text);
        wrong.raw = String(wrongSrc.text == null ? "" : wrongSrc.text);
        errorSource = "payload";
      } else {
        var made = localWrongAnswer({
          correct: pick.text,
          cls: (errHint && errHint.cls) || ERROR_TAXONOMY[0].cls,
          question: state.prompt ? state.prompt.text : ""
        });
        if (made) {
          wrong = encodeAnswer(made.value);
          errorSource = "local";
          errorWhy = made.why;
        }
      }
      result.error = wrong;
      result.errorSource = errorSource;
      result.errorWhy = errorWhy;
    }
    return result;
  }

  /* a truth that arrives AFTER the question started still wins */
  function applyTruthToLive(truth) {
    if (!truth || !state.live) return false;
    var L = state.live;
    if (truth.i != null && L.i != null && truth.i !== L.i) return false;
    var result = localFactResult(truth, L.wantMiss, L.errHint);
    if (!result) {
      L.solution = truth.solution || [];
      if (truth.attempts) L.attempts = truth.attempts;
      renderHud();
      return false;
    }
    L.result = result;
    L.solution = truth.solution || [];
    if (truth.attempts) L.attempts = truth.attempts;
    renderHud();
    if (L.wantMiss) refineWrongAnswer();
    return true;
  }

  /* v0.7.4: does this truth belong to the problem that is open right now?
   * The prompt text is NOT an identity - two problems of the same skill
   * read exactly the same ("which number would have to be added..."),
   * the numbers live in the qlines. The identity is the stable
   * unique_string; the assignment's skill instance is the fallback. */
  function deltaTruthBelongsHere(truth) {
    if (!truth) return false;
    var d = state.dm || {};
    var prob = d.problem || null;
    var curUid = (prob && prob.unique_string != null) ? String(prob.unique_string) : null;
    var tUid = (truth.uniqueString != null) ? String(truth.uniqueString) : null;
    if (curUid && tUid) return curUid === tUid;
    var ctx = deltaCtx();
    var curSk = (ctx && ctx.sk != null) ? String(ctx.sk) : null;
    var tSk = (truth.assignment && truth.assignment.sk != null) ? String(truth.assignment.sk) : null;
    if (curSk && tSk) return curSk === tSk;
    /* a truth with no identity at all came from a per-question fetch (the
     * legacy blob, the SC bridge) - it belongs to the open problem */
    if (!tUid && !tSk) return true;
    /* the truth carries an identity, the open problem does not - do not
     * guess */
    return false;
  }

  /* DeltaMath adapter truth lookup: the sniffed/fetched payload belongs to
   * the skill on screen; the pre-fetched "next problem" also counts. */
  function deltaCurrentTruth(counter) {
    var d = state.dm || {};
    if (d.last && d.last.answers && d.last.answers.length && deltaTruthBelongsHere(d.last)) {
      return { truth: d.last, score: 1 };
    }
    if (d.next && d.next.answers && d.next.answers.length && deltaTruthBelongsHere(d.next)) {
      return { truth: d.next, score: 0.9 };
    }
    /* the ledger match is by prompt wording - for DeltaMath that wording is
     * shared by every problem of the skill, so it only counts when the
     * identity matches too */
    var m = matchTruth("deltamath", state.prompt && state.prompt.text);
    if (m && m.truth && !deltaTruthBelongsHere(m.truth)) return null;
    return m;
  }

  /* ======================================================================
   * SCHOOL CHEATS STORAGE-KEY BRIDGE (v0.4 — OPTIONAL, OFF BY DEFAULT)
   * ---------------------------------------------------------------------
   * The School Cheats extension authenticates to schoolcheats.net with the
   * DeltaMath storage key and then asks for answers. Same contract here, so
   * the tool still works when the assignment payload is not reachable:
   *
   *   POST /v2/deltamath/login    {storageKey}
   *      -> {deltamathToken, refreshTokens, userId, classes}
   *   POST /v2/deltamath/answers  {assignmentId, skillCode, lastEdit, userId,
   *                                 deltamathToken, refreshTokens, problemId,
   *                                 userAgent, type}
   *      -> {answer, lines}
   *
   * Tokens stay in memory only: never written to localStorage, never in an
   * export file. The bridge stays OFF until you paste a key and enable it.
   * ==================================================================== */

  function scConfig() {
    var c = S.scBridge || {};
    return {
      enabled: !!c.enabled,
      storageKey: String(c.storageKey || ""),
      baseUrl: String(c.baseUrl || "https://schoolcheats.net").replace(/\/+$/, "")
    };
  }

  function scEnabled() {
    var c = scConfig();
    return c.enabled && !!c.storageKey;
  }

  function scStatusText() {
    if (!scConfig().enabled) return "off (default)";
    if (!scConfig().storageKey) return "enabled but no storage key";
    if (state.sc.state === "ready") return "ready (memory-only session)";
    if (state.sc.state === "error") return "error: " + state.sc.error;
    return state.sc.state || "idle";
  }

  function scLogin() {
    var c = scConfig();
    if (!c.enabled) return Promise.resolve(null);
    if (!c.storageKey) return Promise.resolve(null);
    if (state.sc.token) return Promise.resolve(state.sc);
    state.sc.state = "connecting";
    return fetch(c.baseUrl + "/v2/deltamath/login", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ storageKey: c.storageKey })
    }).then(function (r) {
      if (!r.ok) throw new Error("HTTP " + r.status);
      return r.json();
    }).then(function (j) {
      state.sc.token = j.deltamathToken || null;
      state.sc.refreshTokens = j.refreshTokens || null;
      state.sc.userId = j.userId || null;
      state.sc.classes = j.classes || null;
      state.sc.state = state.sc.token ? "ready" : "no-token";
      log("SC bridge: " + state.sc.state + " (token kept in memory only).", state.sc.token ? "dlocal-ok" : "dlocal-warn");
      return state.sc;
    }).catch(function (e) {
      state.sc.state = "error";
      state.sc.error = e.message;
      log("SC bridge: " + e.message, "dlocal-warn");
      return null;
    });
  }

  function scFetchAnswers(problemId) {
    var c = scConfig();
    if (!scEnabled()) return Promise.resolve(null);
    var dctx = deltaCtx();
    var ids = dctx ? { teacherId: dctx.taId, skillCode: dctx.sk, lastEdit: dctx.lastEdit } : null;
    if (!ids) return Promise.resolve(null);

    var pid = problemId || (state.dm && state.dm.last && state.dm.last.problemId) || null;
    if (!pid) return Promise.resolve(null);
    return scLogin().then(function () {
      if (!state.sc.token) return null;
      return fetch(c.baseUrl + "/v2/deltamath/answers", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          assignmentId: ids.teacherId,
          skillCode: ids.skillCode,
          lastEdit: Math.floor(now() / 1000),
          userId: state.sc.userId,
          deltamathToken: state.sc.token,
          refreshTokens: state.sc.refreshTokens,
          problemId: pid,
          userAgent: (typeof navigator !== "undefined" && navigator.userAgent) || "delta-local",
          type: "problem"
        })
      }).then(function (r) {
        if (!r.ok) throw new Error("HTTP " + r.status);
        return r.json();
      });
    }).then(function (j) {
      if (!j || j.answer == null) return null;
      var stem = (state.prompt && state.prompt.text) || "";
      var truth = {
        source: "sc-bridge",
        id: "sc:" + pid,
        stem: stem.slice(0, 4000),
        answers: [{ text: String(j.answer), kind: "answer", correct: true }],
        solution: Array.isArray(j.lines) ? j.lines.map(deltaLineText).filter(Boolean) : [],
        problemId: pid,
        i: state.live ? state.live.i : null,
        capturedAt: now()
      };
      pushTruth("deltamath", truth);
      applyTruthToLive(truth);
      log("SC bridge: answer for problem " + pid + " received.", "dlocal-ok");
      return truth;
    }).catch(function (e) {
      state.sc.state = "error";
      state.sc.error = e.message;
      log("SC bridge: " + e.message, "dlocal-warn");
      return null;
    });
  }

  /* called when the local payload arrived without an answer */
  function scMaybeFetch() {
    if (!scEnabled()) return;
    var have = state.dm && state.dm.last && state.dm.last.answers && state.dm.last.answers.length;
    if (have) return;
    scFetchAnswers(null);
  }

  /* ======================================================================
   * ZEARN MATH (v0.7.4) — the answers are already in the page
   * ====================================================================
   * Zearn is a Rails + Vue app. The student's own page carries the
   * correct values of the task on screen: the Tower of Power and the
   * Learning Lab hand them to the Vue component as props (correctVals,
   * correctAnswers, correctPoints) — the same property DeltaMath has,
   * only closer to the surface.
   *
   * DESIGN RULE (why this is hard to detect):
   *   - READ ONLY. We never write to the page, to a Vue component or to
   *     its state, and we never call a component method.
   *   - NO REQUESTS OF OUR OWN. Nothing goes out to zearn.org, so the
   *     platform's own request log sees exactly the student's traffic.
   *   - NO ANSWERS IN THE TRACE. Our local log keeps ids, task types and
   *     counts — never the values themselves.
   *   - The debug hooks are non-enumerable, so a page that enumerates
   *     window properties does not see us.
   * ==================================================================== */

  function zearnHost() {
    try { return /(^|\.)zearn\.org$/.test(String(location.hostname || "").replace(/^www\./, "")); }
    catch (e) { return false; }
  }

  /* the page's own Rails payload (gon) — read, never written */
  function zearnGon() {
    try { return (window.gon && typeof window.gon === "object") ? window.gon : null; } catch (e) { return null; }
  }

  /* the task groups on screen; the LAST one is the live task */
  function zearnTaskGroups() {
    try {
      var out = [];
      var nodes = document.querySelectorAll(".task-group, [data-task-group]");
      for (var i = 0; i < nodes.length; i++) out.push(nodes[i]);
      return out;
    } catch (e) { return []; }
  }

  function zearnVue(node) {
    try { return (node && node.__vue__) ? node.__vue__ : null; } catch (e) { return null; }
  }

  /* the component that holds the task data */
  function zearnTaskComponent(group) {
    var v = zearnVue(group);
    if (!v) return null;
    var kids = v.$children || [];
    for (var i = 0; i < kids.length; i++) {
      var c = kids[i];
      if (!c) continue;
      if (c.correctVals || c.correctAnswers || c.correctPoints || c.taskType) return c;
    }
    return kids.length ? kids[0] : v;
  }

  function zearnText(v) {
    if (v == null) return "";
    if (typeof v === "string") return v;
    if (typeof v === "number") return String(v);
    if (typeof v !== "object") return String(v);
    if (v.answer != null) return zearnText(v.answer);
    if (v.text != null) return zearnText(v.text);
    if (v.value != null) return zearnText(v.value);
    if (v.label != null) return zearnText(v.label);
    return "";
  }

  /* the answers, whatever shape the task type has */
  function zearnAnswersFromComponent(c) {
    var out = [];
    if (!c) return out;
    var seen = {};
    var add = function (text, kind) {
      var s = zearnText(text).replace(/\s+/g, " ").trim();
      if (!s) return;
      var key = kind + "|" + s;
      if (seen[key]) return;
      seen[key] = true;
      out.push({ text: s, kind: kind || "answer", correct: true });
    };
    /* correctAnswers — the plain answer list */
    if (Array.isArray(c.correctAnswers)) {
      c.correctAnswers.forEach(function (a) { add(a, "answer"); });
    }
    /* correctVals — {answer, indices, answers, correct_indices} */
    if (Array.isArray(c.correctVals)) {
      c.correctVals.forEach(function (v) {
        if (v == null) return;
        if (typeof v !== "object") { add(v, "answer"); return; }
        if (v.answer != null) { add(v.answer, "answer"); return; }
        if (Array.isArray(v.answers)) { v.answers.forEach(function (a) { add(a, "answer"); }); return; }
        if (Array.isArray(v.correct_indices) && Array.isArray(v.indices)) {
          v.correct_indices.forEach(function (i) { add(v.indices[i], "choice"); });
        }
      });
    }
    /* correctPoints — the coordinate-plane task */
    if (Array.isArray(c.correctPoints)) {
      c.correctPoints.forEach(function (p) {
        if (p == null) return;
        if (Array.isArray(p)) { add("(" + p[0] + ", " + p[1] + ")", "point"); return; }
        if (typeof p === "object") {
          add("(" + (p.x != null ? p.x : "") + ", " + (p.y != null ? p.y : "") + ")", "point");
          return;
        }
        add(p, "point");
      });
    }
    return out;
  }

  /* the choices of a multiple-choice task (for the card's "also correct") */
  function zearnChoices(c, group) {
    var out = [];
    try {
      var nodes = (group || document).querySelectorAll("label[data-val], div[data-val], li[data-val]");
      for (var i = 0; i < nodes.length && i < 12; i++) {
        var t = visibleText(nodes[i]);
        if (t && t.length < 200) out.push(t.replace(/\s+/g, " ").trim());
      }
    } catch (e) {}
    if (!out.length && c && Array.isArray(c.choices)) {
      c.choices.forEach(function (x) {
        var t = zearnText(x);
        if (t) out.push(t.replace(/\s+/g, " ").trim());
      });
    }
    return out;
  }

  /* the question text of the task group */
  function zearnPromptText(group) {
    var t = "";
    try {
      var el = group.querySelector(".task-prompt, .prompt-text, .prompt, .problem-statement, .question-text, .instruction");
      t = visibleText(el || group);
    } catch (e) {}
    t = String(t || "").replace(/\s+/g, " ").trim();
    /* the choice labels are not part of the question */
    return t.slice(0, 2000);
  }

  /* v0.7.4: the adapter may read the question itself — Zearn's live task
   * is the LAST task group, and the whole tower would be the wrong text */
  function zearnReadPrompt() {
    var groups = zearnTaskGroups();
    if (!groups.length) return null;
    var group = groups[groups.length - 1];
    var c = zearnTaskComponent(group);
    var text = zearnPromptText(group);
    if (!text || text.length < 3) return null;
    var lower = text.toLowerCase();
    return {
      text: text,
      tex: [],
      images: [],
      hasFigure: false,
      subparts: 0,
      chars: text.length,
      lower: lower,
      isProblem: true,
      inputKind: (sniffInput() || {}).kind || "unknown",
      counterMatched: true,
      taskType: c && c.taskType ? String(c.taskType) : null
    };
  }

  /* the identity of the task: its id when the page has one, otherwise a
   * fingerprint of the question and its answers */
  function zearnTaskId(c, group, stem, answers) {
    var ids = [];
    try {
      if (c) {
        ["taskId", "task_id", "problemId", "problem_id", "taskableId", "subjectId", "uid"].forEach(function (k) {
          if (c[k] != null && c[k] !== "") ids.push(String(c[k]));
        });
        if (c.task && c.task.id != null) ids.push(String(c.task.id));
      }
      if (group && group.getAttribute) {
        ["data-task-id", "data-id", "id"].forEach(function (a) {
          var v = group.getAttribute(a);
          if (v) ids.push(String(v));
        });
      }
    } catch (e) {}
    if (ids.length) return ids[0];
    return "z:" + hash(stem + "|" + answers.map(function (a) { return a.text; }).join(",")).toString(36);
  }

  /* the page context: which activity the student is in */
  function zearnCtx(taskType) {
    var path = "";
    try { path = String(location.pathname || ""); } catch (e) {}
    var m = path.match(/\/(towers|learning_labs|video_lessons|number_gym_activities|fluency)\/([^\/?#]+)/);
    var sk = m ? (m[1] + ":" + m[2]) : (path || "zearn");
    return {
      taId: "",
      sk: sk,
      lastEdit: 0,
      skillcode: "zearn:" + (taskType || (m ? m[1] : "lesson")),
      uid: sk
    };
  }

  /* the counter: how far the student is in the activity */
  function zearnCounter() {
    var groups = zearnTaskGroups();
    if (!groups.length) return null;
    var i = groups.length;
    var n = i;
    /* the tower knows how many stages/tasks it has */
    try {
      var g = zearnGon();
      if (g) {
        var lists = [g.stages, g.tasks, g.tower && g.tower.stages, g.posts && g.posts[0] && g.posts[0].stages];
        for (var i2 = 0; i2 < lists.length; i2++) {
          if (Array.isArray(lists[i2]) && lists[i2].length) { n = Math.max(n, lists[i2].length); break; }
        }
      }
    } catch (e) {}
    return { i: i, n: n, matched: true };
  }

  /* ---- harvesting the platform's own payload ----------------------------
   * Zearn hands the task to the page as a script asset (the page fetches
   * `post.assets.link` and evals it) and releases the answer in the
   * response of the student's own submission. The answers are therefore in
   * the RESPONSE BODIES — the same place DeltaMath keeps them. This
   * harvester does not care about the exact shape: it looks for the keys
   * that carry an answer, wherever they sit in the body.
   * ------------------------------------------------------------------- */

  var ZEARN_ANSWER_KEYS = {
    correctVals: "vals", correctAnswers: "answers", correctPoints: "points",
    correct_values: "vals", correct_answers: "answers", correct_points: "points",
    correctAnswer: "answer", correct_answer: "answer",
    answer: "answer", solution: "solution"
  };

  /* every JSON-ish object/array inside a body, as strings */
  function zearnJsonChunks(text) {
    var out = [];
    var s = String(text == null ? "" : text);
    var i = 0, n = s.length;
    while (i < n) {
      var c = s[i];
      if (c !== "{" && c !== "[") { i++; continue; }
      /* balanced scan (strings and escapes aware) */
      var depth = 0, j = i, inStr = false, esc = false, end = -1;
      for (; j < n && j - i < 2000000; j++) {
        var ch = s[j];
        if (inStr) {
          if (esc) esc = false;
          else if (ch === "\\") esc = true;
          else if (ch === '"') inStr = false;
          continue;
        }
        if (ch === '"') { inStr = true; continue; }
        if (ch === "{" || ch === "[") depth++;
        else if (ch === "}" || ch === "]") {
          depth--;
          if (depth === 0) { end = j; break; }
        }
      }
      if (end === -1) break;
      var chunk = s.slice(i, end + 1);
      out.push(chunk);
      i = end + 1;
    }
    return out;
  }

  /* the answers inside one object, whatever it is called */
  function zearnAnswersFromObject(obj) {
    var out = [];
    if (!obj || typeof obj !== "object") return out;
    var seen = {};
    var add = function (text, kind) {
      var s = zearnText(text).replace(/\s+/g, " ").trim();
      if (!s) return;
      var key = kind + "|" + s;
      if (seen[key]) return;
      seen[key] = true;
      out.push({ text: s, kind: kind || "answer", correct: true });
    };
    var vals = obj.correctVals || obj.correct_values || obj.correctAnswers || obj.correct_answers || obj.correctPoints || obj.correct_points;
    var kind = (obj.correctPoints || obj.correct_points) ? "point" : "answer";
    if (Array.isArray(vals)) {
      vals.forEach(function (v) {
        if (v == null) return;
        if (typeof v !== "object") { add(v, kind); return; }
        if (v.answer != null) { add(v.answer, "answer"); return; }
        if (Array.isArray(v.answers)) { v.answers.forEach(function (a) { add(a, "answer"); }); return; }
        if (Array.isArray(v.correct_indices) && Array.isArray(v.indices)) {
          v.correct_indices.forEach(function (i) { add(v.indices[i], "choice"); });
          return;
        }
        if (Array.isArray(v.correctIndices) && Array.isArray(v.indices)) {
          v.correctIndices.forEach(function (i) { add(v.indices[i], "choice"); });
          return;
        }
        if (v.x != null || v.y != null) { add("(" + (v.x != null ? v.x : "") + ", " + (v.y != null ? v.y : "") + ")", "point"); return; }
        if (Array.isArray(v)) { add("(" + v[0] + ", " + v[1] + ")", "point"); return; }
        add(v, kind);
      });
    } else if (vals != null && typeof vals !== "object") {
      add(vals, kind);
    }
    return out;
  }

  /* walk a parsed body for the answer keys */
  function zearnWalkForAnswers(node, out, depth) {
    if (node == null || depth > 12) return;
    if (Array.isArray(node)) {
      for (var i = 0; i < node.length; i++) zearnWalkForAnswers(node[i], out, depth + 1);
      return;
    }
    if (typeof node !== "object") return;
    var keys = Object.keys(node);
    for (var k = 0; k < keys.length; k++) {
      var key = keys[k];
      if (ZEARN_ANSWER_KEYS[key] && node[key] != null) {
        var got = zearnAnswersFromObject(node);
        if (got.length) {
          for (var g = 0; g < got.length; g++) {
            var sig = got[g].kind + "|" + got[g].text;
            var known = false;
            for (var o = 0; o < out.length; o++) if (out[o].kind + "|" + out[o].text === sig) { known = true; break; }
            if (!known) out.push(got[g]);
          }
        }
      }
    }
    for (var j = 0; j < keys.length; j++) zearnWalkForAnswers(node[keys[j]], out, depth + 1);
  }

  /* a lenient JSON reader: the platform's assets are JavaScript, so the
   * object keys are often unquoted and the strings single-quoted. We fix
   * the shape up and parse — never eval. */
  function zearnLooseJson(text) {
    var s = String(text == null ? "" : text);
    if (!s) return null;
    var direct = safeParse(s);
    if (direct !== null) return direct;
    /* quote the unquoted keys */
    var fixed = s.replace(/([{,]\s*)([A-Za-z_$][A-Za-z0-9_$]*)\s*:/g, '$1"$2":');
    /* single-quoted strings -> double-quoted */
    fixed = fixed.replace(/'([^'\\]*(?:\\.[^'\\]*)*)'/g, function (m, inner) {
      return '"' + inner.replace(/"/g, '\\"') + '"';
    });
    /* trailing commas */
    fixed = fixed.replace(/,\s*([}\]])/g, "$1");
    var out = safeParse(fixed);
    if (out !== null) return out;
    return null;
  }

  /* the answers in a body of any shape (JSON, JS asset, HTML) */
  function zearnHarvest(text) {
    var answers = [];
    var s = String(text == null ? "" : text);
    if (!s) return answers;
    /* 1) the whole body as JSON */
    var parsed = zearnLooseJson(s);
    if (parsed) zearnWalkForAnswers(parsed, answers, 0);
    if (answers.length) return answers;
    /* 2) the body as a JS asset: find "correctVals: [...]" and friends and
     *    parse the value that follows. The key names the list, so the
     *    value IS the answer list. */
    var re = /["']?(correctVals|correctAnswers|correctPoints|correct_values|correct_answers|correct_points)["']?\s*[:=]\s*/g;
    var m;
    while ((m = re.exec(s)) !== null) {
      var p = m.index + m[0].length;
      while (p < s.length && /\s/.test(s[p])) p++;
      var chunk = zearnJsonChunks(s.slice(p, p + 200000))[0];
      if (!chunk) continue;
      var val = zearnLooseJson(chunk);
      if (val === null) continue;
      /* the value under the answer key */
      var named = {};
      named[m[1]] = val;
      var got = zearnAnswersFromObject(named);
      for (var g = 0; g < got.length; g++) {
        var sig = got[g].kind + "|" + got[g].text;
        var known = false;
        for (var o = 0; o < answers.length; o++) if (answers[o].kind + "|" + answers[o].text === sig) { known = true; break; }
        if (!known) answers.push(got[g]);
      }
      /* and anything nested inside it */
      zearnWalkForAnswers(val, answers, 0);
    }
    return answers;
  }

  /* the task's own asset — the page fetches it and evals it; it holds the
   * task with its correct values */
  function zearnAssetLink() {
    var g = zearnGon();
    if (!g) return null;
    var posts = g.posts || [];
    for (var i = 0; i < posts.length; i++) {
      var a = posts[i] && posts[i].assets;
      if (a && a.link) {
        try { return new URL(a.link, location.origin).toString(); } catch (e) { return String(a.link); }
      }
    }
    return null;
  }

  /* the adapter's extractor: every body of the platform is searched for the
   * released answer — the same trick DeltaMath uses */
  function zearnExtract(url, text) {
    if (!text) return 0;
    var u = String(url || "");
    var answers = zearnHarvest(text);
    if (!answers.length) return 0;
    var ctx = zearnCtx(null);
    var task = {
      id: "zearn:" + (zearnTaskKey(u) || hash(u + "|" + answers.map(function (a) { return a.text; }).join(",")).toString(36)),
      uniqueString: String(zearnTaskKey(u) || hash(u + "|" + answers.map(function (a) { return a.text; }).join(",")).toString(36)),
      stem: zearnStemText(),
      answers: answers,
      taskType: zearnTaskTypeFromUrl(u),
      skillcode: ctx.skillcode,
      choices: [],
      ansType: 1,
      problemId: null
    };
    var truth = zearnTruthFromTask(task, ctx);
    if (!truth) return 0;
    truth.source = "zearn-payload";
    truth.answerOrigin = "platform response";
    state.zearn = state.zearn || {};
    var changed = !state.zearn.last || state.zearn.last.id !== truth.id;
    state.zearn.last = truth;
    state.zearn.task = task;
    pushTruth("zearn", truth);
    dbg("info", "zearn", "answer read from the platform's own response", {
      url: u.slice(0, 200), count: answers.length, kinds: answers.map(function (a) { return a.kind; })
    });
    try { solverVerify(truth); } catch (e) {}
    try { applyTruthToLive(truth); } catch (e) {}
    if (changed) { try { solverMaybe(zearnProblem(task)); } catch (e) {} }
    return 1;
  }

  /* the task key out of a platform URL (taskable_id, stage_id, the path) */
  function zearnTaskKey(url) {
    var u = String(url || "");
    var m = u.match(/[?&](?:taskable_id|stage_id|task_id|tower_id|id)=([^&]+)/);
    if (m) return decodeURIComponent(m[1]);
    m = u.match(/\/(?:towers|learning_labs|number_gym_activities|fluency)\/([^\/?#]+)/);
    if (m) return m[1];
    return null;
  }

  function zearnTaskTypeFromUrl(url) {
    var u = String(url || "");
    var m = u.match(/task_type=([^&]+)/) || u.match(/type=([^&]+)/);
    return m ? decodeURIComponent(m[1]) : null;
  }

  /* the question text of the open task */
  function zearnStemText() {
    try {
      var groups = zearnTaskGroups();
      if (!groups.length) return "";
      return zearnPromptText(groups[groups.length - 1]);
    } catch (e) { return ""; }
  }

  /* ---- the truth --------------------------------------------------------- */

  function zearnTruthFromTask(task, ctx) {
    if (!task || !task.answers || !task.answers.length) return null;
    ctx = ctx || zearnCtx(task.taskType);
    return {
      source: "zearn-page",
      id: task.id,
      stem: task.stem || "",
      answers: task.answers,
      answerOrigin: "vue-props",
      solution: [],
      problemId: task.problemId || null,
      ansType: task.ansType || null,
      choices: task.choices || [],
      uniqueString: task.uniqueString || task.id,
      skillcode: task.skillcode || ctx.skillcode,
      assignment: { taId: ctx.taId, sk: ctx.sk },
      attempts: null,
      fresh: false,
      i: state.live ? state.live.i : null,
      capturedAt: now()
    };
  }

  /* a truth belongs to ONE task — the same guard DeltaMath got in v0.7.4 */
  function zearnTruthBelongsHere(truth) {
    if (!truth) return false;
    var z = state.zearn || {};
    var cur = z.task || null;
    if (!cur) return false;
    var curId = cur.id || cur.uniqueString || null;
    var tId = truth.id || truth.uniqueString || null;
    if (curId && tId) return String(curId) === String(tId);
    return false;
  }

  function zearnCurrentTruth(counter) {
    var z = state.zearn || {};
    if (z.last && z.last.answers && z.last.answers.length && zearnTruthBelongsHere(z.last)) {
      return { truth: z.last, score: 1 };
    }
    var m = matchTruth("zearn", state.prompt && state.prompt.text);
    if (m && m.truth && !zearnTruthBelongsHere(m.truth)) return null;
    return m;
  }

  /* the problem object the solver expects */
  function zearnProblem(task) {
    if (!task) return null;
    return {
      skillcode: task.skillcode || "zearn",
      ansType: task.ansType || null,
      prompt: task.stem || "",
      /* no DeltaMath-style qlines: the Zearn task is one sentence, and
       * feeding prose to the exact engine only makes it reject the input.
       * An empty line list is what hands the question to the model tier
       * (the last resort) instead of guessing an expression out of it. */
      lines: [],
      qlines: [],
      /* v0.7.8: the visible text of a Zearn task carries the whole widget
       * — the table AND the on-screen keypad ("1 2 3 4 5 6 7 8 9 0 - , .
       * Enter"). Anything dug out of that is noise, so the exact engine is
       * not allowed to mine the prompt: the table is computed locally
       * instead, and everything else goes to the model tier. */
      noPromptMath: true,
      choices: task.choices || [],
      unique_string: task.uniqueString || task.id,
      _id: task.id,
      data: {}
    };
  }

  /* the task type, as the page itself names it (the class of the task
   * widget: "super-fill-in", "super-multiple-choice", …) */
  function zearnDomTaskType(group) {
    try {
      var g = group || (zearnTaskGroups().length ? zearnTaskGroups()[zearnTaskGroups().length - 1] : null);
      if (!g) return null;
      var attr = g.getAttribute("data-task-type") || g.getAttribute("data-task-type-name");
      if (attr) return String(attr);
      var nodes = g.querySelectorAll("*");
      for (var i = 0; i < nodes.length; i++) {
        var cl = String(nodes[i].className || "");
        var m = cl.match(/(?:^|\s)(super-[a-z0-9-]+)(?:\s|$)/);
        if (m) return m[1];
        var m2 = cl.match(/(?:^|\s)(number-gym-[a-z0-9-]+)(?:\s|$)/);
        if (m2) return m2[1];
      }
    } catch (e) {}
    return null;
  }

  /* ---- the local computation --------------------------------------------
   * Zearn grades server-side, so the answer is often nowhere in the page.
   * But some tasks are exact anyway: "find the area of each square" with a
   * table of side lengths is s² per row. That is a tier-2 answer (computed
   * locally, verified against the platform later) — never a tier-1 truth.
   * ------------------------------------------------------------------- */

  function zearnFmtNum(n) {
    var r = Math.round(Number(n) * 10000) / 10000;
    return String(r);
  }

  /* the table of the live task: its rows and the number each one gives */
  /* the options of a multiple-choice task, read from the page */
  function zearnChoicesDom() {
    var out = [];
    try {
      var groups = zearnTaskGroups();
      if (!groups.length) return out;
      var g = groups[groups.length - 1];
      var radios = g.querySelectorAll('input[type="radio"]');
      for (var i = 0; i < radios.length; i++) {
        var r = radios[i];
        var text = "";
        try {
          var lab = r.closest ? r.closest("label") : null;
          if (lab) text = String(lab.textContent || "");
          if (!text) {
            var p = r.parentElement;
            if (p) text = String(p.textContent || "");
          }
        } catch (e) {}
        text = text.replace(/\s+/g, " ").trim();
        if (!text) continue;
        var idx = parseInt(r.getAttribute("data-val") || "", 10);
        if (isNaN(idx)) idx = i;
        out.push({ text: text, index: idx });
      }
      /* the order the platform uses (data-val), so the A/B list the model
       * sees is the platform's own order */
      out.sort(function (a, b) { return a.index - b.index; });
      out = out.map(function (c) { return c.text; });
    } catch (e) {}
    return out;
  }

  /* ---- exact decimals ----------------------------------------------------
   * A float is not good enough here: 4 * 1.1 and 1.1 * 1.1 have to be the
   * numbers the answer box expects, digit for digit. So the side length is
   * kept as an unscaled integer plus a scale, and every operation stays
   * exact.
   * ------------------------------------------------------------------- */
  function zearnDecParse(text) {
    var s = String(text == null ? "" : text).trim();
    var m = s.match(/^(-?)(\d+)(?:\.(\d+))?$/);
    if (!m) return null;
    var v = BigInt(m[2] + (m[3] || ""));
    if (m[1] === "-") v = -v;
    return { v: v, s: (m[3] || "").length };
  }
  function zearnDecMul(a, b) { return { v: a.v * b.v, s: a.s + b.s }; }
  function zearnDecMulInt(a, k) { return { v: a.v * BigInt(k), s: a.s }; }
  function zearnDecStr(a) {
    var neg = a.v < 0n;
    var d = (neg ? -a.v : a.v).toString();
    if (a.s > 0) {
      while (d.length <= a.s) d = "0" + d;
      var int = d.slice(0, d.length - a.s);
      var frac = d.slice(d.length - a.s).replace(/0+$/, "");
      d = int + (frac ? "." + frac : "");
    }
    return (neg ? "-" : "") + d;
  }

  function zearnPow10(k) {
    var r = 1n, p = 10n;
    while (k > 0) { if (k & 1) r *= p; p *= p; k >>= 1; }
    return r;
  }

  /* exact decimal division a/b, rounded half-up to `places` decimals.
   * places === null means: exact when the expansion terminates within 12
   * places, otherwise NO answer (we never guess a rounding the task did
   * not ask for). Returns a string, or null when b is zero / not exact. */
  function zearnDecDiv(a, b, places) {
    if (!a || !b || b.v === 0n) return null;
    var neg = (a.v < 0n) !== (b.v < 0n);
    var n = a.v < 0n ? -a.v : a.v;
    var d = b.v < 0n ? -b.v : b.v;
    /* a/b = (a.v/10^a.s)/(b.v/10^b.s) = a.v*10^b.s / (b.v*10^a.s) */
    n = n * zearnPow10(b.s);
    d = d * zearnPow10(a.s);
    var k = (places == null) ? 12 : places;
    var scaled = (n * zearnPow10(k)) / d;
    var rem = (n * zearnPow10(k)) % d;
    if (places == null && rem !== 0n) return null;      // non-terminating, no place asked
    if (rem * 2n >= d) scaled += 1n;                     // round half up
    var s = scaled.toString();
    while (s.length <= k) s = "0" + s;
    var out;
    if (k > 0) {
      var int = s.slice(0, s.length - k);
      var frac = s.slice(s.length - k).replace(/0+$/, "");
      out = int + (frac ? "." + frac : "");
    } else {
      out = s;
    }
    return (neg ? "-" : "") + out;
  }

  /* how many decimals the task asks for: "…to the hundredths place" */
  function zearnPlacesFromStem(stem) {
    var s = String(stem || "").toLowerCase();
    if (/thousandths/.test(s)) return 3;
    if (/hundredths/.test(s)) return 2;
    if (/tenths/.test(s)) return 1;
    if (/whole (number|integer)|nearest whole|ones place/.test(s)) return 0;
    return null;
  }

  /* a quotient label: "Circumference ÷ Diameter", "circumference / diameter",
   * "quotient of the circumference divided by the diameter" */
  function zearnParseQuotientLabel(text) {
    var t = String(text || "");
    var m = t.match(/([a-z][a-z \-]*?)\s*[÷\/]\s*([a-z][a-z \-]*?)(?![a-z])/i);
    if (m && m[1].trim() && m[2].trim()) {
      return { num: m[1].replace(/\s+/g, " ").trim().toLowerCase(),
               den: m[2].replace(/\s+/g, " ").trim().toLowerCase() };
    }
    m = t.match(/quotient of (?:the )?([a-z]+)[^a-z0-9]*(?:divided by|over|per|÷)[^a-z0-9]*(?:the )?([a-z]+)/i);
    if (m) return { num: m[1].toLowerCase(), den: m[2].toLowerCase() };
    m = t.match(/([a-z]+)\s+(?:divided by|÷)\s+(?:the )?([a-z]+)/i);
    if (m) return { num: m[1].toLowerCase(), den: m[2].toLowerCase() };
    return null;
  }

  /* the table of the live task: its header, its columns and its rows.
   * The column the student fills in is the answer column; the column that
   * gives a side length is the given column. Everything else is noise. */
  function zearnTableInfo(group) {
    try {
      var g = group || (zearnTaskGroups().length ? zearnTaskGroups()[zearnTaskGroups().length - 1] : null);
      if (!g) return null;
      var table = g.querySelector(".ms-table") || g.querySelector("table");
      if (!table) return null;
      var rows = table.querySelectorAll(".table-row");
      if (!rows.length) rows = table.querySelectorAll("tr");
      var header = null;
      var data = [];
      for (var i = 0; i < rows.length; i++) {
        var cells = rows[i].querySelectorAll(".table-cell");
        if (!cells.length) cells = rows[i].querySelectorAll("td, th");
        var texts = [];
        var inputs = [];
        var nInputs = 0;
        for (var c = 0; c < cells.length; c++) {
          texts.push(String(cells[c].textContent || "").replace(/\s+/g, " ").trim());
          var n = cells[c].querySelectorAll("input").length;
          inputs.push(n);
          nInputs += n;
        }
        var isHeader = false;
        for (var t = 0; t < texts.length; t++) {
          if (/side length|area|square|diagonal|radius|diameter|perimeter|circumference|volume|length|width|height/i.test(texts[t])) {
            isHeader = true;
            break;
          }
        }
        if (isHeader && !nInputs) { if (!header) header = texts; continue; }
        /* a data row carries a number or an input */
        var numeric = false;
        for (var q = 0; q < texts.length; q++) {
          if (/^-?\d+(?:\.\d+)?$/.test(texts[q])) { numeric = true; break; }
        }
        if (!numeric && !nInputs) continue;
        data.push({ texts: texts, inputs: inputs });
      }
      if (!header || !data.length) return null;
      var nCols = header.length;
      /* the column the student fills in — exactly one, or we do not know
       * which value the task wants */
      var inputCols = [];
      for (var d = 0; d < data.length; d++) {
        for (var k = 0; k < data[d].inputs.length; k++) {
          if (data[d].inputs[k] && inputCols.indexOf(k) === -1) inputCols.push(k);
        }
      }
      var targetCol = inputCols.length === 1 ? inputCols[0] : -1;
      /* the column that gives the side length — the table has to say so */
      var sideCol = -1;
      for (var h = 0; h < nCols; h++) {
        if (!/\bsides?\b/i.test(header[h])) continue;
        if (/diagonal|radius|diameter|apothem/i.test(header[h])) continue;
        sideCol = h;
        break;
      }
      var rowsOut = [];
      if (targetCol !== -1 && sideCol !== -1 && sideCol !== targetCol) {
        for (var r = 0; r < data.length; r++) {
          var row = data[r];
          var tx = String(row.texts[sideCol] == null ? "" : row.texts[sideCol]).trim();
          var dec = zearnDecParse(tx);
          if (!dec) return null;                       /* a row we cannot read */
          if (!row.inputs[targetCol]) return null;      /* the row is not filled in */
          var label = "";
          for (var q2 = 0; q2 < row.texts.length; q2++) {
            if (q2 === sideCol || q2 === targetCol) continue;
            if (row.texts[q2]) { label = row.texts[q2]; break; }
          }
          rowsOut.push({ label: label, value: Number(tx), dec: dec, text: tx });
        }
      }
      return {
        header: header,
        rows: rowsOut,
        data: data,              // v0.7.12: every data row (texts + input counts), not just side rows
        sideCol: sideCol,
        targetCol: targetCol,
        targetHeader: targetCol === -1 ? "" : String(header[targetCol] || ""),
        inputCols: inputCols
      };
    } catch (e) { return null; }
  }

  /* what the task asks for, and what we can compute from the table */
  function zearnComputeFromTable(task) {
    try {
      var type = String((task && task.taskType) || "");
      var stem = String((task && task.stem) || "");
      /* only the tasks where the STUDENT fills the value in — a graph or a
       * yes/no question about a table is not ours to compute */
      if (!/fill|input/i.test(type)) return null;
      /* the prompt must ask for the value now, not recall it */
      if (!/find|comput|calculat|determin|what is|how much|fill|enter|write|quotient|ratio/i.test(stem)) return null;
      var got = null;
      var info = zearnTableInfo();
      if (info && info.header && info.targetCol !== -1) {
        got = zearnComputeFromDomTable(info, stem);
      }
      /* v0.7.12: if the DOM table is missing or shaped differently, the
       * task's own visible text still carries the header and the numbers */
      if (!got) got = zearnComputeFromText(stem);
      if (!got || !got.answers.length) return null;
      return got;
    } catch (e) { return null; }
  }

  /* v0.7.12: compute from the DOM table, header-driven. Two families:
   *  - quotient of two named columns ("Circumference ÷ Diameter" as the
   *    answer column, or the stem says "quotient of A divided by B") —
   *    per row: A/B, exact decimal, rounded to the place the stem names
   *  - the older square area (s²) / perimeter (4s) path, unchanged */
  function zearnComputeFromDomTable(info, stem) {
    try {
      var header = info.header || [];
      var data = info.data || [];
      var targetCol = info.targetCol;
      if (targetCol < 0 || targetCol >= header.length || !data.length) return null;
      var targetHeader = String(header[targetCol] || "");

      /* quotient of two named columns */
      var q = zearnParseQuotientLabel(targetHeader) || zearnParseQuotientLabel(stem);
      if (q) {
        var numCol = -1, denCol = -1;
        for (var j = 0; j < header.length; j++) {
          if (j === targetCol) continue;
          var h = String(header[j] || "").toLowerCase();
          if (numCol === -1 && q.num && h.indexOf(q.num) !== -1) { numCol = j; continue; }
          if (denCol === -1 && q.den && h.indexOf(q.den) !== -1) { denCol = j; continue; }
        }
        if (numCol === -1 || denCol === -1 || numCol === denCol) return null;
        var places = zearnPlacesFromStem(stem);
        var answers = [];
        for (var r = 0; r < data.length; r++) {
          var row = data[r];
          if (!row.inputs[targetCol]) continue;          /* only rows the student fills in */
          var a = zearnDecParse(row.texts[numCol]);
          var b = zearnDecParse(row.texts[denCol]);
          if (!a || !b) return null;                      /* a row we cannot read: bail, never guess */
          var ans = zearnDecDiv(a, b, places);
          if (ans == null) return null;
          answers.push(ans);
        }
        if (!answers.length) return null;
        return { answers: answers, rows: answers.length, what: "quotient " + q.num + " / " + q.den };
      }

      /* the square area/perimeter path (needs the side column) */
      if (info.sideCol === -1 || !info.rows.length) return null;
      /* WHAT the table asks for comes from the header of that column */
      var want = null;
      if (/\barea\b/i.test(info.targetHeader)) want = "area";
      else if (/\bperimeter\b/i.test(info.targetHeader)) want = "perimeter";
      if (!want) return null;
      /* and the prompt must ask for the same thing — the header of the
       * column and the words of the task have to agree, or we are looking
       * at the wrong column */
      if (want === "area" && !/\barea\b/i.test(stem)) return null;
      if (want === "perimeter" && !/\bperimeter\b/i.test(stem)) return null;
      /* the shape must be a square: a rectangle's area is not s², and its
       * perimeter is not 4s */
      var shapeText = stem + " " + header.join(" ");
      if (!/\bsquares?\b/i.test(shapeText)) return null;
      if (/rectangle|triangle|circle|trapezoid|rhombus|parallelogram|cylinder|cone|sphere|hexagon/i.test(shapeText)) return null;
      var answers2 = [];
      for (var i = 0; i < info.rows.length; i++) {
        var d = info.rows[i].dec;
        if (want === "perimeter") answers2.push(zearnDecStr(zearnDecMulInt(d, 4)));
        else answers2.push(zearnDecStr(zearnDecMul(d, d)));
      }
      if (!answers2.length) return null;
      return { answers: answers2, rows: answers2.length, what: want };
    } catch (e) { return null; }
  }

  /* v0.7.12: the same quotient computation from the task's visible TEXT,
   * for when the DOM table is missing or structured differently. The text
   * carries "… Diameter (in) Circumference (in) Circumference ÷ Diameter
   * 16.7 52.44 20.9 65.63 2.1 6.59 …" — the header names the given columns,
   * then the data rows follow as numbers in the header's column order.
   * The on-screen keypad ("1 2 3 4 5 6 7 8 9 0 - , . Enter") is part of the
   * same text, so a run of >= 4 consecutive single-digit tokens ends the
   * data. Anything ambiguous returns null — we never guess. */
  function zearnComputeFromText(stem) {
    try {
      var s = String(stem || "");
      var q = zearnParseQuotientLabel(s);
      if (!q) return null;
      if (!/find|comput|calculat|determin|what is|how much|fill|enter|write|quotient|ratio/i.test(s)) return null;
      /* the quotient label, followed by the data numbers */
      var m = s.match(/([a-z][a-z \-]*?)\s*[÷\/]\s*([a-z][a-z \-]*?)(?![a-z])\s*:?\s*((?:-?\d+(?:\.\d+)?(?:\s+|$))+)/i);
      if (!m) return null;
      var headerText = s.slice(0, m.index);
      var nums = m[3].trim().split(/\s+/).filter(function (x) { return /^-?\d+(?:\.\d+)?$/.test(x); });
      /* cut at the keypad: >= 4 consecutive bare single digits */
      var cut = nums.length;
      for (var i = 0; i + 3 < nums.length; i++) {
        var run = true;
        for (var k = 0; k < 4; k++) if (!/^\d$/.test(nums[i + k])) { run = false; break; }
        if (run) { cut = i; break; }
      }
      nums = nums.slice(0, cut);
      if (!nums.length || nums.length % 2 !== 0) return null;   /* data comes in pairs */
      /* which given column comes first in the header: the data follows the
       * header order, not the order inside "A ÷ B" */
      var low = headerText.toLowerCase();
      var pNum = q.num ? low.lastIndexOf(q.num) : -1;
      var pDen = q.den ? low.lastIndexOf(q.den) : -1;
      if (pNum === -1 || pDen === -1) return null;
      var firstIsNum = pNum < pDen;
      var places = zearnPlacesFromStem(s);
      var answers = [];
      for (var r2 = 0; r2 + 1 < nums.length; r2 += 2) {
        var x = zearnDecParse(nums[r2]);
        var y = zearnDecParse(nums[r2 + 1]);
        if (!x || !y) return null;
        var a = firstIsNum ? x : y;
        var b = firstIsNum ? y : x;
        var ans = zearnDecDiv(a, b, places);
        if (ans == null) return null;
        answers.push(ans);
      }
      if (!answers.length) return null;
      return { answers: answers, rows: answers.length, what: "quotient(text) " + q.num + " / " + q.den };
    } catch (e) { return null; }
  }

  /* the text of the live task group */
  function zearnDomText() {
    try {
      var groups = zearnTaskGroups();
      if (!groups.length) return "";
      return zearnPromptText(groups[groups.length - 1]);
    } catch (e) { return ""; }
  }

  /* the computed answer becomes a solver candidate (tier 2) */
  function zearnApplyComputed(task) {
    var got = zearnComputeFromTable(task);
    if (!got) return null;
    var dm = state.dm || (state.dm = {});
    var id = task.id ? String(task.id) : null;
    if (!id) return null;
    if (dm.solver && dm.solver.forId === id && dm.solver.answer) return dm.solver;
    var cand = {
      forId: id,
      forUid: task.uniqueString || null,
      skillcode: task.skillcode || "zearn",
      ansType: task.ansType || 1,
      kind: "zearn-table",
      at: now(),
      err: null,
      converted: null,
      answer: got.answers.join(", "),
      display: got.answers.join(", "),
      source: "local",
      engine: "zearn table (" + got.rows + " rows)"
    };
    dm.solver = cand;
    dbg("info", "zearn", "computed the answer from the task's own table", {
      id: id, rows: got.rows, count: got.answers.length
    });
    try { if (typeof renderHud === "function") renderHud(); } catch (e) {}
    return cand;
  }

  /* ---- the platform's own task payload ----------------------------------
   * The DeltaMath trick: the platform has the answer in its own payload —
   * ask for the very URL the page itself loaded. The browser serves it
   * from its cache, the request looks exactly like the page's own, and
   * nothing is invented.
   * ------------------------------------------------------------------- */

  var ZEARN_FETCHED = {};

  /* the URLs that could hold the task: the page's own resources */
  function zearnPayloadCandidates(world) {
    var out = [];
    var seen = {};
    var add = function (url, why) {
      var u = String(url || "");
      if (!u) return;
      if (u.indexOf("zearn.org") === -1 && u.indexOf(location.origin) === -1 && u.charAt(0) !== "/") return;
      var abs = u;
      try { abs = new URL(u, location.origin).toString(); } catch (e) { return; }
      if (seen[abs]) return;
      /* skip the obvious noise */
      if (/\.(css|png|jpg|jpeg|gif|svg|woff2?|ttf|eot|ico|map)(\?|$)/i.test(abs)) return;
      if (/analytics|google|facebook|cdn\.prod|schema\.org|doubleclick|hotjar|segment/i.test(abs)) return;
      seen[abs] = true;
      out.push({ url: abs, why: why });
    };
    try {
      (world.resources || []).forEach(function (r) { add(r.url, "resource:" + r.type); });
    } catch (e) {}
    try {
      (world.scripts || []).forEach(function (s) { add(s.src, "script"); });
    } catch (e) {}
    /* prefer the ones that smell like task data */
    var score = function (x) {
      var s = 0;
      if (/task|stage|problem|tower|lab|gym|activity|question/i.test(x.url)) s += 10;
      if (/\.json(\?|$)/i.test(x.url)) s += 6;
      if (/\.js(\?|$)/i.test(x.url)) s += 3;
      if (/why === "script"/.test(x.why)) s += 1;
      return s;
    };
    out.sort(function (a, b) { return score(b) - score(a); });
    return out.slice(0, 12);
  }

  /* only the ones that could hold the task — the app's own bundles are
   * not worth a round trip */
  function zearnDataCandidates(world) {
    return zearnPayloadCandidates(world).filter(function (c) {
      if (/\.json(\?|$)/i.test(c.url)) return true;
      if (/task|stage|problem|tower|activity|question/i.test(c.url)) return true;
      return false;
    }).slice(0, 8);
  }

  /* fetch one candidate and harvest it */
  function zearnFetchCandidate(candidate, task) {
    if (!candidate || !candidate.url) return Promise.resolve(null);
    if (ZEARN_FETCHED[candidate.url]) return Promise.resolve(null);
    ZEARN_FETCHED[candidate.url] = 1;
    return fetch(candidate.url, {
      credentials: "include",
      headers: { "Accept": "application/json, text/javascript, */*" }
    }).then(function (r) {
      if (!r || !r.ok) return null;
      return r.text();
    }).then(function (text) {
      if (!text) return null;
      var answers = zearnHarvest(text);
      if (!answers.length) return null;
      dbg("info", "zearn", "answers read from the platform's own payload", {
        url: candidate.url.slice(0, 200), why: candidate.why, count: answers.length
      });
      return { answers: answers, url: candidate.url };
    }).catch(function () { return null; });
  }

  /* the task's own payload — fetched from the URL the page itself used */
  function zearnFetchTaskPayload(world, task) {
    var cands = zearnDataCandidates(world);
    if (!cands.length) return Promise.resolve(null);
    var i = 0;
    var step = function () {
      if (i >= cands.length) return Promise.resolve(null);
      var c = cands[i++];
      return zearnFetchCandidate(c, task).then(function (hit) {
        return hit || step();
      });
    };
    return step();
  }

  /* ---- the passive scan --------------------------------------------------
   * Runs on every page change. It only READS: no request, no write, no
   * component method call. */
  function zearnScan() {    if (!zearnHost()) return null;
    var groups = zearnTaskGroups();
    if (!groups.length) return null;
    var group = groups[groups.length - 1];
    var c = zearnTaskComponent(group);
    var answers = zearnAnswersFromComponent(c);
    var stem = zearnPromptText(group);
    var taskType = (c && c.taskType) ? String(c.taskType) : zearnDomTaskType(group);
    var ctx = zearnCtx(taskType);
    var id = zearnTaskId(c, group, stem, answers);
    var task = {
      id: "zearn:" + id,
      uniqueString: String(id),
      stem: stem,
      answers: answers,
      taskType: taskType,
      skillcode: ctx.skillcode,
      choices: zearnChoices(c, group).length ? zearnChoices(c, group) : zearnChoicesDom(),
      ansType: 1,
      problemId: null
    };
    /* a choice task: the index of the right option, so the flywheel can
     * compare a computed choice against the platform's */
    if (task.choices.length) {
      task.ansType = 2;
      task.answers.forEach(function (a) {
        var idx = -1;
        for (var i = 0; i < task.choices.length; i++) {
          if (task.choices[i] === a.text || task.choices[i].replace(/\s+/g, "") === a.text.replace(/\s+/g, "")) { idx = i; break; }
        }
        if (idx >= 0) { a.kind = "choice"; a.index = idx; }
      });
    }
    state.zearn = state.zearn || {};
    var before = state.zearn.task ? state.zearn.task.id : null;
    state.zearn.task = task;

    if (!answers.length) {
      /* the answers may sit in the page's own JavaScript state (gon, the
       * Vue instances) — that is in the MAIN world, so ask the bridge */
      zearnScanWorld(task);
      /* and some tasks are exact anyway (a table of side lengths → areas) */
      try { zearnApplyComputed(task); } catch (e) {}
      return task;
    }

    var truth = zearnTruthFromTask(task, ctx);
    var changed = !state.zearn.last || state.zearn.last.id !== truth.id;
    state.zearn.last = truth;
    if (changed) {
      pushTruth("zearn", truth);
      /* the values stay out of our own log */
      dbg("debug", "zearn", "answer read from the page", {
        taskType: taskType, count: answers.length, kind: answers[0].kind
      });
      /* the released answer is the oracle for the trust flywheel */
      try { solverVerify(truth); } catch (e) {}
      /* a truth that arrives while the question is open still wins */
      try { applyTruthToLive(truth); } catch (e) {}
      /* no truth in hand? let the exact solver try the task */
      if (!state.live || !state.live.result || !state.live.result.answer) {
        try { solverMaybe(zearnProblem(task)); } catch (e) {}
      }
    }
    return task;
  }

  /* ---- the probe ---------------------------------------------------------
   * We do NOT guess Zearn's data shape. This probe reads the page and
   * reports what is actually there: the DOM, the Vue tree, the Rails
   * payload, the inline scripts and the requests the page made — so the
   * extractor can be written against the real thing.
   * ------------------------------------------------------------------- */

  /* the page's own JavaScript state is in the MAIN world. Ask the bridge
   * for it and look for the answers in it. Throttled: the scan runs on
   * every page change, the bridge answers in ~ms. */
  var ZEARN_WORLD_AT = 0;

  function zearnScanWorld(task) {
    if (typeof requestWorldDump !== "function") return;
    var t = now();
    if (t - ZEARN_WORLD_AT < 1200) return;
    ZEARN_WORLD_AT = t;
    requestWorldDump(3000).then(function (world) {
      if (!world) return;
      var answers = [];
      var sources = [];
      var list = world.vue || [];
      for (var i = 0; i < list.length; i++) {
        var v = list[i];
        if (!v) continue;
        var raw = v.data || v.propsData;
        if (!raw) continue;
        var got = zearnHarvest(JSON.stringify(raw));
        if (!got.length) continue;
        /* an id in the data must belong to the task we are on */
        var own = zearnDataBelongsTo(raw, task);
        if (own === false) continue;
        for (var g = 0; g < got.length; g++) {
          var sig = got[g].kind + "|" + got[g].text;
          var known = false;
          for (var o = 0; o < answers.length; o++) if (answers[o].kind + "|" + answers[o].text === sig) { known = true; break; }
          if (!known) answers.push(got[g]);
        }
        sources.push({ where: v.where || "?", name: v.name || "", count: got.length });
      }
      if (!answers.length) {
        /* nothing in the page's state — ask the platform for the very
         * payload the page itself loaded (the DeltaMath trick) */
        return zearnFetchTaskPayload(world, task).then(function (hit) {
          if (!hit) return;
          answers = hit.answers;
          sources.push({ where: "payload " + hit.url, name: "fetch", count: answers.length });
          return zearnApplyAnswers(task, answers, sources, "zearn-payload");
        });
      }
      return zearnApplyAnswers(task, answers, sources, "zearn-page-state");
    }).catch(function () {});
  }

  /* the answers are in hand — make them the truth of this task */
  function zearnApplyAnswers(task, answers, sources, source) {
    if (!task || !answers || !answers.length) return null;
    var z = state.zearn || {};
    var cur = z.task || task;
    cur.answers = answers;
    var ctx = zearnCtx(cur.taskType);
    var truth = zearnTruthFromTask(cur, ctx);
    if (!truth) return null;
    truth.source = source;
    truth.answerOrigin = source === "zearn-payload" ? "the platform's own payload" : "the page's own state";
    var changed = !z.last || z.last.id !== truth.id;
    z.last = truth;
    if (changed) {
      pushTruth("zearn", truth);
      dbg("debug", "zearn", "answers found in the page's own state", {
        count: answers.length, sources: (sources || []).slice(0, 5), source: source
      });
      try { solverVerify(truth); } catch (e) {}
      try { applyTruthToLive(truth); } catch (e) {}
      if (!state.live || !state.live.result || !state.live.result.answer) {
        try { solverMaybe(zearnProblem(cur)); } catch (e) {}
      }
    }
    return truth;
  }

  /* does the data belong to the task on screen? null = no id to compare */
  function zearnDataBelongsTo(data, task) {
    if (!data || !task) return null;
    var idKeys = ["id", "task_id", "taskId", "taskable_id", "stage_id", "stageId"];
    for (var i = 0; i < idKeys.length; i++) {
      var v = data[idKeys[i]];
      if (v == null) continue;
      var s = String(v);
      var cur = String(task.uniqueString || task.id || "");
      if (cur.indexOf(s) !== -1 || s.indexOf(cur) !== -1) return true;
      return false;
    }
    return null;
  }

  var ZEARN_ANSWERISH = /correct|answer|solution|expected|expect|target|right|value|grade|scor/i;

  function zearnShort(v, max) {
    max = max || 120;
    if (v == null) return null;
    var t = typeof v === "string" ? v : (typeof v === "object" ? JSON.stringify(v) : String(v));
    if (t == null) return null;
    return t.length > max ? t.slice(0, max) + "…" : t;
  }

  /* the shape of a value: the key names, and the values of the leaves */
  function zearnShape(v, depth, maxDepth) {
    depth = depth || 0;
    maxDepth = maxDepth || 3;
    if (v == null) return null;
    if (typeof v !== "object") return zearnShort(v);
    if (depth >= maxDepth) return Array.isArray(v) ? ("[" + v.length + " items]") : "{…}";
    if (Array.isArray(v)) {
      return v.slice(0, 4).map(function (x) { return zearnShape(x, depth + 1, maxDepth); });
    }
    var out = {};
    var keys = Object.keys(v);
    for (var i = 0; i < keys.length && i < 60; i++) {
      out[keys[i]] = zearnShape(v[keys[i]], depth + 1, maxDepth);
    }
    return out;
  }

  /* every Vue instance on the page, with its data keys */
  function zearnVueInstances() {
    var out = [];
    var seen = [];
    var push = function (vm, where) {
      if (!vm || out.length > 80) return;
      for (var i = 0; i < seen.length; i++) if (seen[i] === vm) return;
      seen.push(vm);
      var opts = vm.$options || {};
      var name = opts.name || opts._componentTag || opts.tag || (opts.__file || "").split("/").pop();
      var data = vm.$data && typeof vm.$data === "object" ? vm.$data : {};
      var dataKeys = Object.keys(data);
      var props = opts.props ? Object.keys(opts.props) : [];
      var answerish = [];
      var all = dataKeys.concat(props);
      for (var k = 0; k < all.length; k++) {
        var key = all[k];
        if (!ZEARN_ANSWERISH.test(key)) continue;
        var val = data[key];
        if (val === undefined && vm[key] !== undefined) val = vm[key];
        if (val === undefined || val === null) continue;
        answerish.push({ key: key, value: zearnShort(val, 200) });
      }
      out.push({
        where: where,
        name: String(name || "?"),
        dataKeys: dataKeys.slice(0, 80),
        props: props.slice(0, 40),
        answerish: answerish.slice(0, 20)
      });
    };
    try {
      var nodes = document.querySelectorAll("*");
      for (var i = 0; i < nodes.length && out.length <= 80; i++) {
        var v = zearnVue(nodes[i]);
        if (!v) continue;
        push(v, nodes[i].tagName.toLowerCase() + "." + String(nodes[i].className || "").split(" ")[0]);
        /* the children of that instance */
        var kids = v.$children || [];
        for (var c = 0; c < kids.length && out.length <= 80; c++) {
          push(kids[c], "child of " + nodes[i].tagName.toLowerCase());
        }
      }
    } catch (e) {}
    return out;
  }

  /* the DOM of the live task */
  function zearnDomShape() {
    var groups = zearnTaskGroups();
    var out = { groupCount: groups.length, groups: [] };
    for (var i = groups.length > 3 ? groups.length - 3 : 0; i < groups.length; i++) {
      var g = groups[i];
      var attrs = {};
      try {
        for (var a = 0; a < g.attributes.length; a++) {
          attrs[g.attributes[a].name] = zearnShort(g.attributes[a].value, 80);
        }
      } catch (e) {}
      var classes = [];
      try {
        var cs = g.querySelectorAll("*");
        var seen = {};
        for (var c = 0; c < cs.length && c < 400; c++) {
          var cl = String(cs[c].className || "").trim().split(/\s+/).filter(Boolean);
          for (var k = 0; k < cl.length; k++) { if (!seen[cl[k]]) { seen[cl[k]] = true; classes.push(cl[k]); } }
        }
      } catch (e) {}
      var inputs = [];
      try {
        var ins = g.querySelectorAll("input, textarea, select");
        for (var n = 0; n < ins.length && n < 30; n++) {
          var el = ins[n];
          var d = {};
          try {
            for (var b = 0; b < el.attributes.length; b++) {
              var nm = el.attributes[b].name;
              if (/^(type|name|id|placeholder|value|data-|aria-label|role|class)$/.test(nm) || nm.indexOf("data-") === 0) {
                d[nm] = zearnShort(el.attributes[b].value, 80);
              }
            }
          } catch (e) {}
          inputs.push(d);
        }
      } catch (e) {}
      out.groups.push({
        tag: g.tagName.toLowerCase(),
        id: g.id || "",
        classes: String(g.className || ""),
        attrs: attrs,
        childClasses: classes.slice(0, 60),
        inputs: inputs,
        text: zearnShort(zearnPromptText(g), 600)
      });
    }
    return out;
  }

  /* the page's own scripts and requests */
  function zearnScriptsAndNetwork() {
    var scripts = [];
    try {
      var ss = document.querySelectorAll("script");
      for (var i = 0; i < ss.length && scripts.length < 40; i++) {
        var s = ss[i];
        var txt = "";
        try { txt = s.textContent || ""; } catch (e) {}
        if (!txt || txt.length < 40) continue;
        var src = s.getAttribute("src") || "";
        scripts.push({
          src: src.slice(0, 200),
          len: txt.length,
          head: txt.slice(0, 400)
        });
      }
    } catch (e) {}
    var urls = [];
    try {
      var bodies = (typeof DBG !== "undefined" && DBG.bodies) ? DBG.bodies : [];
      for (var b = 0; b < bodies.length && urls.length < 60; b++) urls.push(bodies[b].url);
    } catch (e) {}
    return { scripts: scripts, capturedUrls: urls };
  }

  /* the whole probe — the DOM is shared, but the page's own JavaScript
   * state (gon, the Vue instances, the inline scripts) is not: it lives in
   * the MAIN world, so the bridge is asked for it. */
  function zearnProbe() {
    var dom = null, isolatedVue = null;
    try { dom = zearnDomShape(); } catch (e) {}
    try { isolatedVue = zearnVueInstances(); } catch (e) {}
    var promise = (typeof requestWorldDump === "function") ? requestWorldDump(3500) : Promise.resolve(null);
    return promise.then(function (world) {
      var report = {
        kind: "zearn-probe",
        at: (function () { try { return new Date().toISOString(); } catch (e) { return ""; } })(),
        page: (function () { try { return location.href; } catch (e) { return ""; } })(),
        title: (function () { try { return document.title; } catch (e) { return ""; } })(),
        dom: dom,
        worldAvailable: !!world,
        worldError: world && world.error ? world.error : null,
        vue: world && world.vue ? world.vue : isolatedVue,
        vueIsolated: world && world.vue ? null : isolatedVue,
        gon: null,
        assetLink: null,
        net: zearnScriptsAndNetwork()
      };
      /* the Rails payload */
      var gonRaw = null;
      if (world && world.gon) {
        gonRaw = world.gon;
        var gonObj = safeParse(gonRaw);
        report.gon = gonObj ? zearnShape(gonObj, 0, 4) : String(gonRaw).slice(0, 4000);
        try { report.assetLink = zearnAssetLinkFromGon(gonObj); } catch (e) {}
      }
      if (!report.assetLink) { try { report.assetLink = zearnAssetLink(); } catch (e) {} }
      /* what the harvester makes of everything the page holds */
      var found = { answers: [], sources: [] };
      var harvest = function (text, where) {
        if (!text) return;
        var a = zearnHarvest(text);
        if (!a.length) return;
        found.sources.push({ where: where, count: a.length });
        for (var i = 0; i < a.length; i++) {
          var sig = a[i].kind + "|" + a[i].text;
          var known = false;
          for (var o = 0; o < found.answers.length; o++) if (found.answers[o].kind + "|" + found.answers[o].text === sig) { known = true; break; }
          if (!known) found.answers.push(a[i]);
        }
      };
      harvest(gonRaw, "gon");
      if (world && world.vue) {
        world.vue.forEach(function (v, i) {
          if (v && v.data) harvest(JSON.stringify(v.data), "vue[" + i + "]" + (v.name ? " " + v.name : ""));
        });
      }
      if (world && world.scripts) {
        world.scripts.forEach(function (s, i) { harvest(s.text, "script[" + i + "]"); });
      }
      /* the URLs the page loaded — the candidates for the task payload */
      report.resources = (world && world.resources) ? world.resources.slice(0, 200) : [];
      report.scripts = (world && world.scripts) ? world.scripts.map(function (s) {
        return { src: s.src, len: s.len };
      }) : [];
      report.candidates = zearnPayloadCandidates(world || {}).map(function (c) {
        return { url: c.url, why: c.why };
      });
      try {
        var bodies = (typeof DBG !== "undefined" && DBG.bodies) ? DBG.bodies : [];
        for (var b = 0; b < bodies.length; b++) harvest(bodies[b].text, "body " + bodies[b].url);
      } catch (e) {}
      /* the platform's own payload — the URL the page itself loaded */
      return zearnFetchTaskPayload(world || {}, null).then(function (hit) {
        if (hit) {
          found.sources.push({ where: "payload " + hit.url, count: hit.answers.length });
          for (var h = 0; h < hit.answers.length; h++) {
            var sig2 = hit.answers[h].kind + "|" + hit.answers[h].text;
            var known2 = false;
            for (var o2 = 0; o2 < found.answers.length; o2++) {
              if (found.answers[o2].kind + "|" + found.answers[o2].text === sig2) { known2 = true; break; }
            }
            if (!known2) found.answers.push(hit.answers[h]);
          }
        }
        report.harvest = found;
        return report;
      }).catch(function () {
        report.harvest = found;
        return report;
      });
    }).catch(function (e) {
      return { kind: "zearn-probe", error: String(e && e.message || e), dom: dom };
    });
  }

  /* the asset link out of a parsed gon */
  function zearnAssetLinkFromGon(g) {
    if (!g) return null;
    var posts = g.posts || [];
    for (var i = 0; i < posts.length; i++) {
      var a = posts[i] && posts[i].assets;
      if (a && a.link) {
        try { return new URL(a.link, location.origin).toString(); } catch (e) { return String(a.link); }
      }
    }
    return null;
  }


  /* ======================================================================
   * SOLVER (v0.5) — the local deterministic engine (tier 2)
   * ---------------------------------------------------------------------
   * The platform withholds the correct answer for an unfinished problem
   * instance. This tier computes it locally instead of asking a model:
   *
   *   extract  (prompt / qlines -> raw math)
   *     -> normalize (LaTeX -> plain expression)
   *     -> route (skillcode + prompt -> family engine)
   *     -> solve
   *          primary  : local SymPy server (loopback, CORS *, exact CAS)
   *          fallback : embedded exact rational arithmetic (no deps)
   *     -> format (the platform's own answer schema, from problem.data)
   *     -> verify (compare against the platform's released answer when the
   *                 instance finishes; per-skill trust decides what the
   *                 HUD is allowed to show)
   *
   * Conversion is first-class: a problem may be rewritten into whichever
   * representation the engine solves exactly (e.g. fractions evaluated as
   * numbers and rationalized back), the conversion is remembered per
   * skill, and the result is converted back into the platform's format.
   * The model is never consulted. Nothing leaves the machine.
   *
   * Trust policy (per skill):
   *   bad > 0            -> banned: tier-2 hidden again (one wrong answer
   *                         and the skill loses the engine — honest first)
   *   ok >= 1, bad == 0  -> "solver ✓ n" verified label
   *   ok == 0, bad == 0  -> shown, labelled "local solver" (unverified)
   * ==================================================================== */

  function solverCfg() {
    var v = S.solver || {};
    var d = (typeof SOLVER_DEFAULTS !== "undefined" && SOLVER_DEFAULTS) || {};
    return {
      enabled: v.enabled !== false,
      baseUrl: String(v.baseUrl || d.baseUrl || "http://127.0.0.1:20130").replace(/\/+$/, ""),
      timeoutMs: v.timeoutMs || 6000
    };
  }

  /* ---- identity of a problem instance -----------------------------------
   * The platform re-obfuscates _id on EVERY request — the same problem
   * arrives with a different ciphertext each time, so two fetches of one
   * problem carry two different _ids. unique_string is the stable identity
   * of the problem instance; bind candidates to it and keep _id as the
   * fallback for payloads that carry no unique_string. */
  function solverProblemUid(problem) {
    if (!problem) return null;
    var u = problem.unique_string || problem.uniqueString;
    return u ? String(u) : null;
  }
  function solverCandidateMatches(cand, problem) {
    if (!cand) return false;
    var puid = solverProblemUid(problem);
    if (cand.forUid && puid && String(cand.forUid) === puid) return true;
    var pid = problem && problem._id != null ? String(problem._id) : null;
    if (pid && cand.forId != null && String(cand.forId) === pid) return true;
    return false;
  }

  /* ---- per-skill trust flywheel ----------------------------------------   * v0.7: the records live under a NEW key. The old ones were written by
   * the broken string comparison (the platform's LaTeX answer never matched
   * the engine's plain one), so they are stale verdicts, not evidence —
   * keeping them would keep a correct skill banned. The key change drops
   * them once; the flywheel itself is unchanged. */
  function solverTrust(skillcode) {
    if (!state.casTrust) {
      state.casTrust = lsGet("dlocal_casTrust_v2", {});
      /* drop the stale v0.6 records (wrong comparator) once and for all */
      try { localStorage.removeItem(nsKey("dlocal_casTrust")); } catch (e) {}
    }
    var t = state.casTrust[skillcode || "unknown"] || { ok: 0, bad: 0 };
    var ok = t.ok | 0, bad = t.bad | 0;
    /* two misses ban a skill: one can be a format quirk, two is wrong math */
    return { ok: ok, bad: bad, banned: bad >= 2, verified: ok > 0 && bad === 0 };
  }
  function solverRecord(skillcode, ok) {
    if (!state.casTrust) state.casTrust = lsGet("dlocal_casTrust_v2", {});
    var k = skillcode || "unknown";
    var t = state.casTrust[k] || { ok: 0, bad: 0 };
    if (ok) {
      t.ok = (t.ok | 0) + 1;
      /* an agreement clears one disagreement: the bad point was earned by
       * whatever was wrong then (format quirk, extraction bug), and a
       * verified correct answer proves the pipeline is right NOW */
      if (t.bad > 0) t.bad--;
    } else {
      t.bad = (t.bad | 0) + 1;
    }
    t.last = now();
    state.casTrust[k] = t;
    lsSet("dlocal_casTrust_v2", state.casTrust);
    return t;
  }
  function solverForgetTrust(skillcode) {
    if (skillcode) {
      if (!state.casTrust) state.casTrust = lsGet("dlocal_casTrust_v2", {});
      delete state.casTrust[skillcode];
      lsSet("dlocal_casTrust_v2", state.casTrust);
      log("trust for " + skillcode + " cleared.", "dlocal-ok");
      dbg("info", "solver", "trust cleared for one skill", { skill: skillcode });
      return;
    }
    state.casTrust = {};
    lsSet("dlocal_casTrust_v2", {});
    log("The trust flywheel was reset — every skill starts unverified again.", "dlocal-ok");
    dbg("info", "solver", "trust reset for every skill", {});
  }

  /* ---- remembered conversions (per skill, flywheel for rewrites) ------- */
  function solverRemember(skillcode, how) {
    if (!how) return;
    if (!state.solverConv) state.solverConv = lsGet("dlocal_solverConv", {});
    var k = skillcode || "unknown";
    var t = state.solverConv[k] || { count: 0, ways: {} };
    t.count = (t.count | 0) + 1;
    t.ways[how] = (t.ways[how] || 0) + 1;
    t.last = now();
    state.solverConv[k] = t;
    lsSet("dlocal_solverConv", state.solverConv);
  }
  function solverHints(skillcode) {
    if (!state.solverConv) state.solverConv = lsGet("dlocal_solverConv", {});
    return state.solverConv[skillcode || "unknown"] || null;
  }

  /* ---- extraction: the raw math from the payload ------------------------ */
  function solverInlineMath(p) {
    /* DeltaMath embeds the actual math inline as \( ... \) (sometimes $...$):
     * "Find the sum of \(-5x^{2}+x+9\) and \(-9x^{2}+9x\)." */
    var out = [], m;
    var re = /\\\(([\s\S]*?)\\\)|\$([^$]+)\$/g;
    while ((m = re.exec(p)) !== null) {
      var t = (m[1] != null ? m[1] : m[2]).trim();
      if (t) out.push(t);
    }
    return out;
  }

  /* a \( \begin{cases} a \\ b \end{cases} \) block (or an array env) carries
   * one system — split it into one line per equation */
  function solverExpandCases(lines) {
    var out = [];
    (lines || []).forEach(function (l) {
      var s = String(l);
      if (s.indexOf("\\begin{cases}") !== -1 || s.indexOf("\\begin{array}") !== -1) {
        s = s.replace(/\\begin\{(?:cases|array)\*?\}(?:\{[^{}]*\})?/g, "").replace(/\\end\{(?:cases|array)\*?\}/g, "");
        s.split(/\\\\/).forEach(function (part) {
          part = part.replace(/&/g, "").trim();
          if (part) out.push(part);
        });
      } else {
        out.push(s);
      }
    });
    return out;
  }

  function solverLines(problem) {
    return solverExpandCases(solverLinesRaw(problem));
  }

  /* Pull the math out of an English prompt. The server refuses any
   * expression that still contains a multi-letter word ("prose in
   * expression"), so a prompt-only payload like "Express as a trinomial.
   * (3x + 1)(2x - 1)" has to lose its instruction sentence before it is
   * sent. Prose words are dropped, the remaining chunks are scored by how
   * much mathematics they hold, and the strongest chunk wins. */
  var SOLVER_MATH_WORDS = ["sqrt", "pi", "theta", "phi", "sin", "cos", "tan", "log", "ln", "abs"];
  function solverMathGroups(s) {
    /* split a string into the math-only pieces that sit between the English
     * words: "f(x)=x^2 is shifted 3 units" -> ["f(x)=x^2", "3"] */
    var out = [], last = 0, m;
    var re = /[A-Za-z]{2,}/g;
    while ((m = re.exec(s)) !== null) {
      if (SOLVER_MATH_WORDS.indexOf(m[0].toLowerCase()) >= 0) continue;
      var piece = s.slice(last, m.index);
      if (piece.trim()) out.push(piece.trim());
      last = m.index + m[0].length;
    }
    var tail = s.slice(last);
    if (tail.trim()) out.push(tail.trim());
    return out;
  }
  function solverMathScore(s) {
    if (!s) return -1;
    var score = 0;
    if (/[0-9]/.test(s)) score += 5;
    if (/[+\-*\/^=]/.test(s)) score += 3;
    if (/[()\[\]]/.test(s)) score += 2;
    score += s.replace(/\s/g, "").length;
    if (/[A-Za-z]{2,}/.test(s)) score -= 20;            // prose survived
    return score;
  }
  function solverMathFromProse(p) {
    var text = String(p == null ? "" : p);
    if (!text.trim()) return "";
    var chunks = text.split(/\.\s+|\.$|[;\n]+/);
    var best = "", bestScore = 0;
    for (var i = 0; i < chunks.length; i++) {
      var groups = solverMathGroups(chunks[i]);
      for (var j = 0; j < groups.length; j++) {
        var cand = groups[j].replace(/[?!,;:]+$/, "").trim();
        if (!cand) continue;
        var score = solverMathScore(cand);
        if (score > bestScore) { best = cand; bestScore = score; }
      }
    }
    if (!best) {
      /* nothing survived the prose filter: keep the raw text only when it
       * is already math (no multi-letter word). */
      var raw = text.trim();
      if (!/[A-Za-z]{2,}/.test(raw)) return raw;
      return "";
    }
    return best;
  }

  function solverLinesRaw(problem) {
    return solverLinesRaw2(problem).lines;
  }

  /* v0.7.9: the same extraction, but it also reports WHERE the math came
   * from. The server's prose guard only applies to mined prose: the
   * platform's own qlines and inline LaTeX are math by construction (a
   * multivariable monomial like "4xyz^3" lives there), so the client says
   * so and the server does not mistake it for English. */
  function solverLinesRaw2(problem) {
    var out = [];
    var source = "prompt";
    if (problem && Array.isArray(problem.qlines)) {
      problem.qlines.forEach(function (q) {
        /* equations arrive as split halves: {type:"eq", left:"-2x+3y", right:"-1"} */
        if (q && q.type === "eq") {
          var l = q.left != null ? String(q.left).trim() : "";
          var r = q.right != null ? String(q.right).trim() : "";
          if (l && r) { out.push(l + " = " + r); return; }
          if (l || r) { out.push((l || r)); return; }
          return;
        }
        var ln = q && (q.line != null ? q.line : (q.latex != null ? q.latex : null));
        if (ln == null) return;
        ln = String(ln).trim();
        if (ln) out.push(ln);
      });
      if (out.length) { source = "qlines"; return { lines: out, source: source }; }
    }
    var p = String((problem && problem.prompt) || "").trim();
    if (!p) return { lines: out, source: source };
    /* remainder/factor theorem: the sentence itself is the input (the server
     * extracts f(x)=P and the divisor). Joining inline[0] / inline[1] here
     * only produced "(f(x)=P) / (f(x))". */
    if (/remaindertheorem|factortheorem/.test(String((problem && problem.skillcode) || "").toLowerCase())) {
      return { lines: [], source: "inline" };
    }
    /* inline LaTeX first: the actual terms, joined by what the prose asks
     * for (sum/difference/product/quotient). Mind the direction:
     * "Subtract A from B" and "A less than B" are B - A. Non-commutative
     * joins group each side — an unparenthesized `A - B` would only
     * subtract B's first term. */
    var inline = solverInlineMath(p);
    if (inline.length) {
      var low = p.toLowerCase();
      var joined = null;
      var grp = function (t) { return "(" + t + ")"; };
      if (/best fit|regression|scatter plot/.test(low) && inline.length >= 2) joined = inline.map(grp).join(", ");
      else if (/\bsum\b|\badd\b|how much.*(in all|total|combined)|combined/.test(low) && inline.length >= 2) joined = inline.join(" + ");
      else if (/\bsubtract\b.*\bfrom\b|\bless than\b/.test(low) && inline.length >= 2) joined = grp(inline[1]) + " - " + grp(inline[0]);
      else if (/\bdifference\b|\bsubtract\b|minuend/.test(low) && inline.length >= 2) joined = inline.map(grp).join(" - ");
      else if (/\bdivide\b|\bdivided by\b|quotient of|remainder when/.test(low) && inline.length >= 2) joined = grp(inline[0]) + " / " + grp(inline[1]);
      else if (/\bproduct\b|\bmultiply\b|times the sum/.test(low) && inline.length >= 2) joined = inline.map(grp).join(" * ");
      else if (/\bquotient\b|divided by/.test(low) && inline.length >= 2) joined = inline.map(grp).join(" / ");
      else if (/\bsum\b/.test(low) && inline.length >= 2) joined = inline.join(" + ");
      else if (inline.length === 1) joined = inline[0];
      else joined = inline.join(", ");
      out.push(joined);
      return { lines: out, source: "inline" };
    }
    var tail = p.split(/[:：]/).pop();               // after the last colon
    if (problem && problem.noPromptMath) return { lines: out, source: source };  /* the prompt is prose, not an expression */
    if (tail && tail !== p && /[0-9\\^()=]/.test(tail)) { out.push(tail.trim()); return { lines: out, source: source }; }
    if (p.indexOf("=") !== -1) {                     // "Solve 3x - 4 = 20 for x."
      var i0 = p.search(/[\d\\(]/);
      var seg = i0 >= 0 ? p.slice(i0) : p;
      var m = seg.match(/^[^=]*=\s*[-\d\s.,\/^()]*[0-9)\]]/);
      var eq = (m ? m[0] : seg).replace(/[,;]+\s*$/, "").trim();
      /* the segment can still carry prose ("f(x)=x^2 is shifted 3 units"):
       * take the math-only part instead. */
      if (/[A-Za-z]{2,}/.test(eq)) {
        var eqMath = solverMathFromProse(p);
        if (eqMath) { out.push(eqMath); return { lines: out, source: source }; }
      }
      out.push(eq);
      return { lines: out, source: source };
    }
    /* last resort: the prompt is prose with the math somewhere inside it
     * ("Express as a trinomial. (3x + 1)(2x - 1)"). Strip the English —
     * the server refuses an expression that still carries a word. */
    if (/[0-9\\^()=+\-*\/]/.test(p)) {
      var math = solverMathFromProse(p);
      if (math) { out.push(math); return { lines: out, source: source }; }
    }
    return { lines: out, source: source };
  }

  /* ---- LaTeX -> parseable math ------------------------------------------ */
  function solverBalanced(s, i) {                    // s[i] must be "{"
    if (s[i] !== "{") return -1;
    var depth = 0;
    for (var j = i; j < s.length; j++) {
      if (s[j] === "{") depth++;
      else if (s[j] === "}") { depth--; if (depth === 0) return j; }
    }
    return -1;
  }
  function solverLatexToMath(s) {
    s = String(s == null ? "" : s);
    s = s.replace(/\\(?:left|right)(?![a-zA-Z])\s*/g, "")
         .replace(/\\cdot|\\times/g, "*")
         .replace(/\\div/g, "/")
         .replace(/\\pi\b/g, "pi")
         .replace(/\\theta\b/g, "theta")
         .replace(/\\phi\b/g, "phi")
         .replace(/\\,|\\;|\\!|\\quad|\\qquad|~|\\u00a0| | /g, " ")
         .replace(/\\text\s*\{([^{}]*)\}/g, "$1")
         .replace(/\\mathrm\s*\{([^{}]*)\}/g, "$1")
         .replace(/\\operatorname\s*\{([^{}]*)\}/g, "$1")
         .replace(/\\%|%/g, " percent ")
         .replace(/−/g, "-");                        // unicode minus
    // \frac{a}{b} and \sqrt[n]{a} need balanced-brace passes (inner first)
    var guard = 0;
    while (guard++ < 24) {
      var f = s.search(/\\frac\s*\{/);
      var sq = s.search(/\\sqrt\s*(?:\[[^\]]*\]\s*)?\{/);
      if (f === -1 && sq === -1) break;
      if (f !== -1 && (sq === -1 || f < sq)) {
        var o1 = s.indexOf("{", f), c1 = solverBalanced(s, o1);
        if (c1 === -1) break;
        var o2 = c1 + 1; while (o2 < s.length && s[o2] === " ") o2++;
        var c2 = o2 < s.length && s[o2] === "{" ? solverBalanced(s, o2) : -1;
        if (c2 === -1) break;
        var a = s.slice(o1 + 1, c1), b = s.slice(o2 + 1, c2);
        s = s.slice(0, f) + "((" + a + ")/(" + b + "))" + s.slice(c2 + 1);
        continue;
      }
      var q = sq;
      var br = s.indexOf("{", q);
      if (br === -1) break;
      var arg = solverBalanced(s, br);
      if (arg === -1) break;
      var body = s.slice(br + 1, arg);
      var idxM = s.slice(q, br).match(/\[([^\]]*)\]/);
      var rep = idxM ? ("root(" + body + "," + idxM[1] + ")") : ("sqrt(" + body + ")");
      s = s.slice(0, q) + rep + s.slice(arg + 1);
    }
    s = s.replace(/\^\s*\{([^{}]*)\}/g, "^($1)").replace(/\{([^{}]*)\}/g, "($1)");
    s = s.replace(/\s*([*/^=])\s*/g, "$1");          // tight operators
    s = s.replace(/\(\s+/g, "(").replace(/\s+\)/g, ")");
    return s.replace(/\s+/g, " ").trim();
  }

  /* ---- routing: skillcode/prompt/expr -> engine family ------------------
   * v0.6: skillcode families come FIRST (they are reliable), then prompt
   * heuristics. Anything with graphs or pure interpretation ends in the
   * model tier instead ("graph_guess"). */
  function solverKind(skillcode, promptText, expr) {
    var s = String(skillcode || "").toLowerCase();
    var p = String(promptText || "").toLowerCase().slice(0, 300);
    /* v0.7: every routing decision names the rule that made it — a wrong
     * family is the usual reason for "the solver cannot do this one". */
    var kindHit = function (kind, rule) {
      dbg("debug", "solver", "kind routed", {
        kind: kind, rule: rule,
        skillcode: String(skillcode || ""),
        prompt: p.slice(0, 200),
        expr: String(expr || "").slice(0, 200)
      });
      return kind;
    };
    /* v0.7.4: "which number would have to be added to complete the square"
     * — the skillcode says findMagicNumber, but the question asks for the
     * constant of the completing-the-square step: (b/2a)^2. The prompt
     * wins over the skillcode, otherwise the solver cannot do it and the
     * model has to guess. */
    if (/complete(?:s|d)?\s+the\s+square|completing\s+the\s+square/.test(p) &&
        /which\s+number|what\s+number|number\s+would\s+have\s+to\s+be\s+added|added\s+to/.test(p)) {
      return kindHit("squareconstant", "prompt:squareConstant");
    }
    /* skillcode families */
    if (/completethesquare|completingthesquare|vertexform/.test(s)) return kindHit("completesquare", "skill:completeTheSquare");
    /* function arithmetic: f(x) and g(x) are given, the question asks for
     * (f+g)(x), (f-g)(x), (f*g)(x), (f/g)(x) or (f∘g)(x) */
    if (/functionarithmetic|functionoperations|operationsonfunctions|functioncomposition/.test(s)) return kindHit("funcarithmetic", "skill:functionArithmetic");
    if (/inversefunction|inversefunctions/.test(s)) return kindHit("inversefunc", "skill:inverseFunction");
    if (/growth|decay|findpercent|exponentialfunctionfindpercent/.test(s)) return kindHit("growthdecay", "skill:growthDecay");
    if (/quadvertex|quadraticformula/.test(s)) return kindHit("quadprops", "skill:quadraticFormula");
    /* theorem questions are prose: the dividend and the divisor are both
     * named inside one sentence ("If f(x)=P, what is the remainder when
     * f(x) is divided by x-a?"). Joining the two inline halves as A / B
     * produced "(f(x)=P) / (f(x))" — nonsense. They get their own kinds so
     * the server reads the sentence instead. */
    if (/remaindertheorem/.test(s)) return kindHit("remainder", "skill:remainderTheorem");
    if (/factortheorem/.test(s)) return kindHit("factorcheck", "skill:factorTheorem");
    if (/syntheticdivision|longdivision/.test(s)) return kindHit("division", "skill:division");
    if (/factoringbygrouping|gcf/.test(s)) return kindHit("factor", "skill:factoringByGrouping");
    if (/\bfactor\b/.test(s) && !/factor theorem/.test(s)) return kindHit("factor", "skill:factor");
    if (/binomialtheorem|pascal/.test(s)) return kindHit("binomial", "skill:binomialTheorem");
    if (/endbehavior/.test(s)) return kindHit("endbehavior", "skill:endBehavior");
    if (/translatefuncs|reflectfuncs|dilatefuncs|mixedtransformations|functiontransform|translatedfunction|transformedfunction/.test(s)) return kindHit("transform", "skill:transform");
    if (/linearregression/.test(s)) return kindHit("regression", "skill:linearRegression");
    if (/findmagicnumber/.test(s)) return kindHit("magicnumber", "skill:findMagicNumber");
    /* v0.7.4: the coordinate plane — the question names the point(s) to
     * plot, the engine reads them out of the sentence */
    if (/coordinate[_\s-]?plane|plane[_\s-]?plot/.test(s)) return kindHit("coordinate_plane", "skill:coordinatePlane");
    if (/plot\s+(the\s+)?point|on\s+the\s+coordinate\s+plane|graph\s+the\s+point/.test(p)) {
      return kindHit("coordinate_plane", "prompt:coordinatePlane");
    }
    /* classification families: their prompts also say "system" */
    if (/consistent or inconsistent|classify.*(consistent|inconsistent)/.test(p)) return kindHit("consistency", "prompt:consistency");
    if (/one solution|no solution|infinitely many|how many solutions|number of solutions|classify the system/.test(p)) return kindHit("solution_count", "prompt:solutionCount");
    if (/complex|imaginar|bi form|a\s*\+\s*bi|\bi\b\s*form/.test(s + " " + p)) return kindHit("complex", "complex");
    if (/[0-9)]\s*[+-]\s*[0-9(]*i\b/.test(String(expr || ""))) return kindHit("complex", "expr:complex");
    if (/system of|simultaneous|two equations|systems of/.test(s + " " + p)) return kindHit("system", "system");
    if (/inequal/.test(s + " " + p)) return kindHit("inequality", "inequality");
    /* prompt families */
    if (/complete the square|vertex form/.test(p)) return kindHit("completesquare", "prompt:completeTheSquare");
    if (/axis of symmetry|discriminant|\bvertex of\b|maximum value|minimum value|coefficient of/.test(p)) return kindHit("quadprops", "prompt:quadProps");
    if (/\bdivide\b|\bdivided by\b|remainder when/.test(p)) return kindHit("division", "prompt:division");
    if (/factor (?:completely|out|the)|greatest common factor|\bgcf\b/.test(p)) return kindHit("factor", "prompt:factor");
    if (/pascal|binomial theorem/.test(p)) return kindHit("binomial", "prompt:binomialTheorem");
    if (/end behavior/.test(p)) return kindHit("endbehavior", "prompt:endBehavior");
    if (/(?:shifted|translated|reflected|dilated|stretched|compressed)\b|over the x[- ]axis|over the y[- ]axis/.test(p)) return kindHit("transform", "prompt:transform");
    if (/line of best fit|regression|scatter plot/.test(p)) return kindHit("regression", "prompt:regression");
    if (/quadratic/.test(s)) return kindHit("quadprops", "skill:quadratic");
    if (/parabola|discriminant|vertex/.test(s + " " + p)) return kindHit("quadratic", "quadratic");
    /* exponential growth/decay rate: y = a(b)^x with the dropdown+"%"
     * answer. Must come before "exponent", which would claim the word. */
    if (/growth\s+(?:or|\/|and)\s+decay|exponential\s+(?:growth|decay)|percent(?:age)?\s+rate\s+of\s+(?:increase|decrease)/.test(s + " " + p)) return kindHit("growthdecay", "prompt:growthDecay");
    if (/exponent|power rule|negative exponent|scientific notation|roots? and radicals|radical/.test(s + " " + p)) return kindHit("exponent", "exponent");
    if (/\blog\b|logarith/.test(s + " " + p)) return kindHit("log", "log");
    /* function arithmetic stated in the prompt (the skillcode may be missing
     * or generic): "(f+g)(x)", "(f-g)(x)", "(fg)(x)", "(f/g)(x)",
     * "(f∘g)(x)" or "f(g(x))" */
    if (/\(\s*[fgh]\s*[+\-*/]\s*[fgh]\s*\)\s*\(|\(\s*[fgh]{2}\s*\)\s*\(|\(\s*[fgh]\s*\\?circ\s*[fgh]\s*\)|f\s*\(\s*g\s*\(\s*x\s*\)/.test(p)) return kindHit("funcarithmetic", "prompt:functionArithmetic");
    /* inverse functions: "find f^{-1}(x)" (also the spoken "f to the power
     * of negative 1") */
    if (/[a-z]\s*\^\s*\{\s*-\s*1\s*\}\s*\(\s*x\s*\)|find\s+\w+\s+to\s+the\s+power\s+of\s+negative\s+one/.test(p)) return kindHit("inversefunc", "prompt:inverseFunction");
    if (/polynomial|degree of|binomial|monomial|trinomial|expand/.test(s + " " + p)) return kindHit("polynomial", "polynomial");
    if (/slope|y-intercept|intercept|graph the line|linear|solve for|one-step|two-step|multi-step|equation/.test(s + " " + p)) return kindHit("equation", "equation");
    if (/fractions?|rational expression|arithmetic|integer operations|divide.*whole/.test(s + " " + p)) return kindHit("arithmetic", "arithmetic");
    if (/percent|ratio|proportion|unit rate|markup|discount|decimal operations/.test(s + " " + p)) return kindHit("arithmetic", "arithmetic:percent");
    if (/trig|sine|cosine|tangent|unit circle|radian/.test(s + " " + p)) return kindHit("trigonometry", "trigonometry");
    if (/mean|median|mode|probability|box plot|histogram|quartile|variance|dot plot/.test(s + " " + p)) return kindHit("statistics", "statistics");
    if (/simplif|evaluat|equivalent expression|value of/.test(s + " " + p)) return kindHit("simplify", "simplify");
    return kindHit("auto", "fallback:auto");
  }

  /* ---- format back into the platform's own answer schema ---------------- */

  /* v0.7: the platform releases its answers in LaTeX ("6x^{2}-x-1"), the
   * engine returns plain math ("6x^2-x-1"). Comparing the raw strings made
   * every correct answer look wrong — the trust flywheel then banned the
   * skill and hid it. Normalize the LaTeX wrappers away. */
  function solverNormAns(s) {
    var x = String(s == null ? "" : s).trim().toLowerCase();
    x = x.replace(/\u2212/g, "-").replace(/\s+/g, "");
    x = x.replace(/\\cdot|\\times/g, "*").replace(/\*/g, "");
    x = x.replace(/\\(?:left|right)(?![a-zA-Z])|\\,|\\;/g, "");
    x = x.replace(/\\frac\s*\{([^{}]*)\}\s*\{([^{}]*)\}/g, "$1/$2");   // \frac{3}{4} -> 3/4
    x = x.replace(/√/g, "sqrt");
    x = x.replace(/\\sqrt\s*\{([^{}]*)\}/g, "sqrt($1)");
    x = x.replace(/sqrt\(([^()]*)\)/g, "sqrt$1");                     // sqrt(2) ~ sqrt2
    x = x.replace(/²/g, "^2").replace(/³/g, "^3");
    x = x.replace(/\\text\s*\{[^{}]*\}/g, "");                        // \text{...} annotations
    x = x.replace(/\\mathrm\s*\{([^{}]*)\}/g, "$1");
    x = x.replace(/\^\s*\{([^{}]*)\}/g, "^$1");                        // x^{2} -> x^2
    x = x.replace(/\{([^{}]*)\}/g, "$1");                              // any other group
    x = x.replace(/\\!/g, "");
    x = x.replace(/^\((.*)\)$/, "$1");
    x = x.replace(/^(-?)0+(?=\d)/, "$1");                       // leading zeros
    x = x.replace(/^(-?\d+)\/0+(\d+)$/, "$1/$2");
    if (/^-?0*(\d+)\.0+$/.test(x)) x = x.replace(/\.0+$/, "");
    return x;
  }

  /* the variable of a polynomial string ("6x^2-x-1" -> "x") */
  function solverPolyVar(s) {
    var m = String(s == null ? "" : s).match(/[a-zA-Z]/);
    return m ? m[0] : "x";
  }

  /* A comparison key that treats two answers as equal when they are the
   * same MATH: the same polynomial written with different LaTeX, different
   * spacing or a different term order. Falls back to the normalized
   * string for everything that is not a one-variable polynomial. */
  function solverCanonAnswer(s) {
    var n = solverNormAns(s);
    if (!n) return "";
    try {
      if (/^[+-]?\(?[a-z0-9^.+-]+\)?$/i.test(n) && /[a-z]/i.test(n)) {
        var p = solverParsePoly(n);
        if (p && Object.keys(p).length) return "poly:" + solverPolyToStr(p, solverPolyVar(n));
      }
    } catch (e) {}
    return "str:" + n;
  }

  /* does the computed answer satisfy the platform's released one? */
  function solverAnswerMatches(candText, truthText) {
    var cc = solverCanonAnswer(candText);
    var tc = solverCanonAnswer(truthText);
    if (cc && tc && cc === tc) return true;
    var cn = solverNormAns(candText);
    var tn = solverNormAns(truthText);
    if (cn && tn && (cn === tn || cn.indexOf(tn) !== -1)) return true;
    return false;
  }
  function solverNormChoice(s) {
    var x = String(s == null ? "" : s).replace(/<[^>]*>/g, "").toLowerCase();
    x = x.replace(/^[a-h]\.\s*/, "");                            // "A. 42" -> "42"
    x = x.replace(/[\s\u00a0]+/g, "").replace(/\u2212/g, "-");
    x = x.replace(/^\((.*)\)$/, "$1");
    return x;
  }
  function solverMatchChoice(problem, text) {
    var choices = (typeof deltaChoiceList === "function") ? deltaChoiceList(problem) : [];
    if (!choices.length) return null;
    var t = solverNormChoice(text);
    for (var i = 0; i < choices.length; i++) {
      if (solverNormChoice(choices[i]) === t) return { index: i, text: choices[i] };
    }
    return null;
  }
  /* classification answers ("One Solution" / "No Solution" / "Infinitely
   * Many Solutions" / "Consistent" / "Inconsistent") matched by keyword —
   * the platform's exact choice wording varies a little between templates */
  function solverClassifyChoice(problem, text, kind) {
    var choices = (typeof deltaChoiceList === "function") ? deltaChoiceList(problem) : [];
    if (!choices.length) return null;
    var t = String(text).toLowerCase();
    var key = null;
    if (t.indexOf("infinitely") !== -1) key = "infinit";
    else if (t.indexOf("no solution") !== -1 || t.indexOf("none") !== -1) key = "no solution";
    else if (t.indexOf("one solution") !== -1 || t.indexOf("unique") !== -1) key = "one solution";
    else if (t.indexOf("inconsistent") !== -1) key = "inconsistent";
    else if (t.indexOf("consistent") !== -1) key = "consistent";
    if (!key) return null;
    for (var i = 0; i < choices.length; i++) {
      var c = choices[i].toLowerCase();
      if (key === "consistent" && c.indexOf("consistent") !== -1 && c.indexOf("inconsistent") === -1) return { index: i, text: choices[i] };
      if (key !== "consistent" && c.indexOf(key) !== -1) return { index: i, text: choices[i] };
    }
    return null;
  }
  function solverFormat(problem, value) {
    var s = String(value == null ? "" : value).trim();
    if (!s) return "";
    var d = (problem && problem.data) || {};
    /* word answers ("No Solution", "Infinitely Many Solutions") keep their
     * spaces — the space-stripping below is for math style only */
    if (/^[A-Za-z][A-Za-z ]*[A-Za-z]$/.test(s)) return s;
    /* composite answers like "Growth, 98" keep their spacing: the word is a
     * dropdown choice, not math to squeeze */
    if (/^[A-Za-z][A-Za-z ]*,\s*-?[0-9.]+$/.test(s)) return s;
    s = s.replace(/\u2212/g, "-").replace(/\s+/g, "");           // platform style: no spaces
    if (/^\(([-\d.]+)\/(\d+)\)$/.test(s)) s = s.slice(1, -1);    // "(-3/4)" -> "-3/4"
    if (d.setNotation && s.charAt(0) !== "{") s = "\\{" + s + "\\}";
    return s;
  }

  /* ---- embedded exact arithmetic (works with the server down) ----------- */
  function solverGcd(a, b) { a = a < 0n ? -a : a; b = b < 0n ? -b : b; while (b) { var t = a % b; a = b; b = t; } return a || 1n; }
  function solverRat(n, d) {
    if (d === 0n) throw new Error("div0");
    if (d < 0n) { n = -n; d = -d; }
    var g = solverGcd(n, d);
    return { n: n / g, d: d / g };
  }
  function solverRatAdd(a, b) { return solverRat(a.n * b.d + b.n * a.d, a.d * b.d); }
  function solverRatSub(a, b) { return solverRat(a.n * b.d - b.n * a.d, a.d * b.d); }
  function solverRatMul(a, b) { return solverRat(a.n * b.n, a.d * b.d); }
  function solverRatDiv(a, b) { return solverRat(a.n * b.d, a.d * b.n); }
  function solverRatPow(a, k) {                       // k: integer BigInt
    var neg = k < 0n; if (neg) k = -k;
    var base = a, acc = { n: 1n, d: 1n };
    while (k > 0n) { if (k & 1n) acc = solverRatMul(acc, base); base = solverRatMul(base, base); k >>= 1n; }
    return neg ? solverRat(acc.d, acc.n) : acc;
  }
  function solverRatStr(a) { return a.d === 1n ? String(a.n) : String(a.n) + "/" + String(a.d); }

  function solverEvalRational(expr) {
    /* pure rational arithmetic only: throws on anything else (letters,
     * sqrt, i, commas, ...) so the caller can fall back to the polynomial
     * expander and then to the server. */
    var s = String(expr == null ? "" : expr);
    var toks = [], i = 0;
    while (i < s.length) {
      var c = s[i];
      if (/\s/.test(c)) { i++; continue; }
      var m = s.slice(i).match(/^(?:\d+\.\d+|\d+)/);
      if (m) {
        var num = m[0];
        if (num.indexOf(".") !== -1) {
          var parts = num.split(".");
          var frac = solverRat(BigInt(parts[0] + parts[1]), 10n ** BigInt(parts[1].length));
          toks.push({ t: "r", v: frac });
        } else toks.push({ t: "r", v: { n: BigInt(num), d: 1n } });
        i += num.length;
        continue;
      }
      if ("+-*/^()".indexOf(c) !== -1) { toks.push({ t: c }); i++; continue; }
      throw new Error("unsupported token");            // letters, sqrt, i, comma... -> server
    }
    if (!toks.length) throw new Error("empty");
    var p = 0;
    function peek() { return toks[p]; }
    function eat(t) { if (toks[p] && toks[p].t === t) { p++; return true; } return false; }
    function parseExpr() {
      var v = parseTerm();
      for (;;) {
        if (eat("+")) v = solverRatAdd(v, parseTerm());
        else if (eat("-")) v = solverRatSub(v, parseTerm());
        else return v;
      }
    }
    function parseTerm() {
      var v = parseUnary();
      for (;;) {
        if (eat("*")) v = solverRatMul(v, parseUnary());
        else if (eat("/")) v = solverRatDiv(v, parseUnary());
        else return v;
      }
    }
    function parseUnary() {
      if (eat("-")) return solverRatMul({ n: -1n, d: 1n }, parseUnary());
      if (eat("+")) return parseUnary();
      return parsePow();
    }
    function parsePow() {
      var base = parsePrimary();
      if (eat("^")) {
        var e = parseUnary();                        // right-assoc; allows 2^-1
        if (e.d !== 1n) throw new Error("non-integer exponent");
        base = solverRatPow(base, e.n);
      }
      return base;
    }
    function parsePrimary() {
      var t = peek();
      if (!t) throw new Error("eof");
      if (t.t === "r") { p++; return t.v; }
      if (t.t === "(") { p++; var v = parseExpr(); if (!eat(")")) throw new Error("paren"); return v; }
      throw new Error("token");
    }
    var val = parseExpr();
    if (p !== toks.length) throw new Error("trailing");
    return solverRatStr(val);
  }

  function solverEvalLocal(expr) {
    try {
      var r = solverEvalRational(expr);
      if (r != null) return r;
    } catch (e) {
      /* not pure rational arithmetic */
    }
    /* letters in the expression -> try polynomial expansion (e.g. (3x+1)(2x-1)) */
    var expanded = solverExpandPoly(expr);
    if (expanded != null) return expanded;
    return null;
  }

  /* ---- embedded polynomial expansion (no SymPy server needed) ------------
   * Handles (ax+b)(cx+d) style binomial multiplication and general
   * parenthesized polynomial products with a single variable. */
  function solverPolyTerm(coef, power) { return { c: coef, p: power | 0 }; }
  function solverPolyAdd(a, b) {
    var out = {};
    [a, b].forEach(function (poly) {
      Object.keys(poly).forEach(function (pow) { out[pow] = (out[pow] || 0) + poly[pow]; });
    });
    Object.keys(out).forEach(function (pow) { if (out[pow] === 0) delete out[pow]; });
    return out;
  }
  function solverPolyMul(a, b) {
    var out = {};
    Object.keys(a).forEach(function (pa) {
      Object.keys(b).forEach(function (pb) {
        var pow = String(+pa + +pb);
        out[pow] = (out[pow] || 0) + a[pa] * b[pb];
        if (out[pow] === 0) delete out[pow];
      });
    });
    return out;
  }
  function solverParsePolyFactor(s) {
    /* s is like "3x+1", "2x-1", "x^2", "5", "-x" -> returns {power: coef} map */
    var poly = {};
    var rest = String(s == null ? "" : s).trim();
    if (!rest) return null;
    var sign = 1;
    if (rest.charAt(0) === "-") { sign = -1; rest = rest.slice(1).trim(); }
    else if (rest.charAt(0) === "+") { rest = rest.slice(1).trim(); }
    if (!rest) return null;
    var m = rest.match(/^(\d*\.?\d*)\s*\*?\s*([a-z])(?:\s*\^\s*(\d+))?\s*$/);
    if (m) {
      var c = m[1] === "" ? 1 : parseFloat(m[1]);
      var pow = m[3] != null ? +m[3] : 1;
      poly[pow] = sign * c;
      return poly;
    }
    m = rest.match(/^(\d+\.?\d*)\s*$/);
    if (m) {
      poly[0] = sign * parseFloat(m[1]);
      return poly;
    }
    return null;
  }
  function solverSplitPolyTerms(s) {
    /* split "3x+1" or "2x-1" into ["3x", "+1"] or ["2x", "-1"] */
    var parts = [], buf = "", i = 0;
    var s2 = String(s == null ? "" : s);
    if (s2.charAt(0) === "-") { buf = "-"; i = 1; }
    else if (s2.charAt(0) === "+") { buf = "+"; i = 1; }
    for (; i < s2.length; i++) {
      var c = s2[i];
      if (c === "+" || c === "-") {
        if (buf) parts.push(buf);
        buf = c;
      } else { buf += c; }
    }
    if (buf) parts.push(buf);
    return parts;
  }
  function solverParsePoly(s) {
    /* parse a full polynomial like "3x+1" or "2x-1" into {power: coef};
     * null when ANY term is unparseable — a silently dropped term would
     * fabricate a wrong polynomial. */
    var poly = {};
    var terms = solverSplitPolyTerms(s);
    if (!terms.length) return null;
    for (var i = 0; i < terms.length; i++) {
      var pt = solverParsePolyFactor(terms[i]);
      if (!pt) return null;
      Object.keys(pt).forEach(function (pow) { poly[pow] = (poly[pow] || 0) + pt[pow]; });
    }
    return poly;
  }
  function solverPolyToStr(poly, varName) {
    var powers = Object.keys(poly).map(Number).sort(function (a, b) { return b - a; });
    if (!powers.length) return "0";
    var parts = powers.map(function (pow) {
      var c = poly[String(pow)];
      if (c === 0) return "";
      var absC = Math.abs(c);
      var term;
      if (pow === 0) term = String(absC);
      else if (pow === 1) term = absC === 1 ? varName : absC + varName;
      else term = absC === 1 ? varName + "^" + pow : absC + varName + "^" + pow;
      if (c < 0) return "-" + term;
      return "+" + term;
    }).join("");
    if (parts[0] === "+") parts = parts.slice(1);
    return parts || "0";
  }
  function solverExpandPoly(s) {
    /* s like "(3x+1)(2x-1)" -> "6x^2-x-1" */
    var str = String(s == null ? "" : s).trim();
    var m = str.match(/^([-+]?)\s*\(\s*([^()]+?)\s*\)\s*\(\s*([^()]+?)\s*\)$/);
    if (!m) return null;
    var sign = m[1] === "-" ? -1 : 1;
    var letters = (m[2] + m[3]).match(/[a-zA-Z]/g) || [];
    if (!letters.length) return null;
    var varName = letters[0];
    if (varName.toLowerCase() === "i") return null;     // complex numbers need the server
    for (var i = 0; i < letters.length; i++) {
      if (letters[i] !== varName) return null;          // two different variables
    }
    var p1 = solverParsePoly(m[2]);
    var p2 = solverParsePoly(m[3]);
    if (!p1 || !p2) return null;
    var prod = solverPolyMul(p1, p2);
    if (sign < 0) Object.keys(prod).forEach(function (k) { prod[k] = -prod[k]; });
    return solverPolyToStr(prod, varName);
  }

  /* ---- the local SymPy server (loopback, exact) --------------------------
   * v0.7.12: ALL loopback traffic goes through the extension relay.
   *
   * A page-origin -> 127.0.0.1 fetch is exactly what Chrome's Private/Local
   * Network Access rules watch (a public origin asking a private network);
   * under strict enforcement the preflight FAILS, which logs an error in the
   * page's console before the request is dropped — a per-question signature
   * and a per-question delay. The background worker holds the 127.0.0.1 host
   * permission and owns the allowlist, the timeout, the two lanes and the
   * breaker, so the page never makes that request and never sees a socket.
   *
   * The direct fetch survives ONLY for contexts with no extension runtime at
   * all (the JSDOM test suite, a dev copy opened as a plain page). Inside an
   * extension a dead relay is an ERROR, not a reason to try the network from
   * the page: silently leaking the request to page origin would defeat the
   * whole point of the relay.
   */
  function solverRelayAvailable() {
    return !!(typeof chrome !== "undefined" && chrome && chrome.runtime &&
              typeof chrome.runtime.sendMessage === "function");
  }

  function solverTransportError(code, message, extra) {
    var e = new Error(message || code);
    e.code = code;
    if (extra) {
      for (var k in extra) {
        if (Object.prototype.hasOwnProperty.call(extra, k) && extra[k] !== undefined) e[k] = extra[k];
      }
    }
    return e;
  }

  function solverMetric(name, ms, extra) {
    if (typeof dbgMetric === "function") dbgMetric(name, ms, extra);
  }

  /* one message to the extension; a local backstop timer only stops US
   * waiting (the relay owns the real timeout and aborts its own fetch) */
  function solverRelaySend(msg, waitMs) {
    return new Promise(function (resolve, reject) {
      var settled = false;
      var timer = setTimeout(function () {
        if (settled) return;
        settled = true;
        reject(solverTransportError("timeout", "the extension relay did not answer in " + waitMs + " ms"));
      }, waitMs);
      var finish = function (fn, arg) {
        if (settled) return;
        settled = true;
        clearTimeout(timer);
        fn(arg);
      };
      try {
        chrome.runtime.sendMessage(msg, function (resp) {
          var lastErr = null;
          try { lastErr = (chrome.runtime && chrome.runtime.lastError) || null; } catch (e) { lastErr = null; }
          if (lastErr) {
            finish(reject, solverTransportError("no_response", String((lastErr && lastErr.message) || lastErr)));
            return;
          }
          if (!resp) {
            finish(reject, solverTransportError("no_response", "the relay returned nothing"));
            return;
          }
          finish(resolve, resp);
        });
      } catch (e) {
        finish(reject, solverTransportError("no_response", String((e && e.message) || e)));
      }
    });
  }

  /* the relay's answer -> the JSON the solver expects, or a typed error.
   * Exact code/URL/status/timing stay in the ring buffer; the caller only
   * ever shows a general state. */
  function solverRelayResult(resp, url) {
    if (resp && resp.ok) {
      var j = safeParse(resp.body);
      if (!j) {
        solverMetric("relay_bad_body", 0, { url: String(url), status: resp.status });
        throw solverTransportError("bad_response", "the local solver did not answer with JSON", {
          url: String(url), status: resp.status
        });
      }
      solverMetric("relay", resp.ms || 0, { qms: resp.qms || 0, lane: resp.lane || "solve", url: String(url) });
      /* v0.7.12: the answer cache is relay-side; the worker tells us whether
       * this one was served from it, and we only keep the counters */
      if (resp.cached != null) {
        solverMetric(resp.cached ? "cache_hit" : "cache_miss", 0, { lane: resp.lane || "solve" });
        try { state.solverCacheSize = resp.cacheSize || 0; } catch (e) {}
        j.__fromCache = !!resp.cached;
      }
      return j;
    }
    var e2 = (resp && resp.body) ? safeParse(resp.body) : null;
    var code = (resp && resp.code) || "refused";
    var msg = (e2 && e2.error) || (resp && resp.error) || ("HTTP " + ((resp && resp.status) || 0));
    solverMetric("relay_error", (resp && resp.ms) || 0, {
      code: code, url: String(url), status: (resp && resp.status) || 0,
      retryInMs: resp && resp.retryInMs
    });
    throw solverTransportError(code, String(msg), {
      url: String(url),
      status: (resp && resp.status) || 0,
      ms: (resp && resp.ms) || 0,
      retryInMs: resp && resp.retryInMs
    });
  }

  /* the brain lane lives in an offscreen document (see extension/offscreen.js):
   * a model answer can outlive the service worker, so the content script
   * messages that document directly once the worker has created it. */
  var solverBrainLane = { readyAt: 0, failedAt: 0, reason: null };

  function solverEnsureBrainLane() {
    if (solverBrainLane.readyAt && (now() - solverBrainLane.readyAt) < 600000) {
      return Promise.resolve(true);
    }
    if (solverBrainLane.failedAt && (now() - solverBrainLane.failedAt) < 30000) {
      return Promise.resolve(false);
    }
    return solverRelaySend({ type: "dlocal-lane", lane: "brain" }, 5000).then(function (r) {
      if (r && r.ok) {
        solverBrainLane.readyAt = now();
        solverBrainLane.failedAt = 0;
        return true;
      }
      solverBrainLane.failedAt = now();
      solverBrainLane.reason = (r && r.reason) || "offscreen unavailable";
      dbg("warn", "solver", "the brain lane could not start; the solve lane will carry it", {
        reason: solverBrainLane.reason
      });
      return false;
    }, function (e) {
      solverBrainLane.failedAt = now();
      solverBrainLane.reason = String((e && e.message) || e);
      return false;
    });
  }

  function solverRelayRequest(url, plainOpts, timeoutMs, lane) {
    var brain = lane === "brain";
    var budget = Number(timeoutMs) || 6000;
    var pre = brain ? solverEnsureBrainLane() : Promise.resolve(false);
    return pre.then(function (offscreenReady) {
      var msg = {
        type: (brain && offscreenReady) ? "dlocal-brain" : "dlocal-fetch",
        lane: lane || "solve",
        url: url,
        options: plainOpts,
        timeoutMs: budget
      };
      dbg("debug", "solver", "transport: extension relay", {
        url: String(url), lane: msg.lane, via: msg.type, timeoutMs: budget
      });
      return solverRelaySend(msg, budget + 2000).catch(function (e) {
        /* the offscreen document went away between the handshake and the
         * request (it idle-closes itself). Re-create it, try once more: a
         * second failure is real and belongs to the caller. */
        if (!(brain && offscreenReady && e && e.code === "no_response")) throw e;
        dbg("warn", "solver", "the brain lane vanished mid-request; re-creating it", {
          url: String(url), error: String((e && e.message) || e)
        });
        solverBrainLane.readyAt = 0;
        return solverEnsureBrainLane().then(function (ok) {
          if (!ok) throw e;
          msg.type = "dlocal-brain";
          return solverRelaySend(msg, budget + 2000);
        });
      });
    }).then(function (resp) {
      return solverRelayResult(resp, url);
    });
  }

  /* test/dev only: no extension runtime in this context */
  function solverDirectRequest(url, plainOpts, timeoutMs) {
    var opts = mergeSolver(plainOpts || {}, {});
    var budget = Number(timeoutMs) || 6000;
    var sig = { signal: undefined, cancel: function () {} };
    if (typeof AbortSignal !== "undefined" && typeof AbortSignal.timeout === "function") {
      sig = { signal: AbortSignal.timeout(budget), cancel: function () {} };
    } else if (typeof AbortController !== "undefined") {
      var ctl = new AbortController();
      var t = setTimeout(function () { try { ctl.abort(); } catch (e) {} }, budget);
      sig = { signal: ctl.signal, cancel: function () { clearTimeout(t); } };
    }
    if (sig.signal) opts.signal = sig.signal;
    dbg("debug", "solver", "transport: direct fetch (no extension runtime here)", {
      url: String(url), method: opts.method || "GET"
    });
    return fetch(url, opts).then(function (r) {
      return r.text().then(function (body) {
        if (!r.ok) {
          var e2 = safeParse(body);
          throw solverTransportError(r.status >= 500 ? "http_5xx" : "http_4xx",
            String((e2 && e2.error) || ("HTTP " + r.status)), { url: String(url), status: r.status });
        }
        var j = safeParse(body);
        if (!j) throw solverTransportError("bad_response", "the local solver did not answer with JSON",
          { url: String(url), status: r.status });
        return j;
      });
    }, function (e) {
      var name = String((e && e.name) || "");
      var msg = String((e && e.message) || e);
      var code = (name === "TimeoutError" || name === "AbortError" ||
                  /timed out|aborted/i.test(msg)) ? "timeout" : "refused";
      throw solverTransportError(code, msg, { url: String(url) });
    }).then(function (j) {
      sig.cancel();
      return j;
    }, function (e) {
      sig.cancel();
      throw e;
    });
  }

  function solverTransport(url, plainOpts, timeoutMs, lane) {
    var t0 = now();
    if (!lane) lane = String(url).indexOf("/proxy/ollama") !== -1 ? "brain" : "solve";
    if (!solverRelayAvailable()) {
      return solverDirectRequest(url, plainOpts, timeoutMs);
    }
    return solverRelayRequest(url, plainOpts, timeoutMs, lane).then(function (j) {
      if (solverRelayAvailable()) solverBrainLane.failedAt = 0;
      return j;
    }, function (e) {
      dbg("warn", "solver", "transport failed", {
        url: String(url), lane: lane, code: (e && e.code) || null,
        error: String((e && e.message) || e), ms: now() - t0
      });
      throw e;
    });
  }

  /* opaque body for the brain's non-ollama providers (omniroute on 20128,
   * ollama on 11434): the same relay, the same allowlist, no page fetch. */
  function solverRelayRaw(url, plainOpts, timeoutMs, lane) {
    if (!solverRelayAvailable()) {
      return solverDirectRequest(url, plainOpts, timeoutMs).then(function (j) {
        return { ok: true, status: 200, json: j };
      });
    }
    return solverRelayRequest(url, plainOpts, timeoutMs, lane || "brain").then(function (j) {
      return { ok: true, status: 200, json: j };
    });
  }


  /* ---- answer cache (v0.7.12) -------------------------------------------
   * The cache itself lives in the BACKGROUND WORKER (one cache for every
   * tab and frame, inside the privileged scope): the relay keys a /solve
   * POST on (expr, kind, mathFrom, format flags, skillcode, ansType,
   * choices) — everything that can change the answer — and answers a repeat
   * without touching the sidecar. The client keeps only the counters and
   * the last known size, read back from each relay answer.
   *
   * This is NOT solverRemember(): that memoizes a CONVERSION (a rewrite that
   * worked for a skill) and is a flywheel across sessions. This is a bounded,
   * version-tagged answer cache, so a bundle upgrade never serves an answer
   * an older engine produced.
   *
   * Trade-off, stated honestly: the worker is ephemeral (Chrome reclaims it
   * after ~30 s idle), so the cache is warmer while a worksheet is running
   * and cold after a pause. The sidecar is 3.6 ms median, so a cold cache
   * costs one loopback call, not a user-visible wait.
   */
  var SOLVER_CACHE_VERSION = "v1";
  var SOLVER_CACHE_MAX = 200;

  function solverCacheClear() {
    if (!solverRelayAvailable()) {
      dbg("info", "solver", "the answer cache is relay-side; nothing to clear here", {});
      return Promise.resolve(0);
    }
    return solverRelaySend({ type: "dlocal-cache-clear" }, 3000).then(function (r) {
      var n = (r && r.cleared) || 0;
      dbg("info", "solver", "the worker's answer cache was cleared", { entries: n });
      return n;
    }, function () { return 0; });
  }

  function solverCacheStats() {
    return {
      source: solverRelayAvailable() ? "relay" : "direct",
      size: (state && state.solverCacheSize) || 0,
      max: SOLVER_CACHE_MAX,
      version: SOLVER_CACHE_VERSION
    };
  }

  /* one object for the HUD, the console and the tests: what the transport
   * has cost so far and what it is doing right now. Counters only — never
   * the expression or the answer. */
  function solverStats() {
    return {
      version: (typeof CFG !== "undefined" && CFG && CFG.version) || "",
      cache: solverCacheStats(),
      probe: state.solverProbe || null,
      brainLane: {
        ready: !!solverBrainLane.readyAt && !solverBrainLane.failedAt,
        reason: solverBrainLane.reason || null
      },
      metrics: (typeof dbgMetricSummary === "function") ? dbgMetricSummary() : null
    };
  }

  function solverAsk(problem, kind, expr, lines, mathFrom) {
    var cfg = solverCfg();
    var skillcode = (problem && problem.skillcode) || "";
    var d = (problem && problem.data) || {};
    var payload = {
      expr: expr,
      kind: kind,
      /* v0.7.9: where the math came from — "qlines"/"inline" is the
       * platform's own structured math and must not trip the prose guard
       * (multivariable monomials live there); "prompt" is mined prose. */
      mathFrom: mathFrom || "prompt",
      skillcode: skillcode,
      prompt: String((problem && problem.prompt) || "").slice(0, 500),
      /* multiple-choice options: the factor-theorem engine tests each one
       * and returns the exact option text, which the client then maps back
       * to its index */
      choices: (typeof deltaChoiceList === "function") ? deltaChoiceList(problem).slice(0, 12) : [],
      lines: (lines || []).slice(0, 8),
      hints: solverHints(skillcode),
      ansType: problem && problem.ansType,
      format: {
        rationalDenominator: !!d.rationalDenominator,
        setNotation: !!d.setNotation,
        leftLatex: d.leftLatex || "",
        rightLatex: d.rightLatex || "",
        mode: d.mode || ""
      }
    };
    var body = JSON.stringify(payload);

    var send = function () {
      dbg("info", "solver", "asking the local solver server", {
        url: cfg.baseUrl + "/solve",
        body: payload
      });
      return solverTransport(cfg.baseUrl + "/solve", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: body
      }, cfg.timeoutMs, "solve");
    };
    /* A 4xx/5xx from the loopback server is worth one more try: the browser
     * pools connections, so a socket the server closed (or a request the
     * browser aborted) can surface as a bogus status on the next call. A
     * refused/timeout/circuit_open is NOT retried — the breaker already
     * decided, and a retry would only double the user's wait. */
    return send().catch(function (err) {
      var code = String((err && err.code) || "");
      if (code !== "http_4xx" && code !== "http_5xx") throw err;
      dbg("warn", "solver", "retrying after an HTTP error status", {
        code: code, status: (err && err.status) || 0
      });
      return new Promise(function (res) { setTimeout(res, 300); }).then(send);
    }).then(function (j) {
      if (!j || j.ok !== true || j.answer == null || j.answer === "") {
        throw new Error((j && j.error) || "no answer");
      }
      dbg("info", "solver", "the solver server answered", {
        answer: j.answer, display: j.display, engine: j.engine, converted: j.converted || null,
        cached: !!j.__fromCache
      });
      return j;
    });
  }

  /* ---- main entry: solve the captured problem (tier 2) ------------------- */
  function solverMaybe(problem, opts) {
    opts = opts || {};
    try {
      if (!problem || typeof problem !== "object") {
        dbg("debug", "solver", "skipped: no problem object", { forced: !!opts.force });
        return;
      }
      if (!solverCfg().enabled && !opts.force) {
        dbg("info", "solver", "skipped: the solver is disabled in the settings", {});
        return;
      }
      /* tier 1 wins: the payload already carries the released answer */
      if (!opts.force) {
        if (Array.isArray(problem.answers) && problem.answers.length) {
          dbg("debug", "solver", "skipped: the payload already carries the platform's answer", {
            answers: problem.answers.length
          });
          return;
        }
        if (problem.log_data && problem.log_data.ans != null && problem.log_data.correct === 1) {
          dbg("debug", "solver", "skipped: log_data says the student already solved it", {});
          return;
        }
      }
      var id = problem._id != null ? String(problem._id) : null;
      var puid = solverProblemUid(problem);
      if (!id) {
        /* v0.7: this used to be a SILENT return — the classic reason for
         * "no local truth yet" on a payload that carries unique_string
         * but no _id. */
        dbg("warn", "solver", "skipped: the payload has no _id to key on", {
          hasUniqueString: !!problem.unique_string,
          keys: (function () { try { return Object.keys(problem); } catch (e) { return null; } })(),
          shape: dbgProblemShape(problem)
        });
        return;
      }
      var dm = state.dm || (state.dm = {});
      if (state.solverInflight === id && !opts.retry) {
        dbg("debug", "solver", "skipped: a solve for this problem is already in flight", { id: id });
        return;
      }
      /* only skip if we already have a working answer for this problem */
      if (dm.solver && dm.solver.answer && !opts.retry &&
          (dm.solver.forId === id || (puid && dm.solver.forUid === puid))) {
        dbg("debug", "solver", "skipped: an answer for this problem is already known", {
          id: id, answer: dm.solver.answer
        });
        return;
      }
      if (dm.last && String(dm.last.problemId) === id && dm.last.answers && dm.last.answers.length && !opts.retry) {
        dbg("debug", "solver", "skipped: the platform's own truth for this problem is already known", { id: id });
        return;
      }

      var skillcode = problem.skillcode || "";
      var rawInfo = solverLinesRaw2(problem);          // v0.7.9: lines + their source
      var lines = solverExpandCases(rawInfo.lines);
      var mathFrom = rawInfo.source;
      dbg("info", "solver", "solve started", {
        id: id, skillcode: skillcode, ansType: problem.ansType,
        prompt: String(problem.prompt || "").slice(0, 300),
        rawLines: rawInfo.lines,
        lines: lines,
        mathFrom: mathFrom,
        shape: dbgProblemShape(problem)
      });
      var kind = solverKind(skillcode, problem.prompt, lines.join(" "));
      var expr = lines.map(solverLatexToMath).join(
        kind === "system" || kind === "solution_count" || kind === "consistency" ? ", " : " ");
      dbg("info", "solver", "solve prepared", {
        id: id, kind: kind, skillcode: skillcode,
        expr: expr, lines: lines, ansType: problem.ansType
      });

      /* tier 3 first for graph problems: the exact solver can never see
       * an SVG plot, so don't waste a round trip — the model guesses and
       * the flywheel judges it, exactly as authorized. */
      if (modelGraphGuess(problem)) {
        dbg("info", "solver", "graph problem: handed to the model tier instead", { id: id, kind: kind });
        modelMaybe(problem, "graph_guess", lines, "graph-based problem");
        return;
      }

      /* number-word problems are prose by design: the engine wants the
       * sentence itself, and the server's prose guard knows to expect it.
       * The same holds for the coordinate plane: the point(s) sit in the
       * sentence, and the sentence may name more than one of them. */
      /* prose-by-design families: the sentence IS the input */
      if (kind === "magicnumber" || kind === "coordinate_plane" ||
          kind === "remainder" || kind === "factorcheck") {
        expr = String(problem.prompt || "");
      }

      var base = { forId: id, forUid: puid, skillcode: skillcode, ansType: problem.ansType, kind: kind, at: now(), err: null, converted: null };
      if (!expr) {
        dm.solver = { forId: id, forUid: puid, answer: null, display: null, err: "no math found in payload", skillcode: skillcode, at: now() };
        dbg("warn", "solver", "no math found in the payload", {
          id: id, kind: kind, skillcode: skillcode,
          prompt: String(problem.prompt || "").slice(0, 300),
          rawLines: solverLinesRaw(problem),
          qlines: (problem.qlines || []).map(function (q) { return q && (q.line || q.latex || q.html || JSON.stringify(q)); })
        });
        /* nothing exact to compute — interpretation/word problem territory:
         * the model tier takes it (if the brain is configured at all) */
        modelMaybe(problem, kind, lines, "no math found");
        return;
      }

      /* (a) embedded exact arithmetic — instant, independent of the server */
      var local = solverEvalLocal(expr);
      dbg("debug", "solver", "embedded engine result", {
        id: id, expr: expr, result: local,
        engine: local === null ? null : "exact-rational (embedded)"
      });
      if (local !== null) {
        dm.solver = mergeSolver(base, { answer: local, display: local, source: "local", engine: "exact-rational (embedded)" });
        if (typeof renderHud === "function") renderHud();
        if (state.live && state.live.wantMiss) refineWrongAnswer();
      }

      /* (b) the local SymPy server — complex, equations, radicals, conversions.
       * v0.7.9: if the routed family cannot do the problem, one retry with the
       * generic engine ("auto") before giving up to the model tier — the
       * server itself also falls back internally, this is the second net. */
      state.solverInflight = id;
      var ask = function (k) { return solverAsk(problem, k, expr, lines, mathFrom); };
      ask(kind).catch(function (err) {
        if (kind === "auto" || !expr) throw err;
        dbg("info", "solver", "the routed engine failed — retrying with the generic engine", {
          id: id, kind: kind, error: String((err && err.message) || err)
        });
        return ask("auto");
      }).then(function (j) {
        if (state.solverInflight === id) state.solverInflight = null;
        /* the user may have moved on — compare the STABLE identity
         * (unique_string) first: _id is re-obfuscated per request, so two
         * fetches of one problem legitimately carry different _ids */
        var openProb = dm.problem;
        var openId = (openProb && openProb._id != null) ? String(openProb._id) : null;
        var openUid = solverProblemUid(openProb);
        var sameProblem = (openUid && puid) ? (openUid === puid) : (openId === id);
        if (!sameProblem) {
          dbg("info", "solver", "late answer discarded (the user moved on)", {
            solvedId: id, openId: openId, solvedUid: puid, openUid: openUid, answer: j && j.answer
          });
          return;            // late answer for a problem the user left
        }
        var cand = mergeSolver(base, {
          answer: String(j.answer),
          display: String(j.display != null ? j.display : j.answer),
          source: "server",
          engine: j.engine || "sympy",
          converted: j.converted || null,
          hint: j.hint || null,
          steps: Array.isArray(j.steps) ? j.steps.slice(0, 8) : null
        });
        cand.display = solverFormat(problem, cand.display);
        dbg("info", "solver", "server answer accepted", {
          id: id, kind: kind, answer: cand.answer, display: cand.display,
          engine: cand.engine, converted: cand.converted
        });
        if (cand.ansType === 2 || cand.ansType === "2") {
          var mc = solverMatchChoice(problem, cand.display);
          if (!mc && (kind === "solution_count" || kind === "consistency")) {
            mc = solverClassifyChoice(problem, cand.answer, kind);
          }
          if (mc) { cand.choiceIndex = mc.index; cand.display = mc.text; }
          dbg("debug", "solver", "choice mapping", {
            id: id, display: cand.display, choiceIndex: cand.choiceIndex === undefined ? null : cand.choiceIndex
          });
        }
        dm.solver = cand;
        if (cand.converted) solverRemember(skillcode, cand.converted);
        /* the platform may release its truth while we were computing (fetch
         * raced us): face the oracle now instead of never */
        if (dm.last && String(dm.last.problemId) === id && dm.last.answers && dm.last.answers.length) {
          try { solverVerify(dm.last); } catch (e) {}
        }
        if (typeof renderHud === "function") renderHud();
        if (state.live && state.live.wantMiss) refineWrongAnswer();
        log("solver: " + cand.display + " (" + cand.engine + (cand.converted ? " · " + cand.converted : "") + ")", "dlocal-ok");
      }).catch(function (e) {
        if (state.solverInflight === id) state.solverInflight = null;
        if (dm.solver && dm.solver.forId === id && dm.solver.answer) return;   // embedded fallback already shows
        var openProb = dm.problem;
        var openId = (openProb && openProb._id != null) ? String(openProb._id) : null;
        var openUid = solverProblemUid(openProb);
        var sameProblem = (openUid && puid) ? (openUid === puid) : (openId === id);
        if (!sameProblem) {
          dbg("info", "solver", "stale failure discarded (the user moved on)", { solvedId: id, openId: openId });
          return;            // stale failure for a problem the user left
        }
        var why = String((e && e.message) || e);
        dm.solver = mergeSolver(base, { answer: null, display: null, err: why });
        /* only a CONNECTION-level failure says "the solver is down". An
         * unsupported expression is not a health signal. */
        var code = String((e && e.code) || "");
        if (code === "refused" || code === "timeout" || code === "circuit_open" || code === "no_response") {
          state.solverProbe = { ok: false, code: code, error: why, at: now() };
        }
        dbg("warn", "solver", "the server could not do this one", {
          id: id, kind: kind, skillcode: skillcode, expr: expr, error: why
        });
        /* the exact engine cannot do this one (unsupported family / parse
         * failure / prose) — the model tier takes it as a last resort */
        modelMaybe(problem, kind, lines, why);
        if (typeof renderHud === "function") renderHud();
        log("solver cannot do this one (" + why + ") — the model tier takes it", "dlocal-warn");
      });
    } catch (e) {
      state.solverInflight = null;
      dbg("error", "solver", "the solver threw", { error: String(e && e.message || e) });
      log("solver: " + e.message, "dlocal-err");
    }
  }
  function mergeSolver(a, b) {
    var o = {}, k;
    for (k in a) if (Object.prototype.hasOwnProperty.call(a, k)) o[k] = a[k];
    for (k in b) if (Object.prototype.hasOwnProperty.call(b, k)) o[k] = b[k];
    return o;
  }

  /* ---- verification against the platform's released answer -------------- */
  function solverVerify(truth) {
    try {
      var dm = state.dm || {};
      var pid = truth.problemId != null ? String(truth.problemId)
              : (dm.problem && dm.problem._id != null ? String(dm.problem._id) : null);
      /* bind by the stable identity when both sides know it — _id is
       * re-obfuscated per request and would fail to match itself */
      var tuid = truth.uniqueString ? String(truth.uniqueString) : null;
      /* tier 2 (exact solver) and tier 3 (model last resort) both face the
       * same oracle; the candidate records its own source for the badge */
      [dm.solver, dm.model].forEach(function (cand) {
        if (!cand || !cand.answer || !truth || !truth.answers || !truth.answers.length) return;
        var same = (tuid && cand.forUid) ? (tuid === String(cand.forUid))
                                         : (!!pid && String(cand.forId) === pid);
        if (!same) return;
        var a0 = truth.answers[0];
        var ansType = truth.ansType != null ? truth.ansType : cand.ansType;
        var ok = null;
        if (ansType === 2 || ansType === "2") {
          if (cand.choiceIndex != null && typeof a0.index === "number") ok = cand.choiceIndex === a0.index;
        } else if (truth.answers.length >= 2 || ansType === "custom") {
          /* custom multi-box answers arrive as parts ("x+4", "80" for the
           * template (x+[.])^2=[.]) — every released part must appear in
           * the computed whole, and the whole must be fully explained */
          var whole = solverNormAns(cand.display || cand.answer);
          /* a dropdown part may arrive as its 0-based option index ("0"
           * for Growth) — map it through the problem's own choices */
          var tchoices = (Array.isArray(truth.choices) && truth.choices.length) ? truth.choices
                        : ((typeof deltaChoiceList === "function") ? deltaChoiceList(dm.problem) : []);
          ok = !!whole && truth.answers.every(function (a) {
            var part = solverNormAns(a && a.text);
            if (part && whole.indexOf(part) !== -1) return true;
            var raw = String(a && a.text != null ? a.text : "").trim();
            if (/^\d+$/.test(raw) && tchoices.length) {
              var pick = solverNormAns(tchoices[parseInt(raw, 10)]);
              if (pick && whole.indexOf(pick) !== -1) return true;
            }
            return solverAnswerMatches(cand.display || cand.answer, a && a.text);
          });
        } else {
          /* v0.7: compare the MATH, not the spelling — the platform writes
           * "6x^{2}-x-1" where the engine writes "6x^2-x-1" */
          ok = solverAnswerMatches(cand.display || cand.answer, a0.text);
        }
        cand.verified = ok;
        if (ok === null) return;                          // not comparable -> no flywheel entry
        var skill = truth.skillcode || cand.skillcode || "unknown";
        dbg("info", "solver", "verified against the platform", {
          skill: skill, ok: ok, source: cand.source,
          platformAnswer: a0 == null ? null : String(a0.text),
          candidate: String(cand.display || cand.answer),
          normalizedPlatform: a0 == null ? null : solverNormAns(a0.text),
          normalizedCandidate: solverNormAns(cand.display || cand.answer),
          canonicalPlatform: a0 == null ? null : solverCanonAnswer(a0.text),
          canonicalCandidate: solverCanonAnswer(cand.display || cand.answer)
        });
        solverRecord(skill, ok);
        var src = cand.source === "model" ? "model" : "solver";
        if (ok) {
          log(src + " verified against the platform ✓ (skill " + skill + ": " + solverTrust(skill).ok + " ok / " + solverTrust(skill).bad + " bad)", "dlocal-ok");
        } else {
          log(src + " WRONG on skill " + skill + " — hiding tier for it (" + solverTrust(skill).ok + " ok / " + solverTrust(skill).bad + " bad)", "dlocal-err");
        }
      });
      if (typeof renderHud === "function") renderHud();
    } catch (e) { log("solver verify: " + e.message, "dlocal-warn"); }
  }

  /* ---- tier 3: the model as a LAST RESORT ---------------------------------
   * Authorized (v0.6) for problem families the exact solver can never do:
   * graph-based MC (the graph is an SVG the server never sees) and
   * interpretation/word problems. Everything deterministic stays tier 2.
   * Model answers flow through the SAME trust flywheel — honest badge
   * ("model"), platform verification on release, two-bad ban per skill. */
  function modelGraphGuess(problem) {
    var choices = (problem && problem.choices) || [];
    var qlines = (problem && problem.qlines) || [];
    var svgChoice = choices.some(function (c) { return /<svg|canvas/i.test(String(c && (c.html || c.text) || c)); });
    var svgLine = qlines.some(function (q) { return q && /svg|canvas|graph/i.test(String(q.type || "") + String(q.line || "")); });
    return !!(svgChoice || svgLine);
  }

  function modelMaybe(problem, kind, lines, reason) {
    try {
      if (typeof brainCfg !== "function") return;
      var bc = brainCfg();
      if (!bc.enabled) {
        dbg("debug", "model", "skipped: the brain is disabled", {});
        return;
      }
      var id = problem._id != null ? String(problem._id) : null;
      var puid = solverProblemUid(problem);
      if (!id) {
        dbg("warn", "model", "skipped: the payload has no _id", { reason: reason || null });
        return;
      }
      var dm = state.dm || (state.dm = {});
      if (state.modelInflight === id) {
        dbg("debug", "model", "skipped: already in flight", { id: id });
        return;
      }
      if (dm.model && dm.model.forId === id && (dm.model.answer || dm.model.err)) {
        dbg("debug", "model", "skipped: a candidate for this problem already exists", { id: id });
        return;
      }
      state.modelInflight = id;
      dbg("info", "model", "asking the model tier (last resort)", {
        id: id, kind: kind, reason: reason || null,
        lines: lines, prompt: String(problem.prompt || "").slice(0, 300)
      });

      var choices = (typeof deltaChoiceList === "function") ? deltaChoiceList(problem) : [];
      var qtext = String(problem.prompt || "");
      (Array.isArray(problem.qlines) ? problem.qlines : []).forEach(function (q) {
        if (q && q.line) qtext += "\n" + q.line;
      });

      var sys =
        "You answer ONE math problem from a practice platform, as " + brainGradePhrase() + " would. " +
        "Reply with ONLY the final answer — no steps, no reasoning, no explanation, no restating the question. " +
        (choices.length
          ? "It is multiple choice: reply with the full text of the ONE correct choice, exactly as written, nothing else. "
          : "Reply in the same plain notation the answer box expects (no LaTeX, no words unless the answer is a sentence). ");
      var user =
        "Problem:\n" + qtext.slice(0, 1200) + "\n" +
        (choices.length ? "\nChoices:\n" + choices.map(function (c, i) { return String.fromCharCode(65 + i) + ". " + c; }).join("\n") + "\n" : "") +
        "\nAnswer only:";

      brainChat([
        { role: "system", content: sys },
        { role: "user", content: user }
      ], { role: "reasoner", temperature: 0.2, maxTokens: 3000 }).then(function (txt) {
        if (state.modelInflight === id) state.modelInflight = null;
        var openProb = dm.problem;
        var openId = (openProb && openProb._id != null) ? String(openProb._id) : null;
        var openUid = solverProblemUid(openProb);
        var sameProblem = (openUid && puid) ? (openUid === puid) : (openId === id);
        if (!sameProblem) {
          dbg("info", "model", "late answer discarded (the user moved on)", { solvedId: id, openId: openId });
          return;
        }
        var raw = String(txt || "").trim();
        if (!raw) {
          dm.model = { forId: id, forUid: puid, answer: null, err: "model returned nothing", skillcode: problem.skillcode, at: now() };
          dbg("warn", "model", "the model returned nothing", { id: id });
          return;
        }
        /* answer-only hardening: strip a leading "Answer:" and quote marks */
        raw = raw.replace(/^(?:answer|answer:|final answer)\s*:?\s*/i, "").replace(/^["']|["']$/g, "").trim();
        var cand = { forId: id, forUid: puid, answer: raw, display: raw, source: "model", kind: kind,
                     skillcode: problem.skillcode || "", ansType: problem.ansType,
                     at: now(), why: reason || null, converted: null, err: null };
        if (cand.ansType === 2 || cand.ansType === "2") {
          var mc = solverMatchChoice(problem, cand.display) ||
                   (kind === "solution_count" || kind === "consistency" ? solverClassifyChoice(problem, cand.answer, kind) : null) ||
                   modelLooseChoice(choices, cand.display);
          if (mc) { cand.choiceIndex = mc.index; cand.display = mc.text; }
        }
        cand.display = cand.display.slice(0, 300);
        dm.model = cand;
        dbg("info", "model", "the model answered", {
          id: id, kind: kind, answer: cand.answer, display: cand.display,
          choiceIndex: cand.choiceIndex === undefined ? null : cand.choiceIndex
        });
        if (dm.last && String(dm.last.problemId) === id && dm.last.answers && dm.last.answers.length) {
          try { solverVerify(dm.last); } catch (e) {}
        }
        if (typeof renderHud === "function") renderHud();
        log("model (last resort" + (reason ? ", " + reason : "") + "): " + cand.display, "dlocal-warn");
      }).catch(function (e) {
        if (state.modelInflight === id) state.modelInflight = null;
        dm.model = { forId: id, forUid: puid, answer: null, err: String((e && e.message) || e), skillcode: problem.skillcode, at: now() };
        dbg("warn", "model", "the model failed", { id: id, error: String((e && e.message) || e) });
      });
    } catch (e) {
      state.modelInflight = null;
      dbg("error", "model", "the model tier threw", { error: String(e && e.message || e) });
    }
  }

  /* choices with LaTeX/graph text: match the model's paraphrase loosely */
  function modelLooseChoice(choices, text) {
    var t = solverNormChoice(text);
    if (!t) return null;
    for (var i = 0; i < choices.length; i++) {
      var c = solverNormChoice(choices[i]);
      if (!c) continue;
      if (t.indexOf(c) !== -1 || c.indexOf(t) !== -1) return { index: i, text: choices[i] };
    }
    return null;
  }

  /* ---- health probe for the Solver tab ----------------------------------- */
  function solverProbe() {
    var cfg = solverCfg();
    dbg("info", "solver", "probing the solver server", { url: cfg.baseUrl + "/health" });
    return solverTransport(cfg.baseUrl + "/health", { method: "GET" }, 4000)
      .then(function (j) {
        state.solverProbe = { ok: !!(j && j.ok), sympy: (j && j.sympy) || "", at: now(), error: null };
        dbg("info", "solver", "solver probe finished", state.solverProbe);
        return state.solverProbe;
      })
      .catch(function (e) {
        state.solverProbe = { ok: false, sympy: "", at: now(), error: String((e && e.message) || e) };
        dbg("warn", "solver", "solver probe failed", state.solverProbe);
        return state.solverProbe;
      });
  }

  /* ======================================================================
   * SESSION / CHANGE DETECTION (read-only)
   * ==================================================================== */
  function dateStr() { var d = new Date(); return d.getFullYear() + "-" + (d.getMonth() + 1) + "-" + d.getDate(); }

  function computeSessionKey(counter, prompt) {
    // v0.3 fix: session identity must NOT include the prompt text — with the
    // v0.2 formula every new question looked like a "new assignment" and
    // re-planned the miss positions, making the planner meaningless.
    // Identity = question-count + calendar day (an assignment spanning
    // midnight re-plans; acceptable and honest).
    void prompt;
    return hash(counter.n + "|" + dateStr()).toString(36);
  }

  /* v0.2.1 fix: record observations so the paranoia audit has data */
  function plannedForQuestion(i) {
    var N = state.plan ? state.plan.N : (state.counter.n || 20);
    var skill = state.live ? state.live.skill : "general";
    var tier = state.live && state.live.cx ? state.live.cx.tier : "medium";
    return planSeconds({ delta: 0, tier: tier }, i, N, skill);
  }

  function recordObservation(L) {
    var totalSec = (now() - L.startedAt) / 1000;
    var planned = L.plannedSec || plannedForQuestion(L.i);
    /* v0.6: consume the miss position once the question is done (the plan
     * reader existed since v0.4 but nothing ever wrote it), and record the
     * question's REAL typo delta — the audit's Unplanned-resets metric used
     * to see a hard-coded false while the runtime counter lived elsewhere */
    if (state.plan && L.wantMiss) state.plan.consumed[L.i] = true;
    state.obs.push({
      i: L.i, N: L.N, skill: L.skill, tier: (L.cx && L.cx.tier) || "medium",
      c: L.cx.c, stuck: L.stuck,
      totalSec: totalSec, plannedSec: planned,
      typo: (state.typos || 0) > (L.typos0 || 0),
      driftRatio: planned > 0 ? (totalSec - planned) / Math.max(1, planned) : null,
      at: now()
    });
    if (state.obs.length > CFG.MAX_OBS) state.obs.shift();
    lsSet("dlocal_obs", state.obs);
    recordCalib(L.skill, totalSec);
    recordResidual(L.skill, (L.cx && L.cx.tier) || "medium", totalSec, planned);
    log("Observed Q" + L.i + " (" + totalSec.toFixed(1) + "s)", "");
  }

  function clearLiveQuestion(reason) {
    if (state.live) {
      state.live = null;
      state.phase = "idle";
      dbg("info", "session", "question closed", { reason: reason || null, i: state.counter && state.counter.i });
      log("No problem open — timer paused." + (reason ? " (" + reason + ")" : ""), "");
    }
    state.prompt = null;
    renderHud();
  }

  function onPageChange() {
    if (!document.body) return;
    /* v0.7.4: some platforms deliver their truth through the page itself
     * (Zearn ships the answers as component props) — the scan is a READ,
     * it never talks to the platform */
    if (state.rsa && typeof state.rsa.scan === "function") {
      try { state.rsa.scan(); } catch (e) {}
    }
    var counter = state.rsa && state.rsa.counterFn ? state.rsa.counterFn() : findCounter();
    var prompt = (state.rsa && typeof state.rsa.readPrompt === "function")
      ? state.rsa.readPrompt() : readPrompt();

    /* v0.4.1: no question open -> no question number, no plan, no timer.
     * The card shows "waiting for a problem" instead of inventing Q1/20.
     * A short grace period keeps a React re-render from killing a running
     * timer for a fraction of a second. */
    if (!prompt || prompt.chars < 8 || !prompt.isProblem) {
      if (!state.idleSince) state.idleSince = now();
      if (state.live && now() - state.idleSince > 400) {
        clearLiveQuestion();
      } else if (state.live && !state.idleCheck) {
        state.idleCheck = setTimeout(function () {
          state.idleCheck = null;
          onPageChange();
        }, 600);
      } else if (!state.live) {
        renderHud();
      }
      return;
    }
    state.idleSince = null;

    var fp = hash(counter.i + "|" + prompt.text.slice(0, 400)).toString(36);
    if (fp === state.lastFp) return;
    state.lastFp = fp;
    dbg("info", "session", "the page changed (new question fingerprint)", {
      i: counter.i, N: counter.n, fingerprint: fp,
      prompt: String(prompt.text || "").slice(0, 300)
    });


    /* v0.4.2: a changed question COUNT is also a context change — the
       DeltaMath assignments cache loads async, so the first counter on a
       page can be the DOM fallback; when the platform counter arrives with
       the real n, the session must re-key (and re-plan) on it */
    var counterChanged = counter.i !== state.counter.i || counter.n !== state.counter.n;
    var firstRun = !state.sessionKey;
    var prevText = (state.prompt && state.prompt.text) || "";

    if (counterChanged && state.live) recordObservation(state.live);

    state.counter = counter;
    state.prompt = prompt;

    /* v0.6: same-question text jitter (an appended hint line, a KaTeX late
     * render) must NOT restart the read timer. The counter did not move and
     * the new text is the old text with something appended (or removed) —
     * that is not a different question. A real next question in the SPA can
     * keep the same counter, so the text itself decides. */
    if (!counterChanged && state.live && prevText &&
        (prompt.text.indexOf(prevText) === 0 || prevText.indexOf(prompt.text) === 0)) {
      renderHud();
      return;
    }

    if (firstRun) {
      state.sessionKey = computeSessionKey(counter, prompt);
      state.sessionStart = now();
      state.plan = planAssignment(counter.n, inferSkill(prompt), false);
      log("Session " + state.sessionKey + " started · N=" + counter.n, "dlocal-ok");
    }

    // assignment identity drift (student moved to another assignment)
    var newKey = computeSessionKey(counter, prompt);
    if (newKey !== state.sessionKey && counterChanged) {
      state.sessionKey = newKey;
      state.sessionStart = now();
      state.plan = planAssignment(counter.n, inferSkill(prompt), false);
      log("New assignment detected · N=" + counter.n, "dlocal-ok");
    }

    if (!state.plan || state.plan.N !== counter.n) {
      state.plan = planAssignment(counter.n, inferSkill(prompt), false);
    }

    // v0.2.1 fix: same-question text jitter (KaTeX late render etc) is
    // already blocked by the fingerprint check above — if the text changed,
    // it is a real new question even when the counter did not increment
    // (DeltaMath SPA can keep the same URL across questions).
    startQuestion();
  }

  function isPlannedMiss(i) {
    if (!state.plan) return false;
    if (state.plan.consumed[i]) return false;
    return state.plan.missPositions.indexOf(i) !== -1;
  }

  function missClassFor(i) {
    if (!state.plan) return ERROR_TAXONOMY[0];
    var idx = state.plan.missPositions.indexOf(i);
    if (idx === -1) return ERROR_TAXONOMY[0];
    return state.plan.missClasses[idx] || ERROR_TAXONOMY[0];
  }

  function startQuestion(forceResolve) {
    var i = state.counter.i, N = state.counter.n;
    var skill = inferSkill(state.prompt);
    var input = sniffInput();
    var cx = estimateComplexity(state.prompt, input, skill);
    /* alt+R forces the true answer even on a planned miss */
    if (forceResolve || state.forceResolve) {
      state.forceResolve = false;
      forceResolve = true;
    }
    var wantMiss = forceResolve ? false : isPlannedMiss(i);
    var t = readSeconds(cx, i, N, wantMiss, skill);

    state.live = {
      i: i, N: N, skill: skill, cx: cx, stuck: t.stuck,
      wantMiss: wantMiss,
      errHint: missClassFor(i),
      inputKind: input.kind,
      readSec: t.seconds,
      plannedSec: t.plan,
      refSec: t.ref,
      factor: t.factor,
      startedAt: now(),
      typos0: state.typos || 0,
      result: null,
      solution: [],
      phase: "hold",
      phaseEnd: now() + t.seconds * 1000,
      answered: false
    };
    state.queued = Math.max(0, N - i);

    dbg("info", "session", "question started", {
      i: i, N: N, skill: skill, tier: cx.tier, inputKind: input.kind,
      readSec: t.seconds, plannedSec: t.plan, wantMiss: wantMiss
    });

    renderHud();

    // v0.4: the correct answer comes from the platform's OWN local payload.
    // The brain never answers the question — it labels complexity, writes
    // realistic WRONG answers and teaches (Learn).
    var truthHit = state.rsa && typeof state.rsa.currentTruth === "function"
      ? state.rsa.currentTruth({ i: i, n: N }) : null;
    dbg("debug", "session", "looked for a local truth already in hand", {
      hit: !!(truthHit && truthHit.truth),
      source: truthHit && truthHit.truth ? truthHit.truth.source : null
    });
    if (truthHit && truthHit.truth) {
      var result = localFactResult(truthHit.truth, wantMiss, state.live.errHint);
      if (result) {
        result.skill = skill;
        state.live.result = result;
        state.live.solution = truthHit.truth.solution || [];
        renderHud();
        if (S.fillInput) tryFill(result);
        if (wantMiss) refineWrongAnswer();
        return;
      }
    }

    // No local truth yet — try the platform's own problem payload, which
    // feeds the local solver (tier 2) in the background. v0.7.4: only the
    // platforms that have such a payload (DeltaMath) — the others deliver
    // their truth through the page itself.
    var fetchTruth = state.rsa && typeof state.rsa.fetchTruth === "function" ? state.rsa.fetchTruth : null;
    if (fetchTruth) {
      var ctx = deltaCtx();
      if (ctx && ctx.taId && ctx.sk) {
        dbg("info", "session", "no local truth yet — fetching the platform payload", {
          taId: ctx.taId, sk: ctx.sk
        });
        fetchTruth(ctx).catch(function (e) {
          dbg("warn", "session", "the payload fetch failed", { error: String(e && e.message || e) });
        });
      } else {
        dbg("warn", "session", "no assignment context — cannot fetch the payload", {
          ctx: ctx || null
        });
      }
    }

    /* v0.7.7: a platform that can DESCRIBE the open problem (Zearn) feeds
     * the exact solver (tier 2) — and through it the model tier (tier 3),
     * which is the last resort for the questions the engine cannot do
     * (interpretation, graphs, a yes/no about a relationship). Before
     * this, a Zearn question that had no platform truth simply sat there:
     * nothing called the solver, so nothing called the model either. */
    var curProb = null;
    try {
      if (state.rsa && typeof state.rsa.currentProblem === "function") curProb = state.rsa.currentProblem();
    } catch (e) {}
    if (curProb) {
      var dmS = state.dm || (state.dm = {});
      dmS.problem = curProb;
      dbg("info", "session", "no local truth yet — the solver takes the open problem", {
        id: curProb._id, skillcode: curProb.skillcode, prompt: String(curProb.prompt || "").slice(0, 200)
      });
      try { solverMaybe(curProb); } catch (e) {
        dbg("warn", "session", "the solver could not take the problem", { error: String(e && e.message || e) });
      }
    }

    state.live.result = {
      skill: skill, answer: null, error: null, steps: [],
      confidence: 0, source: "none"
    };
    renderHud();

    // optional tiny-model complexity label (never touches the answer)
    if (S.brain && S.brain.enabled !== false && S.brain.classifier) classifyComplexityAsync();
  }

  function tryFill(result) {
    var input = sniffInput();
    if (!input || !input.el || input.kind !== "free_response") return;
    var v = result.answer.text;
    try {
      input.el.value = v;
      // NOTE: we deliberately do NOT dispatch input events by default.
      // Set S.dispatchInput = true to fire one (page frameworks may need it).
      if (S.dispatchInput) input.el.dispatchEvent(new Event("input", { bubbles: true }));
    } catch (e) {}
  }

  /* ======================================================================
   * TIMER / PHASE ENGINE
   * ==================================================================== */
  function tick() {
    var L = state.live;
    if (!L || !S.enabled) return;

    var t = now();
    if (t >= L.phaseEnd) {
      if (L.phase === "hold") {
        L.phase = "type";
        var ansChars = (L.result && L.result.answer && L.result.answer.chars) || 8;
        L.phaseEnd = t + entrySeconds(ansChars) * 1000;
      } else if (L.phase === "type") {
        L.phase = "dwell";
        L.phaseEnd = t + dwellSeconds() * 1000;
      } else if (L.phase === "dwell") {
        L.phase = "ready";
        L.phaseEnd = t + 60000;
      }
      renderHud();
    } else {
      paintTimer();
    }
  }

  function paintTimer() {
    var L = state.live;
    if (!L) return;
    var el = hudQ("hud-tval");
    var bar = hudQ("hud-tbar-i");
    var label = hudQ("hud-tlabel");
    var hint = hudQ("hud-thint");
    if (!el) return;

    var leftMs = Math.max(0, L.phaseEnd - now());
    var secs = Math.ceil(leftMs / 1000);
    var mm = Math.floor(secs / 60), ss = secs % 60;
    el.textContent = mm + ":" + (ss < 10 ? "0" : "") + ss;

    var phaseCfg = {
      hold:  { label: "HOLD — READ + THINK", color: "#f59e0b", hint: "don't touch the keyboard", text: "hold" },
      type:  { label: "TYPE NOW",            color: "#22c55e", hint: "start typing the answer",  text: "type now" },
      dwell: { label: "DWELL",               color: "#6b7280", hint: "pause, then submit",      text: "dwell" },
      ready: { label: "READY",               color: "#3b82f6", hint: "submit, then next",       text: "ready" }
    }[L.phase] || {};

    if (label) label.textContent = phaseCfg.label || "";
    if (hint) hint.textContent = phaseCfg.hint || "";
    if (bar) bar.style.background = phaseCfg.color || "#f59e0b";

    var total = L.phase === "hold" ? L.readSec : (L.phase === "type" ? entrySeconds(8) : 6);
    if (bar) bar.style.width = clamp(100 - (leftMs / (total * 1000)) * 100, 0, 100) + "%";

    var chip = hudQ("hud-phase");
    if (chip && chip.textContent !== phaseCfg.text) chip.textContent = phaseCfg.text;
    var dot = hudQ("hud-dot");
    if (dot) dot.style.background = phaseCfg.color || "#f59e0b";

    var next = hudQ("hud-next");
    if (next) {
      var nextLabel = L.phase === "hold" ? "TYPE NOW"
        : L.phase === "type" ? "DWELL"
        : L.phase === "dwell" ? "SUBMIT" : "NEXT QUESTION";
      next.textContent = "next: " + nextLabel + " in " + secs + "s";
    }

    paintPace();
  }

  function paintPace() {
    var el = hudQ("hud-pace-text");
    var drift = hudQ("hud-drift");
    var dot = hudQ("hud-pdot");
    if (!el || !state.sessionStart) return;
    var actual = (now() - state.sessionStart) / 1000;
    var planned = plannedSecondsSoFar(state.counter.i);
    var d = actual - planned;
    var ratio = planned > 0 ? d / Math.max(1, planned) : 0;

    var txt = "pace: on track", col = "#22c55e";
    if (ratio > 0.12) { txt = "pace: running long"; col = "#f59e0b"; }
    if (ratio > CFG.DRIFT_TRIGGER) { txt = "pace: well behind"; col = "#f87171"; }
    if (ratio < -0.12) { txt = "pace: ahead"; col = "#60a5fa"; }

    el.textContent = txt;
    if (dot) dot.style.background = col;
    if (drift) {
      var a = Math.abs(d);
      drift.textContent = (d >= 0 ? "+" : "-") + Math.floor(a / 60) + ":" +
        (Math.floor(a % 60) < 10 ? "0" : "") + Math.floor(a % 60);
    }
  }

  function plannedSecondsSoFar(i) {
    if (!state.plan) return 0;
    var sum = 0;
    var skill = state.live ? state.live.skill : "general";
    var tier = state.live && state.live.cx ? state.live.cx.tier : "medium";
    for (var q = 1; q < i; q++) {
      sum += planSeconds({ delta: 0, tier: tier }, q, state.plan.N, skill);
    }
    return sum;
  }

  /* ======================================================================
   * HUD
   * ==================================================================== */
  /* the Δ chip shows exactly when the card is hidden */
  function hudPeekSync() {
    var peek = hudQ("dlocal-peek");
    var hud = hudQ("dlocal-hud");
    if (!peek || !hud) return;
    var hidden = hud.classList.contains("dlocal-hud-hidden");
    if (hidden) peek.classList.add("dlocal-peek-on");
    else peek.classList.remove("dlocal-peek-on");
  }

  /* v0.7.12 — the card lives in a CLOSED shadow root. One host element
   * (<dlocal-hud-host>) is appended to the document; everything else — the
   * card, the Δ chip, the <style> — is inside the shadow boundary, where the
   * page's querySelectorAll("*"), its CSS and its MutationObservers cannot
   * reach. A page that walks the DOM sees one empty unknown element instead
   * of twenty nodes carrying our ids, classes and data-* attributes. */
  var HUD_HOST_TAG = "dlocal-hud-host";

  function ensureHud() {
    var existing = document.querySelector(HUD_HOST_TAG);
    /* identity check: only OUR host element counts (v0.7.12 review fix). A
     * page that plants its own <dlocal-hud-host> must not suppress the card */
    if (existing && existing === state.hudHost && state.hud && state.hudRoot) return;
    if (existing && existing !== state.hudHost) {
      try { existing.remove(); } catch (e) {}
      existing = null;
    }

    var host = existing || document.createElement(HUD_HOST_TAG);
    state.hudHost = host;
    var root = null;
    if (!existing) {
      try { root = host.attachShadow({ mode: "closed" }); } catch (e) { root = null; }
      /* the host itself must not affect the page's layout */
      host.setAttribute("style", "display:contents");
      document.documentElement.appendChild(host);
    } else {
      root = state.hudRoot || null;
    }
    var mount = root || host;               // fallback: no shadow DOM support
    state.hudRoot = root;
    if (root) {
      /* the stylesheet goes inside the shadow root too: no <style> node in
       * the page's <head>, and the page's own CSS cannot touch our card */
      var st = document.createElement("style");
      st.textContent = (typeof STYLE !== "undefined") ? STYLE : "";
      root.appendChild(st);
    }

    var hud = document.createElement("div");
    hud.id = "dlocal-hud";
    hud.innerHTML = [
      '<div class="hud-bar" id="hud-bar">',
        '<span class="hud-dot" id="hud-dot"></span>',
        '<span class="hud-title">Δ delta-local</span>',
        '<span class="hud-phase" id="hud-phase">idle</span>',
        '<span class="hud-phase" id="hud-ac" style="display:none">⚠ anticheat · keep tab focused</span>',
        '<span class="hud-toggle" id="hud-toggle" title="show the panels">⌄</span>',
        '<span class="hud-x" id="hud-x">×</span>',
      "</div>",
      '<div class="hud-id hud-hideable">',
        '<span class="hud-q" id="hud-q">—</span>',
        '<span class="hud-prog"><i id="hud-prog-i"></i></span>',
        '<span id="hud-skill">—</span>',
        '<span class="hud-tier" id="hud-tier">—</span>',
      "</div>",
      '<div class="hud-ans">',
        '<div class="hud-label">TYPE EXACTLY <span class="hud-badge neutral" id="hud-safe">…</span></div>',
        '<div class="hud-ansrow">',
          '<span class="hud-val" id="hud-val">…</span>',
          '<span class="hud-learn" id="hud-learn" title="teacher-style explanation">learn</span>',
          '<span class="hud-fetch" id="hud-fetch" title="ask DeltaMath for this problem\'s payload">fetch</span>',
          '<span class="hud-reveal" id="hud-reveal" title="give up on this problem the way the platform\'s own Stuck button does: DeltaMath marks it incorrect and returns the worked solution">reveal · costs the problem</span>',
          '<span class="hud-copy" id="hud-copy">copy</span>',
        '</div>',
        '<span class="hud-fmt" id="hud-fmt"></span>',
      "</div>",
      '<span class="hud-plan" id="hud-plan">…</span>',
      '<span class="hud-sol" id="hud-sol"></span>',
      '<span class="hud-learnbox" id="hud-learnbox"></span>',
      '<div class="hud-timer">',
        '<div class="hud-trow"><span class="hud-tlabel" id="hud-tlabel">HOLD</span><span class="hud-tval" id="hud-tval">0:00</span></div>',
        '<span class="hud-tbar"><i id="hud-tbar-i"></i></span>',
        '<span class="hud-thint" id="hud-thint">…</span>',
        '<span class="hud-next" id="hud-next">—</span>',
      "</div>",
      '<div class="hud-pace hud-hideable"><span class="hud-pdot" id="hud-pdot"></span><span id="hud-pace-text">pace: on track</span><span class="hud-drift" id="hud-drift">+0:00</span></div>',
      '<div class="hud-strip hud-hideable" id="hud-strip"></div>',
      '<div class="hud-panel" id="hud-panel"></div>',
      '<div class="hud-foot"><span>alt+H hide</span><span>alt+S stealth</span><span>alt+R re-solve</span><span id="hud-queued">queued 0</span><span id="hud-perf" title="local transport: average relay time · answer-cache hit rate · solver state">relay —</span><span class="r" id="hud-foot-r">—</span></div>'
    ].join("");
    mount.appendChild(hud);
    state.hud = hud;

    if (!S.hudVisible) hud.classList.add("dlocal-hud-hidden");

    /* v0.7.1: a hidden card must stay reachable. The Δ chip lives outside
       the card (the card is display:none) and brings it back. */
    var peek = hudQ("dlocal-peek");
    if (!peek) {
      peek = document.createElement("div");
      peek.id = "dlocal-peek";
      peek.title = "show delta-local (alt+H)";
      peek.textContent = "\u0394";
      mount.appendChild(peek);
      peek.onclick = function () {
        var h = hudQ("dlocal-hud");
        if (!h) return;
        h.classList.remove("dlocal-hud-hidden");
        S.hudVisible = true; saveSettings();
        hudPeekSync();
      };
    }
    hudPeekSync();

    // focus stewardship: don't steal the caret when clicking the card
    hud.addEventListener("mousedown", function (e) {
      var t = e.target;
      if (t && (t.id === "hud-copy" || t.id === "hud-x" || t.id === "hud-learn" ||
                t.id === "hud-fetch" || t.id === "hud-reveal" || t.id === "hud-toggle")) e.preventDefault();
    }, true);

    hudQ("hud-x").onclick = function () {
      hud.classList.add("dlocal-hud-hidden");
      S.hudVisible = false; saveSettings();
      hudPeekSync();
    };

    var toggle = hudQ("hud-toggle");
    if (toggle) toggle.onclick = function () {
      var panel = hudQ("hud-panel");
      if (!panel) return;
      var open = panel.classList.toggle("open");
      this.textContent = open ? "⌃" : "⌄";
      this.title = open ? "hide the panels" : "show the panels";
    };

    var fetchBtn = hudQ("hud-fetch");
    if (fetchBtn) {
      /* v0.7.4: the button belongs to the platform, not to DeltaMath —
       * Zearn ships its answers inside the page, there is nothing to fetch */
      var canFetch = !state.rsa || !!state.rsa.hasFetch;
      fetchBtn.style.display = canFetch ? "" : "none";
      fetchBtn.onclick = function () {
        deltaFetchNow();
      };
    }

    var revealBtn = hudQ("hud-reveal");
    if (revealBtn) {
      /* starts hidden: only the render gate (real problem open, no truth yet,
         problem payload in hand) may turn it on */
      revealBtn.style.display = "none";
      var revealArmed = false;
      var revealTimer = null;
      revealBtn.onclick = function () {
        if (!revealArmed) {
          revealArmed = true;
          revealBtn.textContent = "reveal — click again to confirm";
          revealBtn.classList.add("warn");
          revealTimer = setTimeout(function () {
            revealArmed = false;
            revealBtn.textContent = "reveal · costs the problem";
            revealBtn.classList.remove("warn");
          }, 5000);
          return;
        }
        clearTimeout(revealTimer);
        revealArmed = false;
        revealBtn.textContent = "revealing…";
        deltaReveal().then(function (truth) {
          revealBtn.textContent = "revealed";
          log("Reveal: the platform returned the answer and the worked solution. The problem is marked incorrect.", "dlocal-warn");
          setTimeout(function () { revealBtn.textContent = "reveal · costs the problem"; revealBtn.classList.remove("warn"); }, 4000);
        }).catch(function (e) {
          revealBtn.textContent = "reveal failed";
          log("Reveal failed: " + e.message, "dlocal-err");
          setTimeout(function () { revealBtn.textContent = "reveal · costs the problem"; revealBtn.classList.remove("warn"); }, 4000);
        });
      };
    }
    hudQ("hud-copy").onclick = function () {
      var L = state.live;
      var v = null;
      if (L && L.result && L.result.answer) {
        v = (L.wantMiss && L.result.error) ? L.result.error.text : L.result.answer.text;
      } else {
        /* tier 2/3 answers have no platform truth to copy — copy the solver's
         * own display string, which is the exact text the box expects */
        var dmS = state.dm || {};
        var c = (dmS.solver && dmS.solver.answer) ? dmS.solver
              : ((dmS.model && dmS.model.answer) ? dmS.model : null);
        if (c) v = String(c.display || c.answer);
      }
      if (!v) return;
      copy(v);
      this.textContent = "copied";
      var self = this;
      setTimeout(function () { self.textContent = "copy"; }, 900);
    };

    var learnBtn = hudQ("hud-learn");
    if (learnBtn) learnBtn.onclick = function () {
      var L = state.live;
      if (!L || !L.result || !L.result.answer) {
        log("Learn needs a local truth to teach from.", "dlocal-warn");
        return;
      }
      var box = hudQ("hud-learnbox");
      if (box) { box.classList.add("open"); box.textContent = "teaching…"; }
      brainLearnCurrent().then(function () {
        log("Learn: explanation ready.", "dlocal-ok");
      }).catch(function (e) {
        var b = hudQ("hud-learnbox");
        if (b) { b.classList.add("open"); b.textContent = "no explanation available: " + e.message; }
      });
    };

    // drag — the bar is a fresh element on every mount, so its mousedown is
    // bound per mount; the DOCUMENT-level listeners are bound once per page
    // (v0.7.12 review fix: remounting used to stack a fresh pair per mount)
    // and resolve the current card dynamically via state.hud
    var bar = hudQ("hud-bar");
    if (!state.drag) state.drag = { on: false, sx: 0, sy: 0, ox: 0, oy: 0 };
    if (bar) {
      bar.addEventListener("mousedown", function (e) {
        var t = e.target;
        if (t && (t.id === "hud-toggle" || t.id === "hud-x" || t.id === "hud-copy" ||
                  t.id === "hud-learn" || t.id === "hud-fetch" || t.id === "hud-reveal")) return;
        var h = state.hud;
        if (!h) return;
        var r = h.getBoundingClientRect();
        h.style.left = r.left + "px"; h.style.top = r.top + "px";
        h.style.right = "auto"; h.style.bottom = "auto";
        var d = state.drag;
        d.on = true; d.sx = e.clientX; d.sy = e.clientY; d.ox = r.left; d.oy = r.top;
        e.preventDefault();
      });
    }
    if (!state.hudDocDragBound) {
      state.hudDocDragBound = true;
      document.addEventListener("mousemove", function (e) {
        var d = state.drag;
        if (!d || !d.on) return;
        var h = state.hud;
        if (!h) { d.on = false; return; }
        h.style.left = (d.ox + e.clientX - d.sx) + "px";
        h.style.top = (d.oy + e.clientY - d.sy) + "px";
      });
      document.addEventListener("mouseup", function () { if (state.drag) state.drag.on = false; });
    }

    paintFocusBadge();
  }

  /* v0.3: anti-cheat awareness chip — visible whenever the focus guard is
   * armed (or the platform has anti-cheat telemetry and the guard is OFF,
   * so the human knows what leaving the tab means). */
  function paintFocusBadge() {
    var el = hudQ("hud-ac");
    if (!el) return;
    var guarded = FOCUS.active;
    var flagged = state.acFlags && Object.keys(state.acFlags).length > 0;
    var show = guarded || (flagged && state.rsa && state.rsa.id === "wayground");
    el.style.display = show ? "inline-block" : "none";
    if (guarded) {
      el.textContent = "⚠ anticheat: focus guarded";
      el.style.background = "#052e16";
      el.style.color = "#4ade80";
      el.style.borderColor = "#14532d";
    } else {
      el.textContent = "⚠ anticheat · clicking off may trigger it";
      el.style.background = "#3b1116";
      el.style.color = "#fca5a5";
      el.style.borderColor = "#7f1d1d";
    }
  }

  function copy(text) {
    try {
      if (navigator.clipboard && navigator.clipboard.writeText) {
        navigator.clipboard.writeText(text);
        return;
      }
    } catch (e) {}
    /* v0.7.12: transient node — appended only for the duration of the copy
     * and removed in a finally, so a page MutationObserver never finds it
     * left behind */
    var ta = document.createElement("textarea");
    ta.value = text;
    ta.style.position = "fixed";
    ta.style.opacity = "0";
    document.documentElement.appendChild(ta);
    try {
      ta.select();
      try { document.execCommand("copy"); } catch (e) {}
    } finally {
      ta.remove();
    }
  }

  function hudSkeleton() {
    ensureHud();
    var el = hudQ("hud-val");
    if (el) { el.textContent = "reading…"; el.className = "hud-val"; }
  }

  function renderHud() {
    ensureHud();
    var L = state.live;
    var hudEl = hudQ("dlocal-hud");

    if (!L) {
      /* idle: no problem is open -> no timer, no plan, no fake question number */
      if (hudEl) hudEl.classList.add("hud-idle");
      var iq = hudQ("hud-q");
      var isk = hudQ("hud-skill");
      var itier = hudQ("hud-tier");
      var ival = hudQ("hud-val");
      var isafe = hudQ("hud-safe");
      var ifmt = hudQ("hud-fmt");
      var iphase = hudQ("hud-phase");
      if (iq) iq.textContent = "—";
      if (isk) isk.textContent = "no problem open";
      if (itier) itier.textContent = "—";
      if (ival) { ival.textContent = "waiting for a problem"; ival.className = "hud-val none"; }
      if (isafe) { isafe.textContent = "idle"; isafe.className = "hud-badge neutral"; }
      if (ifmt) ifmt.textContent = "the timer starts when the platform opens a real problem";
      if (iphase) iphase.textContent = "idle";
      /* no problem -> no reveal (and no fetch: there is no payload to ask for) */
      var irev = hudQ("hud-reveal");
      var ifet = hudQ("hud-fetch");
      if (irev) irev.style.display = "none";
      if (ifet) ifet.style.display = "none";
      return;
    }
    if (hudEl) hudEl.classList.remove("hud-idle");

    var q = hudQ("hud-q");
    var prog = hudQ("hud-prog-i");
    var skillEl = hudQ("hud-skill");
    var tier = hudQ("hud-tier");
    var val = hudQ("hud-val");
    var safe = hudQ("hud-safe");
    var fmt = hudQ("hud-fmt");
    var plan = hudQ("hud-plan");
    var strip = hudQ("hud-strip");
    var foot = hudQ("hud-foot-r");

    if (q) q.textContent = "Q" + L.i + "/" + L.N;
    if (prog) prog.style.width = Math.round(100 * L.i / L.N) + "%";
    if (skillEl) {
      /* prefer the platform's own skill name when the payload is in hand;
         the inferred label is only the fallback */
      var dmSkill = (state.dm && state.dm.ctx && deltaFindSkill) ? deltaFindSkill(state.dm.ctx.taId, state.dm.ctx.sk) : null;
      skillEl.textContent = (dmSkill && dmSkill.name) || L.skill;
    }
    if (tier) tier.textContent = L.cx.tier;

    /* a real problem is open -> fetch is meaningful again (the idle pass may
       have hidden it); reveal stays governed by the payload gate below */
    var fetchBtnLive = hudQ("hud-fetch");
    if (fetchBtnLive) fetchBtnLive.style.display = (!state.rsa || state.rsa.id === "deltamath") ? "" : "none";

    var r = L.result;
    if (!r) {
      if (val) { val.textContent = "reading…"; val.className = "hud-val"; }
      if (safe) { safe.textContent = "—"; safe.className = "hud-badge neutral"; }
      if (fmt) fmt.textContent = "";
    } else if (!r.answer) {
      /* no platform truth yet (tier 1) -> tier 2: the exact solver's
       * result; tier 3 (model last resort) only when tier 2 has nothing.
       * Banned skills stay honest: nothing invented. */
      var sv = (state.dm && state.dm.solver) ? state.dm.solver : null;
      /* bind by the STABLE problem identity: the platform re-obfuscates
       * _id per request, so _id alone can mismatch for one and the same
       * problem. v0.7.4: the adapter knows which problem is open. */
      var probObj = (state.rsa && typeof state.rsa.currentProblem === "function")
        ? state.rsa.currentProblem()
        : ((state.dm && state.dm.problem) || null);
      var openId = (probObj && probObj._id != null) ? String(probObj._id) : null;
      var svLive = sv && sv.answer && solverCandidateMatches(sv, probObj) ? sv : null;
      var mv = (state.dm && state.dm.model) ? state.dm.model : null;
      var mvLive = mv && mv.answer && solverCandidateMatches(mv, probObj) ? mv : null;
      var trust = svLive ? solverTrust(svLive.skillcode) : (mvLive ? solverTrust(mvLive.skillcode) : null);
      var cand = svLive || mvLive;
      if (cand && trust && !trust.banned) {
        var isModel = cand.source === "model";
        if (val) {
          var candText = String(cand.display || cand.answer);
          val.innerHTML = mathHtml(candText);
          val.title = candText;              /* the exact string, on hover */
          val.className = "hud-val";
        }
        if (safe) {
          safe.textContent = trust.verified ? ((isModel ? "model" : "solver") + " ✓ " + trust.ok)
                                           : (isModel ? "model (unverified)" : "local solver");
          safe.className = "hud-badge" + (trust.verified ? " warn" : " warn");
          safe.title = (isModel
            ? "last resort: the exact solver cannot do this problem type — the local model answered, and "
            : "computed locally (no model involved) — ") +
            (trust.verified
              ? "verified against the platform's own released answer " + trust.ok + " time(s)"
              : "not yet verified against the platform");
        }
        var sbits = [];
        if (cand.hint) sbits.push(cand.hint);
        sbits.push(isModel
          ? "from the local model — the exact solver cannot do this type (graph / interpretation)"
          : "computed locally · engine: " + (cand.engine || "solver"));
        if (cand.converted) sbits.push("converted: " + cand.converted);
        sbits.push(trust.verified
          ? "verified against the platform " + trust.ok + "×"
          : "unverified — checked automatically when this problem finishes");
        if (fmt) fmt.innerHTML = sbits.join(" · ");
      } else {
        // no local truth: nothing is invented — the platform has not sent one
        if (val) { val.textContent = "no local truth yet"; val.className = "hud-val none"; }
        if (safe) { safe.textContent = "waiting"; safe.className = "hud-badge neutral"; }
        var note = "DeltaMath sends the answer only once this problem is finished — fetch to re-check, or reveal to give it up (marked incorrect)";
        /* the note must describe the platform we are actually on */
        try {
          var ad = (state && state.rsa) ? state.rsa : null;
          if (ad && ad.id === "zearn") {
            note = "Zearn hands the answer over in its own response — the card waits for the page to deliver it";
          }
        } catch (e) {}
        if (sv && sv.err) note += " · solver: " + sv.err;
        if (mv && mv.err) note += " · model: " + mv.err;
        if (trust && trust.banned) note += " · this skill failed verification twice — tier answers hidden for it";
        /* v0.7: name the exact reason instead of a generic "waiting".
         * Log it only when the reason CHANGES — logging on every render
         * flooded the trace buffer and pushed the verification events out. */
        var why = dbgDiagnose();
        if (dbgCfg().hudWhy && why && why.short) note += " · why: " + why.short;
        var whySig = why ? (why.verdict + "|" + why.short) : "?";
        if (whySig !== DBG.lastWhySig) {
          DBG.lastWhySig = whySig;
          dbg("info", "hud", "no local truth — the card waits", {
            why: why, note: note,
            openId: openId,
            solver: sv ? { forId: sv.forId, answer: sv.answer, err: sv.err } : null,
            model: mv ? { forId: mv.forId, answer: mv.answer, err: mv.err } : null
          });
        }
        if (fmt) fmt.textContent = note;
      }
    } else if (r.error && !r.answer) {
      if (val) val.textContent = "error";
      if (fmt) fmt.textContent = r.error;
    } else {
      var use = (L.wantMiss && r.error) ? r.error : r.answer;
      if (val) {
        /* show the platform's own wording - the encoded value is for the
         * answer box, not for reading */
        var shownText = String(use.raw || use.text);
        val.innerHTML = mathHtml(shownText);
        val.title = shownText;
        val.className = "hud-val";
      }
      if (safe) {
        if (r.source === "local-fact") {
          safe.textContent = "local fact";
          safe.className = "hud-badge";
          safe.title = "read from the platform's own client data in your tab";
        } else {
          safe.textContent = use.asciiSafe ? "local" : "local · unicode";
          safe.className = "hud-badge" + (use.asciiSafe ? " neutral" : " warn");
        }
      }
      var bits = [];
      bits.push("format: " + (r.answer.alt ? "value only" : "as shown"));
      if (r.source === "local-fact") bits.push("source: platform payload");
      else bits.push("source: " + (r.source || "local"));
      if (L.wantMiss && r.error) {
        bits.push("miss from: " + (r.errorSource === "brain" ? "brain" : "local algorithm"));
      }
      if (r.altChoices && r.altChoices.length) {
        bits.push('also correct: <span class="hud-alt">' + esc(r.altChoices.join(" · ")) + "</span>");
      }
      if (use.alt) bits.push('or: <span class="hud-alt">' + esc(use.alt) + "</span>");
      if (use.ambiguous) bits.push("watch l/1 and O/0");
      if (use.chars > 14) bits.push("long — copy is fine");
      if (typeof r.confidence === "number" && r.confidence < 0.8 && r.source !== "local-fact") bits.push("low confidence");
      if (fmt) fmt.innerHTML = bits.join(" · ");
    }

    // worked solution from the platform payload (collapsible)
    var sol = hudQ("hud-sol");
    if (sol) {
      var lines = (L.solution && L.solution.length) ? L.solution : (r && r.steps && r.steps.length ? r.steps : []);
      sol.textContent = lines.slice(0, 10).map(function (l, i) { return (i + 1) + ". " + l; }).join("\n");
    }

    // the reveal action only makes sense with the problem payload in hand
    var revealBtn = hudQ("hud-reveal");
    if (revealBtn) {
      var noTruth = !r || !r.answer;
      var hasPayload = !!(state.dm && state.dm.problem && state.dm.problem._id);
      var canReveal = !state.rsa || !!state.rsa.hasReveal;
      revealBtn.style.display = (canReveal && noTruth && hasPayload) ? "" : "none";
    }

    if (plan) {
      if (L.wantMiss) {
        plan.className = "hud-plan miss";
        plan.innerHTML = "planned: <b>deliberate miss</b> — " + esc(L.errHint.cls.replace(/_/g, " ")) +
          " · expect rejection, retry is pre-solved";
      } else {
        plan.className = "hud-plan";
        plan.innerHTML = "planned: <b>correct on attempt 1</b>";
      }
    }

    if (strip) {
      var pills = "";
      if (state.plan) {
        pills +=
          '<span class="hud-pill">target ' + Math.round(100 * state.plan.targetScore) + "%</span>" +
          '<span class="hud-pill">misses ' + state.plan.misses + "</span>" +
          '<span class="hud-pill">hints ' + state.plan.hints + "</span>";
      }
      pills +=
        '<span class="hud-pill">' + (L.stuck ? "stuck episode" : "normal") + "</span>" +
        '<span class="hud-pill">pace ×' + (L.factor ? L.factor.toFixed(2) : "1.00") + "</span>" +
        '<span class="hud-pill' + (state.typos ? " warn" : "") + '">typos ' + (state.typos || 0) + "</span>";
      var att = (L.attempts || (state.dm && state.dm.attempts));
      if (att && typeof att.used === "number") {
        pills += '<span class="hud-pill' + (att.used >= att.max ? " warn" : "") + '">attempt ' + att.used + "/" + att.max + "</span>";
      }
      if (r && r.revealed) {
        pills += '<span class="hud-pill warn">revealed · incorrect</span>';
      }
      pills +=
        '<span class="hud-pill" id="hud-solbtn">solution</span>' +
        '<span class="hud-pill">elapsed ' + elapsedStr() + "</span>";
      strip.innerHTML = pills;
      var solBtn = hudQ("hud-solbtn");
      if (solBtn) solBtn.onclick = function () {
        var box = hudQ("hud-sol");
        if (box) box.classList.toggle("open");
      };
    }
    var queued = hudQ("hud-queued");
    if (queued) queued.textContent = "queued " + (state.queued || 0);
    if (foot) foot.textContent = (state.sessionKey || "").slice(0, 8);

    /* v0.7.12: the transport at a glance — average relayed request, cache hit
     * rate, and whether the sidecar is known to be down. Counters only; the
     * exact error code/URL/status live in the debug ring buffer. */
    var perf = hudQ("hud-perf");
    if (perf) {
      var ps = (typeof solverStats === "function") ? solverStats() : null;
      var mm = (ps && ps.metrics) || {};
      var rr = mm.relay || {};
      var cc = mm.cache || {};
      var bits = [];
      if (rr.n) bits.push("relay " + rr.avgMs + "ms");
      if (cc.hitRate != null) bits.push("cache " + Math.round(cc.hitRate * 100) + "%");
      if (ps && ps.probe && ps.probe.ok === false) bits.push("solver down");
      perf.textContent = bits.length ? bits.join(" · ") : "relay —";
    }
    /* v0.7: record what the card is showing — only when it CHANGES, so the
     * trace stays readable instead of one event per repaint */
    try {
      var sig = JSON.stringify({
        i: L.i, N: L.N, skill: L.skill,
        shown: val ? val.textContent : null,
        badge: safe ? safe.textContent : null,
        openId: (state.dm && state.dm.problem && state.dm.problem._id != null) ? String(state.dm.problem._id) : null,
        sv: sv ? { forId: sv.forId, answer: sv.answer, err: sv.err } : null,
        mv: mv ? { forId: mv.forId, answer: mv.answer, err: mv.err } : null
      });
      if (sig !== DBG.lastHudSig) {
        DBG.lastHudSig = sig;
        dbg("debug", "hud", "card state", {
          i: L.i, N: L.N, skill: L.skill,
          shown: val ? val.textContent : null,
          badge: safe ? safe.textContent : null,
          hasPlatformTruth: !!(r && r.answer)
        });
      }
    } catch (e) {}
    renderLearn();
    paintTimer();
  }

  function renderLearn() {
    var box = hudQ("hud-learnbox");
    if (!box) return;
    if (state.learnText) {
      box.classList.add("open");
      var src = state.learnSource === "brain" ? "brain" : "local method";
      box.textContent = state.learnText + "\n\n[" + src + "]";
    }
  }

  function elapsedStr() {
    if (!state.sessionStart) return "0:00";
    var s = Math.floor((now() - state.sessionStart) / 1000);
    return Math.floor(s / 60) + ":" + (s % 60 < 10 ? "0" : "") + (s % 60);
  }

  /* ======================================================================
   * PARANOIA REPORT
   * ==================================================================== */
  function computeAudit() {
    var rows = [];
    var o = state.obs.filter(function (x) { return !x.stuck; });
    var times = o.map(function (x) { return Math.log(x.totalSec); });
    var comps = o.map(function (x) { return x.c; });
    var secs = o.map(function (x) { return x.totalSec; });
    var scores = state.ledger.filter(function (l) { return l.score != null; }).map(function (l) { return l.score; });

    function push(name, catches, val, status) {
      rows.push({ name: name, catches: catches, val: val, status: status });
    }

    // KS vs reference human corpus drawn from population params
    if (times.length >= 30) {
      var ref = [];
      var rng = mulberry32(90210);
      for (var i = 0; i < 500; i++) ref.push(Math.log(CFG.T0) + CFG.SIGMA * rngNormal(rng));
      var ks = ksStatistic(times, ref);
      push("KS vs human reference", "whole-distribution shape", "D=" + ks.D.toFixed(3) + " p=" + ks.p.toFixed(2),
        ks.p > 0.05 ? "pass" : ks.p > 0.01 ? "watch" : "fail");
    } else push("KS vs human reference", "needs ≥30 problems", "n=" + times.length, "watch");

    // kurtosis
    var k = kurtosis(times);
    push("Excess kurtosis of log-times", "missing heavy tail", k.toFixed(2), k > 1.5 ? "pass" : "watch");

    // autocorrelation
    var ac = autocorr(times, 1);
    push("Lag-1 autocorrelation", "independent draws", ac.toFixed(3), ac > 0.10 ? "pass" : "watch");

    // complexity correlation — the big one
    var cc = pearson(comps, times);
    push("corr(complexity, time)", "flat timing (#1 tell)", cc.toFixed(2), cc > 0.5 ? "pass" : cc > 0.3 ? "watch" : "fail");

    // time floor
    var mn = secs.length ? Math.min.apply(null, secs) : 0;
    push("Minimum problem time", "sub-8s problems", mn.toFixed(1) + "s", mn >= CFG.MIN_SEC - 0.5 ? "pass" : "watch");

    // score floor + spread
    if (scores.length >= 2) {
      var mnS = Math.min.apply(null, scores);
      push("Minimum score", "floor breach", Math.round(mnS * 100) + "%", mnS >= CFG.FLOOR - 1e-9 ? "pass" : "fail");
      var sds = sd(scores);
      push("Score sd", "flat or wild profile", sds.toFixed(3), (sds >= 0.02 && sds <= 0.10) ? "pass" : "watch");
      var mxRun = 0, run = 0;
      scores.forEach(function (s) { if (s >= 0.999) { run++; mxRun = Math.max(mxRun, run); } else run = 0; });
      push("Longest perfect run", "too many 100%s", mxRun, mxRun <= 2 ? "pass" : "watch");
    }

    // warm-up ratio
    var warm = o.filter(function (x) { return x.i <= 3; }).map(function (x) { return x.totalSec; });
    var cruise = o.filter(function (x) { return x.i > 3; }).map(function (x) { return x.totalSec; });
    if (warm.length >= 2 && cruise.length >= 5) {
      var ratio = mean(warm) / Math.max(1, mean(cruise));
      push("Warm-up ratio", "no settling-in period", ratio.toFixed(2), ratio >= 1.05 ? "pass" : "watch");
    }

    // typo / unplanned resets
    var typos = state.obs.filter(function (x) { return x.typo; }).length;
    push("Unplanned resets", "typo rate too low", String(typos), typos >= 1 ? "pass" : "watch");

    // planned vs realized drift
    var drift = state.obs.filter(function (x) { return x.driftRatio != null; });
    if (drift.length >= 3) {
      var md = mean(drift.map(function (x) { return Math.abs(x.driftRatio); }));
      push("Planned vs realized drift", "plan detachment", Math.round(md * 100) + "%", md < 0.35 ? "pass" : "watch");
    }

    var fails = rows.filter(function (r) { return r.status === "fail"; }).length;
    var watches = rows.filter(function (r) { return r.status === "watch"; }).length;
    return { rows: rows, fails: fails, watches: watches };
  }

  function sessionSummary() {
    var plan = state.plan;
    var answered = Math.max(0, state.counter.i - 1);
    var elapsed = state.sessionStart ? (now() - state.sessionStart) / 1000 : 0;
    var obs = state.obs.filter(function (o) { return o.N === (plan ? plan.N : o.N); });
    var avg = obs.length ? obs.reduce(function (a, o) { return a + o.totalSec; }, 0) / obs.length : 0;
    return {
      N: plan ? plan.N : state.counter.n,
      answered: answered,
      elapsedSec: Math.round(elapsed),
      avgSec: Math.round(avg * 10) / 10,
      target: plan ? Math.round(plan.targetScore * 100) : null,
      plannedMisses: plan ? plan.misses : null,
      sessionKey: state.sessionKey
    };
  }

  function obsCsv() {
    var head = "i,N,skill,tier,complexity,stuck,totalSec,plannedSec,driftRatio,at\n";
    return head + state.obs.map(function (o) {
      return [o.i, o.N, JSON.stringify(o.skill), o.tier || "", o.c, o.stuck, o.totalSec.toFixed(2),
        (o.plannedSec == null ? "" : o.plannedSec.toFixed(2)),
        (o.driftRatio == null ? "" : o.driftRatio.toFixed(3)), new Date(o.at).toISOString()].join(",");
    }).join("\n");
  }

  function renderAudit(pane) {
    var a = computeAudit();
    var verdict = a.fails ? a.fails + " fail" : a.watches ? a.watches + " watch" : "all pass";
    var cls = a.fails ? "dlocal-fail" : a.watches ? "dlocal-watch" : "dlocal-pass";
    var sum = sessionSummary();

    pane.innerHTML =
      '<div class="dlocal-card"><h4>Session summary</h4>' +
      '<div class="dlocal-steps">N=' + sum.N + " · answered ~" + sum.answered +
      " · elapsed " + Math.floor(sum.elapsedSec / 60) + "m" + (sum.elapsedSec % 60) + "s" +
      " · avg " + sum.avgSec + "s/question" +
      (sum.target != null ? "\nplanned score " + sum.target + "% · planned misses " + sum.plannedMisses : "") +
      "\ngrade projection: honest number only — fill the ledger when the grade comes back" +
      "</div></div>" +
      '<div class="dlocal-card"><h4>Paranoia report</h4>' +
      '<div class="dlocal-sub">' + state.obs.length + " problems · " + state.ledger.length +
      ' assignments logged. Runs entirely locally.</div>' +
      '<div class="' + cls + '" style="margin-top:6px">verdict: ' + verdict + "</div></div>" +
      '<div class="dlocal-card"><table class="dlocal-tbl"><tr><th>TEST</th><th>VALUE</th><th>STATUS</th></tr>' +
      a.rows.map(function (r) {
        return "<tr><td>" + esc(r.name) + '<div class="dlocal-sub">' + esc(r.catches) + "</div></td>" +
          '<td style="font-family:ui-monospace,monospace">' + esc(r.val) + "</td>" +
          '<td class="dlocal-' + r.status + '">' + r.status + "</td></tr>";
      }).join("") +
      "</table></div>" +
      '<div class="dlocal-card"><h4>What this means</h4><div class="dlocal-sub">' +
      "corr(complexity, time) is the single most important line — a teacher's eye measures exactly this. " +
      "If it drops below 0.5, the timing has gone flat. If the score floor ever reads fail, the planner leaked.</div></div>" +
      '<button class="dlocal-btn" id="dlocal-resetobs">Clear observations</button>' +
      '<button class="dlocal-btn" id="dlocal-expcsv">Export observations CSV</button>' +
      '<button class="dlocal-btn" id="dlocal-expjson">Export session JSON</button>';

    hudQ("dlocal-expcsv").onclick = function () {
      downloadLocal("delta-local-obs-" + dateStr() + ".csv", obsCsv(), "text/csv");
    };
    hudQ("dlocal-expjson").onclick = function () {
      downloadLocal("delta-local-session-" + dateStr() + ".json", JSON.stringify({
        summary: sessionSummary(),
        plan: state.plan,
        obs: state.obs,
        ledger: state.ledger,
        calib: state.calib,
        residual: state.residual,
        brain: brainLabel(),
        audit: computeAudit()
      }, null, 1), "application/json");
    };
    hudQ("dlocal-resetobs").onclick = function () {
      state.obs = []; lsSet("dlocal_obs", []); renderAudit(pane);
    };
  }

  /* ======================================================================
   * PANEL (existing tabs, extended)
   * ==================================================================== */
  var TABS = ["session", "solve", "solver", "debug", "plan", "audit", "matrix", "blobs"];

  function activeTab() {
    TABS.forEach(function (t) {
      var pane = hudQ("dlocal-" + t);
      if (pane) pane.style.display = state.tab === t ? "block" : "none";
      var tab = hudQ("dlocal-tab-" + t);
      if (tab) tab.className = "dlocal-tab" + (state.tab === t ? " active" : "");
    });
    if (state.tab === "session") loadSessionView();
    if (state.tab === "solve") loadSolveView();
    if (state.tab === "solver") loadSolverView();
    if (state.tab === "debug") loadDebugView();
    if (state.tab === "plan") loadPlanView();
    if (state.tab === "audit") renderAudit(hudQ("dlocal-audit"));
    if (state.tab === "blobs") loadBlobView();
    if (state.tab === "matrix") loadMatrixView();
  }

  function setHtml(id, html) { var el = hudQ(id); if (el) el.innerHTML = html; }

  /* ---- crypto (unchanged from your build) ---- */
  function ensureCrypto() {
    if (window.CryptoJS) return Promise.resolve();
    return new Promise(function (res) {
      var s = document.createElement("script");
      s.src = "https://cdnjs.cloudflare.com/ajax/libs/crypto-js/4.1.1/crypto-js.min.js";
      /* v0.7.12: the node is removed as soon as the code has run, so the page
       * never carries a leftover <script src=cdn...> from us */
      var gone = function () { try { s.remove(); } catch (e) {} res(); };
      s.onload = gone;
      s.onerror = gone;
      setTimeout(gone, 8000);            // belt and braces
      (document.head || document.documentElement).appendChild(s);
    });
  }

  var AES_JSON_FORMAT = null;
  function getFormat() {
    if (AES_JSON_FORMAT) return AES_JSON_FORMAT;
    AES_JSON_FORMAT = {
      stringify: function (p) {
        var o = { ct: p.ciphertext.toString(CryptoJS.enc.Base64) };
        if (p.iv) o.iv = p.iv.toString();
        if (p.salt) o.s = p.salt.toString(); // v0.2.1 fix: was `p.s` (never set)
        return JSON.stringify(o);
      },
      parse: function (str) {
        var o = JSON.parse(str);
        var p = CryptoJS.lib.CipherParams.create({ ciphertext: CryptoJS.enc.Base64.parse(o.ct) });
        if (o.iv) p.iv = CryptoJS.enc.Hex.parse(o.iv);
        if (o.s) p.salt = CryptoJS.enc.Hex.parse(o.s); // v0.2.1 fix: was p.s — CipherParams reads .salt, so {ct,s} blobs never decrypted
        return p;
      }
    };
    return AES_JSON_FORMAT;
  }

  function plausibleAnswerText(t) {
    if (!t) return false;
    var trimmed = t.trim();
    if (trimmed.length < 1 || trimmed.length > 200000) return false;
    var printable = 0;
    for (var i = 0; i < Math.min(trimmed.length, 400); i++) {
      var c = trimmed.charCodeAt(i);
      if ((c >= 32 && c < 127) || c === 9 || c === 10) printable++;
    }
    return printable / Math.min(trimmed.length, 400) >= 0.85;
  }

  function tryDecryptAll(jsonText, rawText) {
    var results = [];
    var candidates = [];
    function addKey(v) {
      if (v == null) return;
      var s = String(v);
      if (s.length >= 1 && s.length <= 128 && candidates.indexOf(s) === -1) candidates.push(s);
    }
    [jsonText, rawText].forEach(function (src) {
      if (!src) return;
      var re = /"(_id|problem_id|problemId|id|guid|problemGuid|uid|classcode|teachercode|sk|skillCode|code|oid|korId|studentId|teacher_id|assignmentId|assignment_id|problemRecordId)"\s*:\s*("(?:[^"\\]|\\.)*"|\d+|\[[^\]]*\])/g;
      var m;
      while ((m = re.exec(src)) !== null) {
        try {
          var parsed = JSON.parse(m[2]);
          if (Array.isArray(parsed)) parsed.forEach(addKey); else addKey(parsed);
        } catch (e) { addKey(m[2]); }
      }
      var reNum = /"([A-Za-z_]+)"\s*:\s*(\d{1,15})([,}\s])/g;
      while ((m = reNum.exec(src)) !== null) addKey(m[2]);
    });

    var norm = rawText.replace(/\\"/g, '"').replace(/\\'/g, "'");
    var found = [];
    var marker = /"ct"/g, mm;
    while ((mm = marker.exec(norm)) !== null) {
      var open = mm.index;
      while (open >= 0 && norm[open] !== "{") open--;
      if (open < 0) continue;
      var close = norm.indexOf("}", mm.index);
      if (close === -1 || close - open > 4096) continue;
      var slice = norm.slice(open, close + 1);
      if (found.indexOf(slice) === -1) found.push(slice);
    }

    found.forEach(function (blobStr) {
      var parsedObj = safeParse(blobStr);
      if (!parsedObj || typeof parsedObj.ct !== "string") return;
      var decrypted = null, usedKey = null;
      for (var i = 0; i < candidates.length; i++) {
        try {
          var d = CryptoJS.AES.decrypt(blobStr, candidates[i], { format: getFormat() }).toString(CryptoJS.enc.Utf8);
          if (plausibleAnswerText(d)) { decrypted = d; usedKey = candidates[i]; break; }
        } catch (e) {}
      }
      results.push({ raw: blobStr, key: usedKey, plaintext: decrypted, json: safeParse(decrypted) });
    });
    return results;
  }

  function captureResponse(url, text, via) {
    if (!text || !url) {
      dbg("debug", "capture", "capture skipped (empty)", { url: String(url || "") });
      return;
    }
    var isDelta = url.indexOf("deltamath.com") !== -1;

    /* v0.7: record EVERY body the sniffer sees — url, size, shape and the
     * body itself (capped) — so a live session can be replayed later.
     * v0.7.12: `via` records the provenance (own sniffer vs main-world
     * bridge) so a replayed trace says where each payload came from. */
    dbg("info", "capture", "response captured", {
      url: String(url),
      size: String(text).length,
      deltamath: isDelta,
      via: via || "sniffer",
      head: String(text).slice(0, 240)
    });
    dbgBody(String(url), text, { deltamath: isDelta });

    /* v0.7.4: the platform's own extractor decides what happens with a
     * body. DeltaMath keeps its AES-blob path (the blob tab); the other
     * platforms run their own extractor. */
    if (isDelta) {
      if (!window.CryptoJS) {
        dbg("debug", "capture", "crypto not loaded yet — retrying after the library arrives", { url: String(url) });
        ensureCrypto().then(function () { captureResponse(url, text); });
        return;
      }
      captureDelta(url, text);
      return;
    }

    var adapter = adapterForUrl(url);
    if (adapter && typeof adapter.extract === "function") {
      try { adapter.extract(url, text); } catch (e) { log(adapter.name + " truth: " + e.message, "dlocal-warn"); }
      return;
    }

    // v0.3: run the per-platform truth extractors on every sniffed body
    runExtractors(url, text);
  }

  function captureDelta(url, text) {
    var responseJson = safeParse(text);
    try {
      var results = tryDecryptAll(responseJson ? JSON.stringify(responseJson) : text, text);
      dbg("debug", "capture", "blob scan done", {
        url: String(url), blobs: results.length,
        hits: results.filter(function (r) { return !!r.plaintext; }).length
      });
      results.forEach(function (r) {
        if (state.blobs.some(function (b) { return b.raw === r.raw; })) return;
        state.blobs.push(r);
        if (r.plaintext) log("Decrypt hit (key=" + String(r.key).slice(0, 24) + ")", "dlocal-ok");
      });
      if (state.blobs.length) loadBlobView();
    } catch (e) { log("capture error: " + e.message, "dlocal-err"); }

    // v0.4: the DeltaMath assignment payload IS the local truth
    try { deltaExtract(url, text); } catch (e) { log("deltamath truth: " + e.message, "dlocal-warn"); }
  }

  /* v0.5 M1: the app's own Authorization header is the freshest token
   * (localStorage.id_token is a stale cache the SPA never re-reads for
   * API calls). Harvest it from the page's outbound deltamath requests —
   * memory only, never persisted. */
  function harvestBearer(url, auth) {
    try {
      if (!url || String(url).indexOf("deltamath.com") === -1) return;
      if (!auth) return;
      var m = String(auth).match(/^Bearer\s+(\S.{20,})$/i);
      if (!m) return;
      state.bearer = m[1];
      /* the token itself is never recorded — only that it arrived */
      dbg("debug", "auth", "bearer harvested from the page's own request", {
        url: String(url).slice(0, 200), length: String(m[1]).length
      });
      if (!state.bearerLogged) {
        state.bearerLogged = true;
        log("Bearer harvested from the page's own request (memory only).", "dlocal-ok");
      }
    } catch (e) {}
  }
  function authFromHeaders(h) {
    if (!h) return null;
    try {
      if (typeof h.get === "function") return h.get("Authorization") || h.get("authorization");
      if (Array.isArray(h)) {
        for (var i = 0; i < h.length; i++) {
          if (String(h[i][0]).toLowerCase() === "authorization") return h[i][1];
        }
        return null;
      }
      if (typeof h === "object") return h.Authorization || h.authorization || null;
    } catch (e) {}
    return null;
  }

  /* v0.6: the MAIN-world bridge. Content scripts live in an isolated world
   * — the isolated fetch/XHR patch only ever saw OUR OWN requests, so the
   * app's problemByAssignment traffic flowed past us untouched (that is why
   * payload capture needed the fetch button). extension/sniffer-main.js
   * runs in the page's world, mirrors every response body over
   * window.postMessage, and this listener feeds it to the same pipeline.
   * Guards: same window + same origin, so a foreign frame or another tab
   * cannot inject payloads. */
  /* v0.7.5: the probe channel. The page's own state (window.gon, the Vue
   * instances, the inline scripts) lives in the MAIN world — the isolated
   * world cannot see those JavaScript globals. The MAIN bridge answers a
   * probe request with a dump of them, so the extractor can be written
   * against the real shape instead of a guess. Same window + same origin,
   * so a foreign frame cannot inject a result. */
  var BRIDGE_PROBES = {};

  function requestWorldDump(timeoutMs) {
    return new Promise(function (resolve) {
      var id = "p" + now() + "-" + Math.random().toString(36).slice(2, 8);
      var done = false;
      var finish = function (world) {
        if (done) return;
        done = true;
        try { delete BRIDGE_PROBES[id]; } catch (e) {}
        resolve(world || null);
      };
      BRIDGE_PROBES[id] = finish;
      try {
        window.postMessage({ __dlocal: "probe-request", id: id }, window.location.origin);
      } catch (e) { finish(null); }
      setTimeout(function () { finish(null); }, timeoutMs || 2500);
    });
  }

  /* v0.7.12: which URLs a mirrored bridge message may claim. The MAIN-world
   * wrapper only ever mirrors the page's own requests, so anything outside
   * the platform hosts (or loopback) is not our traffic — dropping it shrinks
   * the surface a page script can inject into the truth pipeline. */
  function bridgeUrlAllowed(url) {
    var u = String(url || "");
    if (!u) return false;
    if (u.indexOf("127.0.0.1") !== -1 || u.indexOf("localhost") !== -1) return true;
    return /https?:\/\/[^/]*\b(deltamath\.com|zearn\.org|khanacademy\.org|edpuzzle\.com|wayground\.com|quizizz\.com)\//i.test(u);
  }

  function installMainBridge() {
    if (window.__dlocalMainBridge) return;
    window.__dlocalMainBridge = true;
    /* session id for the bridge: generated HERE (isolated world), handed to
     * the MAIN-world script, echoed back on every mirrored message. It
     * defeats replay/foreign-window messages. It CANNOT authenticate against
     * a script already in the page world — nothing in the MAIN world is
     * secret — and the header of 80_sniffer_main.js says so. */
    try {
      state.bridgeSid = "d" + Math.random().toString(36).slice(2) + Date.now().toString(36);
      window.postMessage({ __dlocal: "hello", sid: state.bridgeSid }, location.origin);
    } catch (e) {}
    function onBridgeMessage(e) {
        try {
          var d = e.data;
          if (!d || (d.__dlocal !== "net" && d.__dlocal !== "probe-result")) return;
          if (e.source !== window || e.origin !== location.origin) {
            dbg("warn", "bridge", "postMessage rejected (foreign source/origin)", {
              origin: String(e.origin), sameWindow: e.source === window
            });
            return;
          }
          if (d.__dlocal === "probe-result") {
            var cb = BRIDGE_PROBES[String(d.id || "")];
            if (cb) cb(d.world || null);
            return;
          }
          /* v0.7.12: require our session id (anti-replay) */
          if (!state.bridgeSid || d.sid !== state.bridgeSid) {
            dbg("warn", "bridge", "bridge message dropped (no matching session id)", {
              url: String(d.url || "").slice(0, 120)
            });
            return;
          }
          /* v0.7.12: only platform-shaped URLs enter the pipeline */
          if (!bridgeUrlAllowed(d.url)) {
            dbg("warn", "bridge", "bridge message dropped (url outside the platform hosts)", {
              url: String(d.url || "").slice(0, 120)
            });
            return;
          }
          /* v0.7.12: the MAIN world sees the app's own request headers — this
           * is where the FRESH bearer token actually comes from (the
           * isolated-world fetch patch never sees the page's calls) */
          if (d.auth) {
            try { harvestBearer(d.url, d.auth); } catch (e) {}
          }
          dbg("debug", "bridge", "body mirrored from the page's world", {
            url: String(d.url || ""), size: d.body ? String(d.body).length : 0,
            hasAuth: !!d.auth
          });
          captureResponse(d.url, d.body, "main-bridge");
        } catch (err) {
          dbg("error", "bridge", "postMessage handler failed", { error: String(err && err.message || err) });
        }
    }
    try {
      window.addEventListener("message", onBridgeMessage);
      dbg("info", "bridge", "main-world bridge installed");
    } catch (e) {}
    /* test hook (non-enumerable via hideHooks): JSDOM's vm sandbox cannot
     * call window.addEventListener, so the tests drive the handler directly */
    try { window.__dlocalBridgeMsg = onBridgeMessage; } catch (e) {}
  }

  function patchFetch() {
    if (window.__dlocalPatched) return;
    window.__dlocalPatched = true;

    var origFetch = window.fetch;
    window.fetch = function () {
      var args = arguments;
      var url = (args[0] && args[0].url) || args[0];
      var method = (args[1] && args[1].method) || "GET";
      var t0 = now();
      try { harvestBearer(url, authFromHeaders(args[1] && args[1].headers)); } catch (e) {}
      dbg("debug", "net", "fetch ->", { method: method, url: String(url) });
      return origFetch.apply(window, arguments).then(function (resp) {
        dbg("debug", "net", "fetch <-", {
          method: method, url: String(url),
          status: resp ? resp.status : null, ms: now() - t0
        });
        try { resp.clone().text().then(function (t) { captureResponse(String(url), t); }).catch(function () {}); } catch (e) {}
        return resp;
      }).catch(function (e) {
        dbg("warn", "net", "fetch failed", {
          method: method, url: String(url), ms: now() - t0,
          error: String((e && e.message) || e)
        });
        throw e;
      });
    };

    var origOpen = XMLHttpRequest.prototype.open;
    var origSend = XMLHttpRequest.prototype.send;
    var origSetHeader = XMLHttpRequest.prototype.setRequestHeader;
    XMLHttpRequest.prototype.open = function (method, url) {
      this.__dlocalUrl = url;
      this.__dlocalMethod = method;
      return origOpen.apply(this, arguments);
    };
    XMLHttpRequest.prototype.setRequestHeader = function (k, v) {
      if (String(k).toLowerCase() === "authorization") this.__dlocalAuth = v;
      return origSetHeader.apply(this, arguments);
    };
    XMLHttpRequest.prototype.send = function () {
      var xhr = this;
      var t0 = now();
      try { harvestBearer(xhr.__dlocalUrl, xhr.__dlocalAuth); } catch (e) {}
      dbg("debug", "net", "xhr ->", { method: xhr.__dlocalMethod || "GET", url: String(xhr.__dlocalUrl) });
      xhr.addEventListener("load", function () {
        dbg("debug", "net", "xhr <-", {
          method: xhr.__dlocalMethod || "GET", url: String(xhr.__dlocalUrl),
          status: xhr.status, ms: now() - t0
        });
        try { captureResponse(String(xhr.__dlocalUrl), xhr.responseText); } catch (e) {}
      });
      xhr.addEventListener("error", function () {
        dbg("warn", "net", "xhr failed", { url: String(xhr.__dlocalUrl), ms: now() - t0 });
      });
      return origSend.apply(this, arguments);
    };
    log("Network sniffer installed (fetch + XHR).", "dlocal-ok");
    dbg("info", "net", "fetch + XHR sniffer installed");
  }

  /* v0.6: main-world bridge. The sniffer-main.js content script runs in the
   * page's main world and mirrors every fetch/XHR response to this isolated
   * world via window.postMessage. Listen for those messages and feed them
   * into the normal capture pipeline. The listener lives in
   * installMainBridge() — registering it twice would capture every response
   * twice, and the unguarded copy used to crash the test harness. */
  installMainBridge();

  /* ======================================================================
   * ADAPTERS (v0.3) — one hook per platform, else the generic adapter
   * (LLM on the visible question text). Detection = hostname suffix match.
   * Truth pipeline: local facts beat the LLM; the LLM only runs when no
   * local fact exists for the current question.
   *
   * v0.7.4: the contract grew so a second platform could plug in without
   * touching the shared code:
   *   extract(url, text)  — the platform's own extractor, called with every
   *                         sniffed body of that platform's host
   *   scan()              — a passive client-side read (no network!) for
   *                         platforms that ship the answers in the page
   *   fetchTruth(ctx)     — ask the platform for a payload (DeltaMath only)
   *   hasFetch/hasReveal — which HUD buttons make sense there
   * ==================================================================== */
  var ADAPTERS = [];

  function registerAdapter(a) {
    a.detectHost = function () {
      var host = location.hostname.replace(/^www\./, "");
      return a.hosts.some(function (h) { return host === h || host.endsWith("." + h) || host.indexOf(h) !== -1; });
    };
    if (a.extract === undefined) a.extract = null;
    if (a.probe === undefined) a.probe = null;
    if (a.scan === undefined) a.scan = null;
    if (a.fetchTruth === undefined) a.fetchTruth = null;
    if (a.hasFetch === undefined) a.hasFetch = false;
    if (a.hasReveal === undefined) a.hasReveal = false;
    ADAPTERS.push(a);
    return a;
  }

  /* full counter derivation suitable for page-driven numbers */
  function defaultCounter() { return findCounter(); }

  /* ---- DeltaMath: the live student API carries the platform's own answer ---- */
  var AD_DELTA = registerAdapter({
    id: "deltamath", name: "DeltaMath",
    hosts: ["deltamath.com"],
    truthMode: "student API payload (problemByAssignment / check_answer)",
    prompts: [],
    extract: deltaExtract,
    fetchTruth: function (ctx) { return deltaFetchProblem(ctx); },
    hasFetch: true,
    hasReveal: true,
    counterFn: function () { return deltaCounter() || defaultCounter(); },
    onDetect: function () {
      // populate state.classes in the background so the card can show
      // real question numbers and target the right skill when fetching
      if (!state.classes.length && getSessionUser()) {
        loadAssignments().then(function (classes) {
          state.classes = classes;
          /* the first counter on a cold page came from the DOM fallback;
             re-run the session logic now that the platform numbers exist */
          if (typeof onPageChange === "function") { try { onPageChange(); } catch (e) {} }
        }).catch(function (e) {});
      }
    },
    currentTruth: function (counter) { return deltaCurrentTruth(counter); },
    currentProblem: function () { return (state.dm && state.dm.problem) || null; }
  });

  /* ---- Zearn Math: the answers live in the student's own page -------------
   * The Tower of Power and the Learning Lab hand the correct values to the
   * Vue component (correctVals / correctAnswers / correctPoints). We read
   * them where they are: no request of our own, no write, nothing in the
   * platform's log that the student did not do. */
  var AD_ZEARN = registerAdapter({
    id: "zearn", name: "Zearn Math",
    hosts: ["zearn.org"],
    truthMode: "the platform's own responses (the task asset the page loads, the result it posts)",
    prompts: [".task-group", "#tower-of-power", "#learning-lab", "#guided-practice"],
    extract: zearnExtract,
    probe: zearnProbe,
    scan: zearnScan,
    readPrompt: zearnReadPrompt,
    hasFetch: false,
    hasReveal: false,
    counterFn: function () { return zearnCounter() || defaultCounter(); },
    currentTruth: function (counter) { return zearnCurrentTruth(counter); },
    currentProblem: function () {
      var z = state.zearn || {};
      return z.task ? zearnProblem(z.task) : null;
    }
  });

  /* ---- Khan Academy: client ships correct answers (network payloads + Redux store) ---- */
  var AD_KHAN = registerAdapter({
    id: "khan", name: "Khan Academy",
    hosts: ["khanacademy.org"],
    truthMode: "client-side item payloads + store scan",
    prompts: [
      '[class*="task-page"]', '[data-testid*="perseus"]',
      "[class*='perseus-widget-container']--is-frontmost"
    ],
    counterFn: defaultCounter,
    onDetect: function () {
      // store scan a few times so late hydration is caught
      [400, 1500, 4000].forEach(function (d) { setTimeout(function () { try { if (!truthsFor("khan").length) scanKhanStore(); } catch (e) {} }, d); });
    },
    currentTruth: function (counter) {
      var m = matchTruth("khan", state.prompt && state.prompt.text);
      if (m) return m;
      // index fallback: per-question items arrive one-per-page, order matches
      var list = truthsFor("khan").filter(function (t) { return t.answers.length; });
      if (list.length && counter && counter.i >= 1 && counter.i <= list.length) {
        return { truth: list[counter.i - 1], score: 0.45 };
      }
      return null;
    }
  });

  /* ---- Edpuzzle: your own session reads /api/media/{id} (has isCorrect) ---- */
  var AD_EDPUZZLE = registerAdapter({
    id: "edpuzzle", name: "Edpuzzle",
    hosts: ["edpuzzle.com"],
    truthMode: "own-session media API",
    prompts: [],
    counterFn: defaultCounter,
    onDetect: function () { refreshEdpuzzle(); },
    onFocusGuard: function () { paintFocusBadge(); },
    currentTruth: function (counter) { return edpTruth(counter); }
  });

  /* ---- Wayground/Quizizz: live-game payloads snuffed from the page session ---- */
  var AD_WAYGROUND = registerAdapter({
    id: "wayground", name: "Wayground / Quizizz",
    hosts: ["wayground.com", "quizizz.com"],
    truthMode: "network payloads + LLM for open questions",
    prompts: [],
    counterFn: defaultCounter,
    onDetect: function () {
      // anti-cheat in live sessions: probe, then (with human-in-loop badge) guard
      if (S.focusGuardAuto === undefined) S.focusGuardAuto = true;
    },
    onFocusGuard: function () { paintFocusBadge(); },
    currentTruth: function (counter) { return matchTruthy("wayground", counter); }
  });

  /* ---- generic fallback: LLM on the visible question (any site) ---- */
  var AD_GENERIC = registerAdapter({
    id: "generic", name: "Generic (LLM only)",
    hosts: [],
    truthMode: "LLM on visible text",
    prompts: [],
    counterFn: defaultCounter,
    currentTruth: function () { return null; }
  });

  function matchTruthy(id, counter) { return matchTruth(id, state.prompt && state.prompt.text); }

  /* order-based fallback for adapters with an ordered fetched list */
  function edpTruth(counter) {
    var m = matchTruthy("edpuzzle");
    if (m) return m;
    var list = truthsFor("edpuzzle").filter(function (t) { return t.answers.length; })
      .sort(function (a, b) { return (a.order || 0) - (b.order || 0); });
    if (list.length && counter && counter.i >= 1 && counter.i <= list.length) {
      return { truth: list[counter.i - 1], score: 0.45 };
    }
    return null;
  }

  function refreshEdpuzzle() {
    var m = location.href.match(/\/assignments\/([a-f0-9]{1,30})/);
    if (!m) return Promise.resolve(0);
    var assignmentId = m[1];
    var apiKeyHeaders = {};
    var assignmentUrl = "https://edpuzzle.com/api/v3/assignments/" + assignmentId;
    return fetch(assignmentUrl, { credentials: "include" }).then(function (r) {
      if (r.ok) return r.json();
      // "new"-style assignment API
      return fetch("https://edpuzzle.com/api/v3/users/me", { credentials: "include" })
        .then(function (r2) { return r2.json(); })
        .then(function (me) {
          var u = me && me._id;
          if (!u) throw new Error("edpuzzle: no user id");
          return fetch("https://edpuzzle.com/api/v3/learning/assignments/" + assignmentId + "/users/" + u, { credentials: "include" })
            .then(function (r3) { if (!r3.ok) throw new Error("edpuzzle: HTTP " + r3.status); return r3.json(); });
        });
    }).then(function (assignment) {
      var mediaId = null, attachmentId = null;
      try {
        var q = location.href.match(/[?&]attachmentId=([^&]*)/);
        if (q) attachmentId = q[1];
        if (assignment.teacherAssignments && assignment.teacherAssignments[0]) {
          mediaId = assignment.teacherAssignments[0].contentId;
        } else if (assignment.assignment && Array.isArray(assignment.assignment.attachments)) {
          var at = assignment.assignment.attachments.filter(function (x) { return attachmentId == null || x.id == attachmentId; })[0];
          if (at) mediaId = at.contentId;
        }
      } catch (e) {}
      if (!mediaId) throw new Error("edpuzzle: could not infer media id");
      return fetch("https://edpuzzle.com/api/media/" + mediaId, { credentials: "include" });
    }).then(function (r) { return r.json(); }).then(function (media) {
      var body = JSON.stringify(media); // routes through the normal extractor
      return edpuzzleExtract("https://edpuzzle.com/api/media/" + mediaId, body) || 0;
    }).catch(function (e) {
      log("Edpuzzle adapter: " + e.message, "dlocal-warn");
    });
  }

  function detectAdapter() {
    var found = ADAPTERS.filter(function (a) { return a.hosts.length && a.detectHost(); });
    return found[0] || AD_GENERIC;
  }

  /* v0.7.4: which adapter owns this URL? Used by the sniffer to route a
   * body to the right extractor without a hardcoded platform check. */
  function adapterForUrl(url) {
    var host = "";
    try {
      var m = String(url || "").match(/^[a-z]+:\/\/([^/:?#]+)/i);
      host = m ? m[1].toLowerCase().replace(/^www\./, "") : "";
    } catch (e) {}
    if (!host) return null;
    for (var i = 0; i < ADAPTERS.length; i++) {
      var a = ADAPTERS[i];
      if (!a.hosts || !a.hosts.length) continue;
      for (var j = 0; j < a.hosts.length; j++) {
        var h = String(a.hosts[j]).toLowerCase();
        if (host === h || host.endsWith("." + h)) return a;
      }
    }
    return null;
  }

  /* apply adapter prompt selectors to the reader when it first activates */
  function applyAdapterSelectors(a) {
    if (a && a.prompts && a.prompts.length) {
      a.prompts.forEach(function (s) {
        if (PROMPT_SELECTORS.indexOf(s) === -1) PROMPT_SELECTORS.unshift(s);
      });
    }
  }

  /* ---- session tab (unchanged) ---- */
  function getSessionUser() {
    try { var s = localStorage.getItem("user"); return s ? JSON.parse(s) : null; }
    catch (e) { return null; }
  }
  function fetchDeltamath(path) {
    return fetch("https://www.deltamath.com" + path, { credentials: "include" })
      .then(function (r) { if (!r.ok) throw new Error("HTTP " + r.status + " for " + path); return r; });
  }

  function loadAssignments() {
    var u = getSessionUser();
    if (!u || !u._id) return Promise.reject(new Error("Not logged into DeltaMath (no localStorage.user)"));
    var assignments = null;
    return fetchDeltamath("/api/student/data/assignments/?rId=" + encodeURIComponent(u._id))
      .then(function (r) { return r.json(); })
      .then(function (j) {
        /* the live response wraps the per-section map:
           {assignments: {sectionId: [{ta, sa}, ...]}, problems: {...}} */
        assignments = (j && j.assignments) ? j.assignments : j;
        return fetchDeltamath("/api/student/data/sections?rId=" + encodeURIComponent(u._id));
      })
      .then(function (r) { return r.json(); })
      .then(function (secJson) {
        var classes = {};
        Object.keys(assignments).forEach(function (teacherId) {
          var items = assignments[teacherId];
          if (!Array.isArray(items)) return;
          var sec = (secJson || []).find(function (s) { return s._id == teacherId; });
          var name = sec ? (sec.name + " - " + sec.teacherNames) : ("teacher " + teacherId);
          items.forEach(function (it) {
            var skills = Object.keys(it.ta.skills || {}).map(function (code) {
              var s = it.ta.skills[code];
              return {
                skillCode: code,
                uid: s.uid || null,
                skillcode: s.skillcode || null,
                id: s.uid, name: s.name,
                required: s.required, solved: s.solvedProblems,
                attempts: s.attempts != null ? s.attempts : null,
                maxProblems: s.maxProblems != null ? s.maxProblems : null,
                problem_id: s.problem_id || null, type: s.type || null
              };
            });
            (classes[name] = classes[name] || []).push({
              name: it.ta.name, type: it.ta.type,
              isTest: !!it.ta.is_test,
              showSolutions: it.ta.show_solutions,
              taId: it.ta._id,
              lastEdit: it.ta.last_edit || 0,
              sectionId: teacherId, teacherCode: it.ta.teachercode, skills: skills,
              due: (it.sa && it.sa.dueDate && it.sa.dueDate.date) || null
            });
          });
        });
        return Object.keys(classes).map(function (k) { return { className: k, assignments: classes[k] }; });
      });
  }

  function loadSessionView() {
    var pane = hudQ("dlocal-session");
    if (!pane) return;
    /* v0.7.4: only DeltaMath has an assignment list to read. The other
     * platforms carry everything in the open page — say so instead of
     * pretending nobody is logged in. */
    var adapter = state.rsa;
    if (adapter && adapter.id && adapter.id !== "deltamath") {
      pane.innerHTML = '<div class="dlocal-card"><b>' + esc(adapter.name) + "</b>" +
        '<div class="dlocal-sub">' + esc(adapter.truthMode || "the open page carries everything") +
        " — no assignment list needed here: the open page is the context.</div></div>";
      return;
    }
    var u = getSessionUser();
    if (!u) {
      pane.innerHTML = '<div class="dlocal-card"><b>Not logged in.</b><div class="dlocal-sub">Open DeltaMath and log in first.</div></div>';
      return;
    }
    if (state.classes.length) return renderClasses(pane);
    pane.innerHTML = '<div class="dlocal-card">Loading your classes locally…</div>';
    loadAssignments().then(function (classes) {
      state.classes = classes;
      renderClasses(pane);
      log("Loaded " + classes.reduce(function (a, c) { return a + c.assignments.length; }, 0) + " assignments (local only).", "dlocal-ok");
    }).catch(function (e) {
      pane.innerHTML = '<div class="dlocal-card dlocal-err">Error: ' + esc(e.message) + "</div>";
    });
  }

  function renderClasses(pane) {
    var total = state.classes.reduce(function (a, c) { return a + c.assignments.length; }, 0);
    var html = '<div class="dlocal-card"><h4>Signed in (local)</h4><div class="dlocal-sub">' +
      total + " assignments across " + state.classes.length + " classes. Nothing uploaded.</div></div>";
    state.classes.forEach(function (c, ci) {
      html += '<div class="dlocal-card"><h4>' + esc(c.className) + "</h4>";
      c.assignments.forEach(function (a, ai) {
        html += '<button class="dlocal-btn" data-class="' + ci + '" data-assign="' + ai + '">' +
          esc(a.name) + " <span class='dlocal-sub'>(" + a.skills.length + " skills)</span></button>";
        html += '<div id="dlocal-a-' + ci + "-" + ai + '" style="display:none">' +
          a.skills.map(function (s, si) {
            return '<button class="dlocal-btn" style="background:#10151f;text-align:left;padding-left:14px" data-class="' + ci +
              '" data-assign="' + ai + '" data-skill="' + si + '">▸ ' + esc(s.name) +
              " <span class='dlocal-sub'>(" + (s.solved || 0) + " solved)</span></button>" +
              '<div id="dlocal-sk-' + ci + "-" + ai + "-" + si + '" class="dlocal-sub" style="padding:2px 0 8px 18px"></div>';
          }).join("") + "</div>";
      });
      html += "</div>";
    });
    pane.innerHTML = html;
    pane.querySelectorAll("[data-class]").forEach(function (btn) {
      btn.onclick = function () {
        if (btn.hasAttribute("data-skill")) {
          var c = state.classes[+btn.getAttribute("data-class")];
          var a = c.assignments[+btn.getAttribute("data-assign")];
          var si = btn.getAttribute("data-skill");
          var s = a.skills[+si];
          state.solveSkill = {
            className: c.className, assignment: a, skill: s,
            taId: a.taId, skillCode: s.skillCode
          };
          var out = hudQ("dlocal-sk-" + btn.getAttribute("data-class") + "-" + btn.getAttribute("data-assign") + "-" + si);
          if (out) out.textContent = "asking DeltaMath for this problem…";
          deltaFetchNow({ taId: a.taId, sk: s.skillCode, lastEdit: a.lastEdit, skillcode: s.skillcode }).then(function (truth) {
            if (!out) return;
            if (!truth) {
              out.textContent = "DeltaMath did not return a problem for this skill.";
              return;
            }
            if (truth.answers && truth.answers.length) {
              var ans = truth.answers.map(function (x) { return x.text; }).join(" · ");
              var sol = (truth.solution || []).slice(0, 4).join("\n");
              out.innerHTML = "<b>answer:</b> " + esc(ans) +
                (truth.source === "reveal" ? " (revealed)" : "") +
                (sol ? "\n<div class='dlocal-steps'>" + esc(sol) + "</div>" : "");
            } else {
              out.textContent = "the platform has not released the answer for this problem yet — it is sent once the problem is finished.";
            }
            renderHud();
          });
        } else {
          var el = hudQ("dlocal-a-" + btn.getAttribute("data-class") + "-" + btn.getAttribute("data-assign"));
          if (el) el.style.display = el.style.display === "none" ? "block" : "none";
        }
      };
    });
  }

  /* ---- blobs tab (unchanged) ---- */
  function loadBlobView() {
    var pane = hudQ("dlocal-blobs");
    if (!pane) return;
    pane.innerHTML = '<div class="dlocal-card"><h4>Captured AES blobs</h4>' +
      '<div class="dlocal-sub">Every DeltaMath API response is inspected locally for encrypted answer blobs. Decryption happens in your tab.</div></div>' +
      state.blobs.map(function (b) {
        var pretty = b.json ? JSON.stringify(b.json, null, 1) : (b.plaintext || "");
        if (pretty.length > 2000) pretty = pretty.slice(0, 2000) + " …";
        return '<div class="dlocal-card"><h4>' + (b.plaintext ? "Decrypted ✅" : "Locked ⚠") + "</h4>" +
          '<div class="dlocal-sub">' + (b.key ? "key: " + esc(String(b.key)) : "no key candidate matched") + "</div>" +
          '<div class="' + (b.plaintext ? "dlocal-steps" : "dlocal-sub") + '">' + esc(pretty) + "</div></div>";
      }).join("") + (state.blobs.length ? "" : "<div class='dlocal-card'>No data captured yet.</div>");
  }

  /* ---- brain tab (v0.4): the local model's three jobs + the optional
   * School Cheats bridge. The brain never produces the correct answer. ---- */
  function loadSolveView() {
    var pane = hudQ("dlocal-solve");
    if (!pane) return;
    var c = brainCfg();
    var models = (state.brainModels || []).slice(0, 12);

    pane.innerHTML =
      '<div class="dlocal-card"><h4>Brain — optional</h4><div class="dlocal-sub">' +
      "Everything works without a model. The correct answer comes from the platform's own local payload, " +
      "the wrong answer for a planned miss comes from local algorithms, and Learn builds the explanation " +
      "from the platform's own worked solution. " +
      "A local model, when one is reachable, only polishes the complexity label, the wrong answer and the explanation." +
      "</div></div>" +

      '<div class="dlocal-card"><h4>Provider</h4>' +
      '<label class="dlocal-label">endpoint</label>' +
      '<select class="dlocal-in" id="dlocal-brain-provider">' +
        ["omni", "ollama", "custom"].map(function (p) {
          var label = p + (BRAIN_PRESETS[p] ? " — " + BRAIN_PRESETS[p].label : "");
          return '<option value="' + p + '"' + (c.provider === p ? " selected" : "") + ">" + label + "</option>";
        }).join("") +
      "</select>" +
      '<label class="dlocal-label">base URL (OpenAI-compatible)</label>' +
      '<input class="dlocal-in" id="dlocal-brain-url" value="' + esc(c.baseUrl) + '" placeholder="' + esc(brainPreset().baseUrl) + '">' +
      '<label class="dlocal-label">reasoner model (wrong answers + Learn)</label>' +
      '<input class="dlocal-in" id="dlocal-brain-reasoner" value="' + esc(c.reasonerModel) + '" placeholder="' + esc(brainPreset().reasoner) + '">' +
      '<label class="dlocal-label">classifier model (complexity only)</label>' +
      '<input class="dlocal-in" id="dlocal-brain-classifier" value="' + esc(c.classifierModel) + '" placeholder="' + esc(brainPreset().classifier) + '">' +
      '<label class="dlocal-label">api key — only for gateways that demand one (loopback usually does not)</label>' +
      '<input class="dlocal-in" id="dlocal-brain-key" type="password" value="' + esc(c.key) + '">' +
      '<label class="dlocal-label">student grade — difficulty is rated from this seat: an undergrad finds 10th-grade work easy, a 10th grader usually does not</label>' +
      '<select class="dlocal-in" id="dlocal-brain-grade">' +
        BRAIN_GRADES.map(function (g) {
          return '<option value="' + g + '"' + (c.grade === g ? " selected" : "") + ">" +
                 (g === "undergrad" ? "undergraduate" : g + " grade") + "</option>";
        }).join("") +
      "</select>" +
      '<div class="dlocal-row"><span class="dlocal-toggle' + (c.enabled ? " on" : "") + '" id="dlocal-tg-brain"><i></i></span><span>use a local model when reachable</span></div>' +
      '<div class="dlocal-row"><span class="dlocal-toggle' + (c.classify ? " on" : "") + '" id="dlocal-tg-classify"><i></i></span><span>let the tiny classifier refine the complexity label</span></div>' +
      '<button class="dlocal-btn" id="dlocal-brain-save">Save brain settings</button>' +
      '<button class="dlocal-btn primary" id="dlocal-brain-probe">Check the endpoint (/v1/models)</button>' +
      '<div class="dlocal-card"><h4>Endpoint</h4><div class="dlocal-sub">' + esc(brainLabel()) + "</div>" +
      '<div class="dlocal-steps" id="dlocal-brain-models">' +
      (models.length ? models.join("\n") : (state.brainStatus ? (state.brainStatus.error || "not checked yet") : "not checked yet")) +
      "</div></div></div>" +

      '<div class="dlocal-card"><h4>Roles</h4><table class="dlocal-tbl">' +
      "<tr><th>ROLE</th><th>WITHOUT A MODEL</th><th>WITH A MODEL</th></tr>" +
      "<tr><td>complexity</td><td>feature score</td><td>refined label</td></tr>" +
      "<tr><td>wrong answer</td><td>local algorithm</td><td>natural mistake</td></tr>" +
      "<tr><td>learn</td><td>platform solution</td><td>teacher wording</td></tr>" +
      "<tr><td>answer</td><td>platform payload</td><td>never</td></tr>" +
      "</table></div>" +

      '<div class="dlocal-card"><h4>School Cheats bridge</h4>' +
      '<div class="dlocal-sub">Optional. Off by default. Uses your own DeltaMath storage key; the ' +
      "session token is kept in memory only and never written to disk. status: " + esc(scStatusText()) + "</div>" +
      '<label class="dlocal-label">storage key</label>' +
      '<input class="dlocal-in" id="dlocal-sc-key" type="password" value="' + esc(scConfig().storageKey) + '">' +
      '<div class="dlocal-row"><span class="dlocal-toggle' + (scConfig().enabled ? " on" : "") + '" id="dlocal-tg-sc"><i></i></span><span>enable the bridge</span></div>' +
      '<button class="dlocal-btn" id="dlocal-sc-login">Log in (memory only)</button>' +
      '<button class="dlocal-btn" id="dlocal-sc-fetch">Fetch answer for this problem</button>' +
      "</div>" +

      '<div class="dlocal-card"><h4>Local truth</h4><div class="dlocal-sub">' +
      (state.dm && state.dm.last
        ? esc(state.dm.last.source) + " · problem " + esc(String(state.dm.last.problemId || "?")) +
          " · answer: " + esc(state.dm.last.answers && state.dm.last.answers.length ? state.dm.last.answers[0].text : "(none yet)") +
          ((state.dm.last.solution || []).length ? "\n\n" + esc(state.dm.last.solution.slice(0, 6).join("\n")) : "")
        : "nothing captured yet") +
      "</div></div>";

    var tgBrain = hudQ("dlocal-tg-brain");
    if (tgBrain) tgBrain.onclick = function () {
      this.classList.toggle("on");
      S.brain.enabled = this.classList.contains("on");
      saveSettings();
    };
    var tgClassify = hudQ("dlocal-tg-classify");
    if (tgClassify) tgClassify.onclick = function () {
      this.classList.toggle("on");
      S.brain.classifier = this.classList.contains("on");
      saveSettings();
    };
    var tgSc = hudQ("dlocal-tg-sc");
    if (tgSc) tgSc.onclick = function () {
      this.classList.toggle("on");
      S.scBridge.enabled = this.classList.contains("on");
      saveSettings();
      log("SC bridge " + (S.scBridge.enabled ? "enabled" : "disabled"), "dlocal-warn");
    };

    hudQ("dlocal-brain-save").onclick = function () {
      S.brain.provider = hudQ("dlocal-brain-provider").value;
      S.brain.baseUrl = hudQ("dlocal-brain-url").value.trim();
      S.brain.reasonerModel = hudQ("dlocal-brain-reasoner").value.trim();
      S.brain.classifierModel = hudQ("dlocal-brain-classifier").value.trim();
      S.brain.key = hudQ("dlocal-brain-key").value.trim();
      S.brain.grade = hudQ("dlocal-brain-grade").value;
      /* from now on the machine's packaged defaults do not override this */
      S.brain.customized = true;
      saveSettings();
      log("Brain settings saved locally (grade: " + S.brain.grade + ").", "dlocal-ok");
      loadSolveView();
    };

    hudQ("dlocal-brain-probe").onclick = function () {
      var out = hudQ("dlocal-brain-models");
      out.textContent = "probing…";
      brainProbe().then(function (ids) {
        out.textContent = ids.length ? ids.join("\n") : "endpoint returned no models";
      }).catch(function (e) {
        out.textContent = "probe failed: " + e.message;
      });
    };

    hudQ("dlocal-sc-login").onclick = function () {
      S.scBridge.storageKey = hudQ("dlocal-sc-key").value.trim();
      saveSettings();
      scLogin().then(function () { loadSolveView(); });
    };

    hudQ("dlocal-sc-fetch").onclick = function () {
      scFetchAnswers(null).then(function () { loadSolveView(); });
    };

    var p = readPrompt();
    var prev = hudQ("dlocal-preview");
    if (prev) prev.textContent = p ? p.text.slice(0, 600) : "(nothing read yet)";
  }

  /* ---- solver tab (v0.5): the local deterministic engine ---------------- */
  function loadSolverView() {
    var pane = hudQ("dlocal-solver");
    if (!pane) return;
    var c = solverCfg();
    var probe = state.solverProbe;
    var cand = (state.dm && state.dm.solver) || null;
    if (!state.casTrust) state.casTrust = lsGet("dlocal_casTrust_v2", {});
    var trust = state.casTrust;
    var keys = Object.keys(trust).sort();
    if (!state.solverConv) state.solverConv = lsGet("dlocal_solverConv", {});
    var convKeys = Object.keys(state.solverConv).sort();

    pane.innerHTML =
      '<div class="dlocal-card"><h4>Local solver — exact math, no model</h4><div class="dlocal-sub">' +
      "The platform withholds the answer until a problem is finished, so this engine computes it locally: " +
      "SymPy on loopback (fractions, complex numbers, equations, systems, radicals, polynomials) with an " +
      "embedded exact-rational fallback that works even when the server is down. A problem may be rewritten " +
      "into whatever representation solves exactly — the conversion is remembered per skill — and the result " +
      "is formatted back into the platform's own answer schema. The model is never consulted; nothing leaves this machine." +
      "</div></div>" +

      '<div class="dlocal-card"><h4>Endpoint</h4>' +
      '<label class="dlocal-label"><input type="checkbox" id="dlocal-solver-on"' + (c.enabled ? " checked" : "") + "> enabled</label>" +
      '<label class="dlocal-label">base url</label>' +
      '<input class="dlocal-in" id="dlocal-solver-url" value="' + esc(c.baseUrl) + '">' +
      '<div class="dlocal-sub">' + (probe
        ? (probe.ok ? "✓ reachable · sympy " + esc(probe.sympy || "?") : "✗ " + esc(probe.error || "unreachable"))
        : "not probed yet") +
      (cand ? " · current: " + esc(cand.display || cand.err || "—") : "") + "</div>" +
      '<button class="dlocal-btn" id="dlocal-solver-probe">Probe endpoint</button> ' +
      '<button class="dlocal-btn" id="dlocal-solver-save">Save</button>' +
      "</div>" +

      '<div class="dlocal-card"><h4>Trust (' + keys.length + " skills)</h4>" +
      (keys.length
        ? '<div class="dlocal-steps">' + keys.map(function (k) {
            var t = trust[k];
            var verdict = (t.bad | 0) ? " — banned" : ((t.ok | 0) >= 1 ? " — verified" : "");
            return '<div>' + esc(k) + ": " + (t.ok | 0) + " ok / " + (t.bad | 0) + " bad" + verdict +
              ' <button class="dlocal-btn" data-dlocal-untrust="' + esc(k) + '">clear this skill</button></div>';
          }).join("\n") + "</div>" +
          '<div class="dlocal-sub">a skill with two disagreements is banned — its answers stay hidden until it agrees once.</div>' +
          '<button class="dlocal-btn danger" id="dlocal-solver-reset">Reset trust (all skills)</button>'
        : '<div class="dlocal-sub">nothing verified yet — a skill is verified when the platform releases the ' +
          "answer for a problem this engine already solved, demoted after two disagreements (one " +
          "agreement clears one), and hidden from tier answers once demoted.</div>") +
      "</div>" +

      (convKeys.length
        ? '<div class="dlocal-card"><h4>Remembered conversions</h4><div class="dlocal-steps">' +
          convKeys.map(function (k) {
            var w = state.solverConv[k];
            return esc(k) + ": " + (w.count | 0) + "× — " + Object.keys(w.ways || {}).map(function (x) { return esc(x) + " (" + w.ways[x] + ")"; }).join(", ");
          }).join("\n") + "</div></div>"
        : "");

    hudQ("dlocal-solver-on").onchange = function (e) {
      S.solver.enabled = e.target.checked;
      saveSettings();
      log("solver " + (e.target.checked ? "enabled" : "disabled"), "dlocal-ok");
    };
    hudQ("dlocal-solver-save").onclick = function () {
      S.solver.baseUrl = hudQ("dlocal-solver-url").value.trim().replace(/\/+$/, "");
      saveSettings();
      loadSolverView();
    };
    hudQ("dlocal-solver-probe").onclick = function () {
      var out = hudQ("dlocal-solver-probe");
      if (out) out.textContent = "probing…";
      solverProbe().then(function () { loadSolverView(); });
    };
    var rb = hudQ("dlocal-solver-reset");
    if (rb) rb.onclick = function () { solverForgetTrust(); loadSolverView(); };
    /* one skill at a time: un-ban the skill the user is working on */
    var ub = pane.querySelectorAll("[data-dlocal-untrust]");
    for (var ui = 0; ui < ub.length; ui++) {
      ub[ui].onclick = function (e) {
        var k = e.currentTarget.getAttribute("data-dlocal-untrust");
        solverForgetTrust(k);
        loadSolverView();
      };
    }
  }

  /* ---- plan tab ---- */
  function loadPlanView() {
    var pane = hudQ("dlocal-plan");
    if (!pane) return;
    var p = ensureProfile();
    var plan = state.plan;
    pane.innerHTML =
      '<div class="dlocal-card"><h4>Profile</h4>' +
      '<div class="dlocal-sub">seed ' + p.seed + " · θ " + p.theta.toFixed(3) + " · perfect run " + p.perfectRun + "</div>" +
      '<label class="dlocal-label">pacing mode</label>' +
      '<select class="dlocal-in" id="dlocal-mode">' +
        ["realistic", "compressed", "turbo"].map(function (m) {
          return '<option value="' + m + '"' + (S.mode === m ? " selected" : "") + ">" + m +
            (m === "realistic" ? " (1.0×)" : m === "compressed" ? " (0.58×)" : " (0.30×)") + "</option>";
        }).join("") +
      "</select>" +
      '<button class="dlocal-btn" id="dlocal-save-mode">Save pacing mode</button>' +
      "</div>" +
      '<div class="dlocal-card"><h4>Current assignment plan</h4>' +
      (plan
        ? '<div class="dlocal-sub">session ' + esc(plan.key) + "</div>" +
          '<div class="dlocal-steps">N=' + plan.N + "  target=" + Math.round(100 * plan.targetScore) + "%  misses=" + plan.misses +
          "  hints=" + plan.hints + "\nmiss at questions: " + (plan.missPositions.join(", ") || "none") +
          "\nclasses: " + plan.missClasses.map(function (c) { return c.cls; }).join(", ") + "</div>"
        : '<div class="dlocal-sub">No active assignment detected yet.</div>') +
      "</div>" +
      '<div class="dlocal-card"><h4>Ledger (' + state.ledger.length + ")</h4><div class='dlocal-steps'>" +
      esc(state.ledger.slice(-12).map(function (l) {
        return new Date(l.at).toLocaleDateString() + "  " + l.correct + "/" + l.N + "  " + l.skill;
      }).join("\n")) + "</div></div>" +
      '<button class="dlocal-btn" id="dlocal-replan">Re-plan current assignment</button>' +
      '<button class="dlocal-btn" id="dlocal-export">Export ledger JSON</button>' +
      '<button class="dlocal-btn danger" id="dlocal-reset">Reset profile + history</button>';

    hudQ("dlocal-replan").onclick = function () {
      if (state.counter) { state.plan = planAssignment(state.counter.n, inferSkill(state.prompt), false); loadPlanView(); }
    };
    var sm = hudQ("dlocal-save-mode");
    if (sm) sm.onclick = function () {
      S.mode = hudQ("dlocal-mode").value;
      saveSettings();
      log("Pacing mode: " + S.mode, "dlocal-ok");
    };
    hudQ("dlocal-export").onclick = function () {
      copy(JSON.stringify({ profile: state.profile, ledger: state.ledger, obs: state.obs }, null, 1));
      log("Ledger copied to clipboard.", "dlocal-ok");
    };
    hudQ("dlocal-reset").onclick = function () {
      state.profile = null; state.ledger = []; state.obs = []; state.sessionKey = null;
      localStorage.removeItem("dlocal_profile"); lsSet("dlocal_ledger", []); lsSet("dlocal_obs", []);
      ensureProfile(); loadPlanView();
      log("Profile and history reset.", "dlocal-warn");
    };
  }

  /* ======================================================================
   * MATRIX TAB (v0.3) — capability matrix + local truth inventory
   * ==================================================================== */
  function downloadLocal(filename, text, mime) {
    try {
      var blob = new Blob([text], { type: mime || "text/plain" });
      var url = URL.createObjectURL(blob);
      var a = document.createElement("a");
      a.href = url; a.download = filename;
      document.body.appendChild(a);
      a.click();
      setTimeout(function () { URL.revokeObjectURL(url); a.remove(); }, 500);
      log("Exported " + filename + " (local blob, nothing uploaded).", "dlocal-ok");
    } catch (e) { log("export failed: " + e.message, "dlocal-err"); }
  }

  function loadMatrixView() {
    var pane = hudQ("dlocal-matrix");
    if (!pane) return;
    var active = state.rsa || { id: "generic", name: "Generic (LLM only)", truthMode: "LLM on visible text" };
    var rows = ADAPTERS.map(function (a) {
      var detected = a === state.rsa;
      var n = (state.truths[a.id] || []).length;
      var withAns = (state.truths[a.id] || []).filter(function (t) { return t.answers.length; }).length;
      var cls = detected ? "dlocal-pass" : "dlocal-sub";
      return "<tr><td>" + esc(a.name) +
        '<div class="dlocal-sub">' + esc(a.truthMode || "llm") + "</div></td>" +
        '<td class="' + cls + '">' + (detected ? "active ✓" : (a.detectHost && a.detectHost() ? "host match" : "—")) + "</td>" +
        '<td style="font-family:ui-monospace,monospace">' + n + " (" + withAns + " w/ answers)</td></tr>";
    }).join("");

    var cal = calibStatus();
    var calHtml = cal.length
      ? '<table class="dlocal-tbl"><tr><th>SKILL</th><th>N</th><th>PACE FACTOR</th></tr>' +
        cal.slice(0, 10).map(function (c) {
          return "<tr><td>" + esc(c.skill) + "</td><td>" + c.n + "</td>" +
            '<td style="font-family:ui-monospace,monospace">×' + c.shift.toFixed(2) +
            (c.ready ? "" : ' <span class="dlocal-sub">(warming)</span>') + "</td></tr>";
        }).join("") + "</table>"
      : '<div class="dlocal-sub">No calibration data yet — it builds passively as you answer questions.</div>';

    var res = residualStatus();
    var resHtml = res.length
      ? '<table class="dlocal-tbl"><tr><th>BUCKET</th><th>N</th><th>FACTOR</th><th>SIGMA</th></tr>' +
        res.slice(0, 12).map(function (r) {
          return "<tr><td>" + esc(r.skill) + " · " + esc(r.tier) + "</td><td>" + r.n + "</td>" +
            '<td style="font-family:ui-monospace,monospace">×' + r.factor.toFixed(2) + "</td>" +
            '<td style="font-family:ui-monospace,monospace">' + (r.sigma == null ? "—" : r.sigma.toFixed(2)) + "</td></tr>";
        }).join("") + "</table>"
      : '<div class="dlocal-sub">No residual factors yet — they learn from your actual/planned ratio per (skill × tier).</div>';

    var brainHtml = '<div class="dlocal-sub">' + esc(brainLabel()) + "</div>" +
      '<div class="dlocal-sub">roles: complexity (tiny) · wrong answer (reasoner) · learn (reasoner). ' +
      "The brain never produces the correct answer.</div>";

    pane.innerHTML =
      '<div class="dlocal-card"><h4>Detected platform</h4><div class="dlocal-sub">' +
      esc(active.name) + " · truth: " + esc(active.truthMode || "llm only") +
      " · hostname " + esc(location.hostname) + "</div></div>" +
      '<div class="dlocal-card"><h4>Adapter matrix</h4>' +
      '<table class="dlocal-tbl"><tr><th>ADAPTER</th><th>STATUS</th><th>CAPTURED FACTS</th></tr>' + rows + "</table>" +
      '<div class="dlocal-sub" style="margin-top:6px">Facts are read from your tab\'s own client data. Nothing is ever uploaded.</div></div>' +
      '<div class="dlocal-card"><h4>Anti-cheat</h4>' +
      '<div class="dlocal-sub">Focus guard ' + (FOCUS.active ? '<span class="dlocal-pass">armed</span>' : '<span class="dlocal-warn">off</span>') +
      " · telemetry seen: " + (Object.keys(state.acFlags).join(", ") || "none") + "</div>" +
      '<div class="dlocal-row" style="margin-top:8px"><span class="dlocal-toggle' + (FOCUS.active ? " on" : "") + '" id="dlocal-tg-focus"><i></i></span>' +
      "<span>focus guard (withhold visibility events on this tab)</span></div></div>" +
      '<div class="dlocal-card"><h4>Brain</h4>' + brainHtml + "</div>" +
      '<div class="dlocal-card"><h4>Residual factors (skill × tier)</h4>' + resHtml + "</div>" +
      '<div class="dlocal-card"><h4>Self-calibration</h4>' + calHtml + "</div>" +
      '<button class="dlocal-btn" id="dlocal-scanstore">Re-scan client store (Khan)</button>' +
      '<button class="dlocal-btn" id="dlocal-refreshedp">Refresh Edpuzzle facts</button>';

    var tg = hudQ("dlocal-tg-focus");
    if (tg) tg.onclick = function () {
      setFocusGuard(!FOCUS.active, "manual toggle");
      loadMatrixView();
    };
    var sb = hudQ("dlocal-scanstore");
    if (sb) sb.onclick = function () { scanKhanStore(); loadMatrixView(); };
    var rb = hudQ("dlocal-refreshedp");
    if (rb) rb.onclick = function () { refreshEdpuzzle().then(loadMatrixView); loadMatrixView(); };
  }

  /* ======================================================================
   * UI INIT + OBSERVERS
   * ---------------------------------------------------------------------
   * v0.4.1: ONE floating card. The HUD card is the only thing on screen;
   * the tabbed panel lives inside it and is revealed with the ⌄ toggle in
   * the card header (previously there were two separate bars).
   * ==================================================================== */
  var TAB_LABELS = { solve: "Brain", solver: "Solver" };

  function buildUI() {
    /* v0.7.12: no <style> node in the page's <head> — ensureHud() puts the
     * stylesheet inside the closed shadow root with the card. It runs FIRST so
     * the dlocal-root check below queries the shadow root, never the page
     * document (a page-planted id="dlocal-root" must not suppress the UI). */
    ensureHud();
    if (hudQ("dlocal-root")) return;

    var root = document.createElement("div");
    root.id = "dlocal-root";
    root.innerHTML = [
      '<div class="dlocal-tabs">' + TABS.map(function (t) {
        return '<div class="dlocal-tab" id="dlocal-tab-' + t + '">' + (TAB_LABELS[t] || t.charAt(0).toUpperCase() + t.slice(1)) + "</div>";
      }).join("") + "</div>",
      TABS.map(function (t) {
        return '<div class="dlocal-pane" id="dlocal-' + t + '" style="display:none"></div>';
      }).join(""),
      '<div class="dlocal-log" id="dlocal-log"></div>'
    ].join("");

    var host = hudQ("hud-panel");
    if (host) host.appendChild(root);

    TABS.forEach(function (t) {
      var el = hudQ("dlocal-tab-" + t);
      if (el) el.onclick = function () { state.tab = t; activeTab(); };
    });
    activeTab();
    log("delta-local v" + CFG.version + " ready. Hands-off: no synthetic events, no mouse moved.", "dlocal-ok");
    patchFetch(); // v0.3: sniffer first; crypto loads lazily only for deltamath blobs
    if (typeof installMainBridge === "function") installMainBridge(); // v0.6: main-world network bridge
    ensureCrypto(); // fire-and-forget warm (may be CSP-blocked off deltamath; that's fine)
    ensureHud();
  }

  function isOurs(node) {
    var t = node && node.nodeType === 3 ? node.parentElement : node;
    if (!t || !t.closest) return false;
    return !!t.closest("#dlocal-root, #dlocal-hud");
  }

  var changeTimer = null;
  function scheduleChange() {
    if (changeTimer) return;
    changeTimer = setTimeout(function () { changeTimer = null; onPageChange(); }, 250);
  }

  function installObservers() {
    var mo = new MutationObserver(function (mutations) {
      for (var i = 0; i < mutations.length; i++) {
        if (!isOurs(mutations[i].target)) { scheduleChange(); return; }
      }
    });
    mo.observe(document.documentElement, { childList: true, subtree: true, characterData: true });

    // low-frequency heartbeat (DeltaMath sometimes swaps without clean mutations)
    setInterval(function () { onPageChange(); }, 1500);

    // v0.2.1 fix: drive the phase engine (tick was defined but never scheduled)
    setInterval(function () { try { tick(); } catch (e) {} }, 250);
  }

  function installKeys() {
    document.addEventListener("keydown", function (e) {
      if (!e.altKey) {
        var inp = sniffInput();
        if (inp && inp.el && e.target === inp.el) {
          noteKeystroke();
          noteTypoKey(e);
        }
        return;
      }
      if (e.key === "h" || e.key === "H") {
        var hud = hudQ("dlocal-hud");
        if (hud) {
          hud.classList.toggle("dlocal-hud-hidden");
          S.hudVisible = !hud.classList.contains("dlocal-hud-hidden");
          saveSettings();
          if (typeof hudPeekSync === "function") hudPeekSync();
        }
      }
      if (e.key === "s" || e.key === "S") {
        var hud2 = hudQ("dlocal-hud");
        if (hud2) hud2.classList.toggle("dlocal-hud-stealth");
      }
      if (e.key === "r" || e.key === "R") {
        state.live = null;
        state.forceResolve = true;
        startQuestion();
      }
      if (e.key === "p" || e.key === "P") {
        /* one key: probe the page and copy the whole report */
        try {
          dbgRunProbe().then(function () {
            dbgCopy(dbgExportReport(), "the full report");
          });
        } catch (err) {}
      }
    }, true); // capture, passive-ish: we never preventDefault
  }

  function main() {
    dbgRestore();                                  // v0.7: the last trace survives a reload
    brainApplyDefaults();                          // v0.7.7: the packaged brain endpoint wins until the user says otherwise
    state.rsa = detectAdapter();
    applyAdapterSelectors(state.rsa);
    if (state.rsa && state.rsa.onDetect) { try { state.rsa.onDetect(); } catch (e) { log("adapter init: " + e.message, "dlocal-warn"); } }
    log("Adapter: " + (state.rsa ? state.rsa.name : "generic") + " (truth: " + (state.rsa && state.rsa.truthMode || "llm only") + ")", "dlocal-ok");
    dbg("info", "boot", "delta-local started", {
      version: CFG.version,
      adapter: state.rsa ? state.rsa.id : null,
      page: (function () { try { return location.href; } catch (e) { return ""; } })(),
      solver: solverCfg(),
      debug: dbgCfg()
    });
    if (document.body) { buildUI(); installObservers(); installKeys(); onPageChange(); }
    else document.addEventListener("DOMContentLoaded", function () { buildUI(); installObservers(); installKeys(); onPageChange(); });
  }

  main();

  // debug hooks
  window.__dlocalState = state;
  /* v0.7.12: the UI lives in a closed shadow root; tests and the console get
   * in through this hook (non-enumerable like the others) */
  window.__dlocalHud = { el: hudQ, root: hudRoot, hostTag: "dlocal-hud-host", remount: ensureHud };
  window.__dlocalCapture = captureResponse;
  window.__dlocalDecryptScan = function (text) { return ensureCrypto().then(function () { return tryDecryptAll(text, text); }); };
  window.__dlocalAudit = computeAudit;
  window.__dlocalPlan = function (n) { return planAssignment(n || 25, "general", false); };
  window.__dlocalTick = tick; // v0.2.1: exposed for tests/debug
  // v0.3 hooks
  window.__dlocalAdapters = ADAPTERS;
  window.__dlocalRunExtractors = runExtractors;
  window.__dlocalScanKhan = scanKhanStore;
  window.__dlocalSetFocusGuard = setFocusGuard;
  window.__dlocalCalib = { record: recordCalib, shift: personalShift, status: calibStatus };
  window.__dlocalMatchTruth = matchTruth;
  // v0.4 hooks
  window.__dlocalBrain = {
    cfg: brainCfg,
    label: brainLabel,
    chat: brainChat,
    probe: brainProbe,
    complexity: brainComplexity,
    wrong: brainWrongAnswer,
    learn: brainLearn,
    learnCurrent: brainLearnCurrent,
    preset: BRAIN_PRESETS,
    grades: BRAIN_GRADES,
    gradePhrase: brainGradePhrase
  };
  window.__dlocalDelta = {
    extract: deltaExtract,
    current: deltaCurrentTruth,
    apply: applyTruthToLive,
    ctx: deltaCtx,
    counter: deltaCounter,
    fetchNow: deltaFetchNow,
    fetchProblem: deltaFetchProblem,
    reveal: deltaReveal,
    token: deltaToken,
    truthFromProblem: deltaTruthFromProblem
  };
  window.__dlocalZearn = {
    scan: zearnScan,
    current: zearnCurrentTruth,
    ctx: zearnCtx,
    counter: zearnCounter,
    problem: zearnProblem,
    truthFromTask: zearnTruthFromTask,
    answersFromComponent: zearnAnswersFromComponent,
    taskComponent: zearnTaskComponent,
    /* v0.7.5: the payload harvest and the probe */
    harvest: zearnHarvest,
    extract: zearnExtract,
    probe: zearnProbe,
    assetLink: zearnAssetLink,
    taskType: zearnDomTaskType,
    computeFromTable: zearnComputeFromTable,
    computeFromText: zearnComputeFromText,   // v0.7.12: prompt-text table fallback
    tableInfo: zearnTableInfo,
    decDiv: zearnDecDiv,
    candidates: zearnPayloadCandidates
  };
  window.__dlocalLocal = {
    wrong: localWrongAnswer,
    explain: localExplanation,
    complexity: localComplexityLabel,
    shape: localShape,
    plan: localPlanLine
  };
  window.__dlocalSC = { login: scLogin, answers: scFetchAnswers, status: scStatusText, cfg: scConfig };
  window.__dlocalStore = { get: lsGet, set: lsSet, uid: storeUid };
  window.__dlocalMath = { html: mathHtml };
  // v0.5 hooks
  window.__dlocalSolver = {
    cfg: solverCfg,
    maybe: solverMaybe,
    probe: solverProbe,
    kind: solverKind,
    lines: solverLines,
    linesRaw: solverLinesRaw2,      // v0.7.9: {lines, source} — where the math came from
    latexToMath: solverLatexToMath,
    evalLocal: solverEvalLocal,
    normAns: solverNormAns,
    canonAnswer: solverCanonAnswer,
    answerMatches: solverAnswerMatches,
    problemUid: solverProblemUid,
    candidateMatches: solverCandidateMatches,
    forgetTrust: solverForgetTrust,
    format: solverFormat,
    matchChoice: solverMatchChoice,
    trust: solverTrust,
    record: solverRecord,
    verify: solverVerify,
    hints: solverHints,
    /* v0.7.12: transport + cache instrumentation (the HUD and the tests read
     * these; nothing is ever sent anywhere) */
    stats: solverStats,
    cache: solverCacheStats,
    clearCache: solverCacheClear,
    transport: solverTransport
  };
  window.__dlocalTiming = {
    plan: planSeconds,
    read: readSeconds,
    residual: residualStatus,
    record: recordResidual,
    ref: refSeconds
  };
  // v0.7 debug trace hooks
  window.__dlocalDebug = {
    events: function () { return DBG.events; },
    bodies: function () { return DBG.bodies; },
    export: dbgExport,
    exportText: dbgExportText,
    exportReport: dbgExportReport,
    runProbe: dbgRunProbe,
    probes: function () { return DBG.probes; },
    metrics: dbgMetricSummary,
    metric: dbgMetric,
    clear: dbgClear,
    snapshot: dbgSnapshot,
    diagnose: dbgDiagnose,
    cfg: dbgCfg,
    shape: dbgProblemShape,
    find: function (needle, cat) {
      var q = String(needle || "").toLowerCase();
      return DBG.events.filter(function (e) {
        if (cat && e.cat !== cat) return false;
        if (!q) return true;
        return (e.ev + " " + (e.data != null ? JSON.stringify(e.data) : "")).toLowerCase().indexOf(q) !== -1;
      });
    }
  };

  /* v0.7.4: the debug hooks are non-enumerable. A page that walks the
   * window's own properties (a cheap way to spot extensions) does not see
   * us; the hooks still work for the tests and for a manual console. */
  (function hideHooks() {
    try {
      Object.keys(window).forEach(function (k) {
        if (k.indexOf("__dlocal") !== 0) return;
        try {
          var d = Object.getOwnPropertyDescriptor(window, k);
          if (!d || !d.enumerable) return;
          Object.defineProperty(window, k, {
            value: d.value, writable: true, configurable: true, enumerable: false
          });
        } catch (e) {}
      });
    } catch (e) {}
  })();
})();

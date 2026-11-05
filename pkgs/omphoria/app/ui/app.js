// omphoria — browser client over an omp --mode rpc-ui child.
// The backend relays NDJSON frames as they stream; everything below is
// display logic for those frames (message_update deltas, tool cards,
// status). No build step, no frameworks.
"use strict";

const transcript = document.getElementById("transcript");
const input = document.getElementById("input");
const sendBtn = document.getElementById("send");
const stopBtn = document.getElementById("stop");
const restartBtn = document.getElementById("restart");
const workspaceIn = document.getElementById("workspace");
const modelSel = document.getElementById("model");
const thinkingSel = document.getElementById("thinking");
const dot = document.getElementById("dot");
const statusEl = document.getElementById("status");

let ws = null;
let running = false;
let restarted = false;

function el(tag, cls, text) {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  if (text !== undefined) e.textContent = text;
  return e;
}

function status(kind, text) {
  dot.className = "dot " + (kind || "idle");
  statusEl.textContent = text || "";
}

function setStatusMsg(text) {
  const m = el("div", "statusmsg", text);
  transcript.appendChild(m);
  transcript.scrollTop = transcript.scrollHeight;
}

// ---- message rendering -------------------------------------------------

function addUser(text) {
  const wrap = el("div", "msg user");
  wrap.appendChild(el("div", "role", "you"));
  wrap.appendChild(el("div", "bubble", text));
  transcript.appendChild(wrap);
  transcript.scrollTop = transcript.scrollHeight;
}

let curAssistant = null; // streaming text bubble
let curThinking = null;  // collapsible thinking <details>
let curTool = null;      // tool card being built/executed
const toolCards = new Map(); // toolCallId -> card element

function ensureAssistant() {
  if (curAssistant) return curAssistant;
  const wrap = el("div", "msg assistant");
  wrap.appendChild(el("div", "role", "assistant"));
  const bubble = el("div", "bubble pending");
  wrap.appendChild(bubble);
  transcript.appendChild(wrap);
  curAssistant = { wrap, bubble, text: "" };
  transcript.scrollTop = transcript.scrollHeight;
  return curAssistant;
}

function ensureThinking() {
  if (curThinking) return curThinking;
  const d = el("details", "thinking");
  const s = el("summary");
  s.appendChild(el("span", "lab", "thinking "));
  const b = el("span", "words", "…");
  s.appendChild(b);
  const pre = el("pre", "", "");
  d.appendChild(s);
  d.appendChild(pre);
  transcript.appendChild(d);
  curThinking = { el: d, pre, lab: b, chars: 0 };
  transcript.scrollTop = transcript.scrollHeight;
  return curThinking;
}

function toolCard(toolCallId, toolName, intentLabel) {
  const t = el("div", "tool");
  const head = el("div", "head");
  head.appendChild(el("span", "spinner", "◌"));
  head.appendChild(el("span", "name", toolName || "tool"));
  head.appendChild(el("span", "intent", intentLabel || ""));
  head.appendChild(el("span", "st", "running"));
  t.appendChild(head);
  transcript.appendChild(t);
  transcript.scrollTop = transcript.scrollHeight;
  return { el: t, head, intent: t.querySelector(".intent"), st: t.querySelector(".st"), body: null };
}

function toolBody(card, text) {
  if (!card.body) {
    card.body = el("pre", "", "");
    card.el.appendChild(card.body);
  }
  card.body.textContent = text;
}

function finishTool(card, ok, text) {
  card.el.classList.add(ok ? "done" : "err");
  card.st.textContent = ok ? "done" : "error";
  if (text !== undefined) toolBody(card, text);
}

function trim(v, n) {
  v = (v || "") + "";
  return v.length > n ? v.slice(0, n) + "…" : v;
}

// ---- frame handling ----------------------------------------------------

function resetStreamState() {
  if (curAssistant) curAssistant.bubble.classList.remove("pending");
  curAssistant = null;
  if (curThinking && !curThinking.el.classList.contains("done")) {
    curThinking.el.classList.add("done");
  }
  curThinking = null;
}

function handleFrame(f) {
  const t = f.type;
  if (t === "omphoria") {
    if (f.event === "ready") status("ok", "omp ready");
    else if (f.event === "error") { status("err", f.data); setStatusMsg("error: " + f.data); }
    else if (f.event === "child_exit") { status("idle", "omp exited (rc=" + f.data.returncode + ")"); setStatusMsg("session ended — restart to ask again"); }
    return;
  }
  if (t === "agent_start" || t === "turn_start") { running = true; stopBtn.disabled = false; status("busy", "working"); return; }
  if (t === "agent_end" || t === "prompt_result") { resetStreamState(); if (t === "agent_end") { running = false; stopBtn.disabled = true; status("idle", "idle"); } return; }
  if (t === "session_settled") { status("ok", "settled"); return; }
  if (t === "queue_update") {
    const q = (f.steering || []).length + (f.followUp || []).length;
    setStatusMsg(q ? q + " message" + (q > 1 ? "s" : "") + " queued" : "");
    return;
  }
  if (t === "notice") { setStatusMsg(trim(f.message || JSON.stringify(f.data || f), 220)); return; }

  if (t === "message_update") {
    const ev = f.assistantMessageEvent || {};
    const kind = ev.type;
    if (kind === "text_delta") {
      const a = ensureAssistant();
      a.text += ev.delta || "";
      a.bubble.textContent = a.text;
      transcript.scrollTop = transcript.scrollHeight;
      return;
    }
    if (kind === "thinking_delta") {
      const th = ensureThinking();
      th.pre.textContent += ev.delta || "";
      th.chars += (ev.delta || "").length;
      th.lab.textContent = "thinking " + th.chars;
      transcript.scrollTop = transcript.scrollHeight;
      return;
    }
    if (kind === "toolcall_delta") {
      // args being built up; render as a building card until execution
      let name = f.toolName || "tool";
      if (!curTool) { curTool = toolCard("build:" + f.contentIndex, name, ""); toolBody(curTool, ""); }
      if (f.toolName) curTool.head.querySelector(".name").textContent = f.toolName;
      curTool.intent.textContent = "building arguments…";
      try {
        const blob = ev.delta || "";
        const tmp = (curTool._acc = (curTool._acc || "") + blob);
        if (tmp && tmp.length < 400) toolBody(curTool, tmp);
      } catch (_) { /* display-only */ }
      return;
    }
    return; // other assistantMessageEvent kinds (usage etc.) — ignore
  }

  if (t === "message_end") {
    const m = f.message || {};
    const role = m.role;
    if (role === "user") { addUser(textOf(m.content)); resetStreamState(); return; }
    if (role === "assistant") {
      const blocks = Array.isArray(m.content) ? m.content : [];
      // close the streaming bubble; toolCalls came in as cards already
      resetStreamState();
      for (const b of blocks) {
        if (b.type === "text" && b.text) {
          if (!curAssistantExtra()) {
            const wrap = el("div", "msg assistant");
            wrap.appendChild(el("div", "role", "assistant"));
            wrap.appendChild(el("div", "bubble", b.text));
            transcript.appendChild(wrap);
          }
        }
      }
      return;
    }
    if (role === "toolResult") {
      const card = curTool || toolCards.get(m.toolCallId);
      const txt = textOf(m.content) || "";
      if (card) finishTool(card, !m.isError, txt);
      else {
        const c = toolCard("res:" + m.toolCallId, m.toolName || "tool", "");
        finishTool(c, !m.isError, txt);
      }
      curTool = null;
      transcript.scrollTop = transcript.scrollHeight;
      return;
    }
    return;
  }

  if (t === "tool_execution_start") {
    resetStreamState();
    const card = toolCard(f.toolCallId, f.toolName, f.intent || JSON.stringify(f.args));
    toolCards.set(f.toolCallId, card);
    if (curTool) { // promote the building card's preview body
      if (curTool.body) toolBody(card, curTool.body.textContent);
      curTool = null;
    }
    return;
  }
  if (t === "tool_execution_end") {
    const card = toolCards.get(f.toolCallId) || curTool;
    if (card) finishTool(card, !!f.success);
    return;
  }

  if (t === "extension_ui_request") {
    if (f.method === "setWidget") return; // informational
    const card = toolCard("ui:" + f.id, f.method, "extension UI request");
    card.el.classList.add("ui-request");
    toolBody(card, JSON.stringify(f, null, 1));
    finishTool(card, true, undefined);
    return;
  }
}

function curAssistantExtra() { return false; }

function textOf(content) {
  if (typeof content === "string") return content;
  if (!Array.isArray(content)) return "";
  return content.map(c => (c && c.text) ? c.text : "").join("");
}

// ---- connection --------------------------------------------------------

async function populatePickers() {
  const cfg = await (await fetch("/api/config")).json();
  workspaceIn.value = cfg.workspace || workspaceIn.value || "";
  thinkingSel.innerHTML = "";
  for (const lv of cfg.thinkingLevels || ["off"]) {
    const o = document.createElement("option");
    o.value = lv; o.textContent = lv;
    if (lv === (cfg.thinking || "off")) o.selected = true;
    thinkingSel.appendChild(o);
  }
  modelSel.innerHTML = "";
  try {
    const ms = await (await fetch("/api/models")).json();
    for (const m of (ms.models || [])) {
      const o = document.createElement("option");
      o.value = "ollama/" + m.name; o.textContent = m.name + (m.size ? ` (${(m.size / 1e9).toFixed(1)}GB)` : "");
      if (o.value === (cfg.model || "")) o.selected = true;
      modelSel.appendChild(o);
    }
  } catch (e) { /* offline ollama: leave empty */ }
  if (!modelSel.children.length) {
    const o = document.createElement("option");
    o.value = cfg.model || "ollama/saluki:latest"; o.textContent = o.value;
    modelSel.appendChild(o);
  }
}

function openSession() {
  // fresh connection = fresh omp child (the backend kills the old one)
  if (ws) { ws.onclose = null; try { ws.close(); } catch (_) {} }
  status("idle", "starting…");
  running = false; stopBtn.disabled = true;
  const proto = location.protocol === "https:" ? "wss" : "ws";
  ws = new WebSocket(`${proto}://${location.host}/ws`);
  ws.onopen = () => {
    ws.send(JSON.stringify({ type: "open", workspace: workspaceIn.value,
                             model: modelSel.value, thinking: thinkingSel.value }));
    status("idle", "omp launching…");
  };
  ws.onmessage = e => {
    try { handleFrame(JSON.parse(e.data)); } catch (err) { console.warn("bad frame", err); }
  };
  ws.onclose = () => {
    status("idle", "disconnected");
    if (restarted) { restarted = false; setTimeout(openSession, 300); }
  };
}

function sendPrompt() {
  const text = input.value.trim();
  if (!text || !ws) return;
  if (running) setStatusMsg("queued (the agent will read it when it can)");
  ws.send(JSON.stringify({ type: "prompt", message: text }));
  input.value = "";
}

sendBtn.onclick = sendPrompt;
input.addEventListener("keydown", e => {
  if (e.key === "Enter" && !e.shiftKey) { e.preventDefault(); sendPrompt(); }
});
stopBtn.onclick = () => { if (ws) ws.send(JSON.stringify({ type: "abort" })); };
restartBtn.onclick = () => { restarted = true; transcript.innerHTML = ""; openSession(); };
thinkingSel.onchange = () => { if (ws && ws.readyState === 1) ws.send(JSON.stringify({ type: "set_thinking", level: thinkingSel.value })); };
modelSel.onchange = () => {
  if (ws && ws.readyState === 1) {
    const v = modelSel.value;
    const [provider, ...rest] = v.split("/");
    ws.send(JSON.stringify({ type: "set_model", provider, modelId: rest.join("/") }));
  }
};

(async () => {
  await populatePickers();
  openSession();
})();

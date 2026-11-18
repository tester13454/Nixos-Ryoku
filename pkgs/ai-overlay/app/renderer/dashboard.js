'use strict';

/* Standalone Activity window. All bridge calls are defensive: the coordinator
 * adds the new session* methods in parallel, so they may not exist yet. */

const isMock = new URLSearchParams(location.search).has('mock');
const ovl = isMock ? mockBridge() : (window.overlay || {});

const els = {
  count: document.getElementById('dash-count'),
  search: document.getElementById('search'),
  refresh: document.getElementById('refresh'),
  list: document.getElementById('session-list'),
  detail: document.getElementById('detail'),
  status: document.getElementById('status'),
  toast: document.getElementById('toast'),
};

const state = { sessions: [], activeId: null, detail: null, query: '', answer: '', loadToken: 0 };
let toastTimer = null;

/* ---------------- tiny DOM helpers ---------------- */

function h(tag, props = {}, ...children) {
  const node = document.createElement(tag);
  for (const [key, value] of Object.entries(props)) {
    if (value === null || value === undefined || value === false) continue;
    if (key === 'class') node.className = value;
    else if (key === 'text') node.textContent = value;
    else if (key === 'html') node.innerHTML = value;
    else if (key.startsWith('on') && typeof value === 'function') node.addEventListener(key.slice(2), value);
    else node.setAttribute(key, value === true ? '' : String(value));
  }
  for (const child of children.flat()) {
    if (child === null || child === undefined || child === false) continue;
    node.appendChild(typeof child === 'string' ? document.createTextNode(child) : child);
  }
  return node;
}

function icon(paths, size = 16) {
  const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  svg.setAttribute('viewBox', '0 0 24 24');
  svg.setAttribute('fill', 'none');
  svg.setAttribute('stroke', 'currentColor');
  svg.setAttribute('stroke-width', '1.8');
  svg.setAttribute('stroke-linecap', 'round');
  svg.setAttribute('stroke-linejoin', 'round');
  svg.setAttribute('width', String(size));
  svg.setAttribute('height', String(size));
  svg.innerHTML = paths;
  return svg;
}

const ICON = {
  search: '<circle cx="11" cy="11" r="6.5" /><path d="m20 20-3.6-3.6" />',
  clock: '<circle cx="12" cy="12" r="8.5" /><path d="M12 7.5V12l3 2" />',
  send: '<path d="M5 12h12M12.5 6.5 18 12l-5.5 5.5" />',
  spark: '<path d="M12 3.5v3M12 17.5v3M3.5 12h3M17.5 12h3M6 6l2 2M16 16l2 2M18 6l-2 2M8 16l-2 2" /><circle cx="12" cy="12" r="2.6" />',
  copy: '<rect x="9" y="9" width="11" height="11" rx="2" /><path d="M5 15V5a2 2 0 0 1 2-2h8" />',
  play: '<path d="M8 5.5v13l10-6.5z" />',
  trash: '<path d="M4 7h16M9 7V4.5h6V7M6.5 7l.8 12h9.4l.8-12" />',
};

/* ---------------- data helpers ---------------- */

function formatDate(ts) {
  if (!ts) return '—';
  const d = new Date(ts);
  if (Number.isNaN(d.getTime())) return '—';
  return d.toLocaleString(undefined, { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' });
}

function formatDuration(seconds) {
  const n = Number(seconds) || 0;
  const m = Math.floor(n / 60);
  const s = String(n % 60).padStart(2, '0');
  return `${m}:${s}`;
}

function normalizeDetail(d) {
  if (!d || typeof d !== 'object') return null;
  if (d.ok === false) return null;
  return d.session || d.data || d.detail || d;
}

function summaryOf(detail) {
  return String(detail.summary || detail.answer || (detail.insight && detail.insight.title) || '').trim();
}

function stepsOf(detail) {
  const raw = detail.nextSteps || detail.actionItems || [];
  return Array.isArray(raw) ? raw : [];
}

function entriesOf(detail) {
  const t = detail && detail.transcript;
  return Array.isArray(t && t.entries) ? t.entries : [];
}

function transcriptText() {
  return entriesOf(state.detail)
    .map((e) => `${e.label || e.speaker || 'Unknown'}: ${e.text || ''}`)
    .join('\n');
}

/* ---------------- feedback ---------------- */

function toast(message, isError = false) {
  if (!els.toast) return;
  els.toast.textContent = String(message || '');
  els.toast.classList.toggle('error', Boolean(isError));
  els.toast.classList.add('show');
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => els.toast.classList.remove('show'), 2600);
}

function setStatus(text) {
  if (els.status) els.status.textContent = String(text || '');
}

/* ---------------- session list ---------------- */

function renderList() {
  if (!els.list) return;
  const q = state.query.trim().toLowerCase();
  const list = state.sessions.filter((s) => !q ||
    String(s.name || '').toLowerCase().includes(q) ||
    String(s.id || '').toLowerCase().includes(q));

  if (!list.length) {
    const msg = state.sessions.length ? 'No sessions match your search.' : 'No saved sessions yet.';
    els.list.replaceChildren(h('div', { class: 'muted list-empty', text: msg }));
    return;
  }

  els.list.replaceChildren(...list.map((sess) => {
    const active = sess.id === state.activeId;
    const item = h('button', {
      class: `session-item${active ? ' active' : ''}`,
      type: 'button',
      onclick: () => select(sess.id),
    },
      h('span', { class: 'item-top' },
        h('span', { class: 'item-name', text: sess.name || sess.id }),
        h('span', { class: 'item-date', text: formatDate(sess.savedAt) })),
      sess.preview ? h('span', { class: 'item-preview', text: sess.preview }) : null);
    return item;
  }));
}

function renderCount() {
  if (els.count) {
    const n = state.sessions.length;
    els.count.textContent = `${n} session${n === 1 ? '' : 's'}`;
  }
}

/* ---------------- detail states ---------------- */

function stateBox(iconPaths, title, msg, action) {
  return h('div', { class: 'state-box' },
    h('span', { class: 'state-icon' }, icon(iconPaths)),
    h('div', { class: 'state-title', text: title }),
    msg ? h('div', { class: 'state-msg', text: msg }) : null,
    action || null);
}

function renderLoading() {
  els.detail.replaceChildren(stateBox(ICON.clock, 'Loading session…', 'Reading saved details.'));
}

function renderEmpty() {
  els.detail.replaceChildren(stateBox(ICON.search, 'No activity', 'Sessions you save will appear here with a summary, next steps and transcript.'));
}

function renderError(msg, retry = false) {
  const action = retry ? h('button', { class: 'btn-ghost', type: 'button', onclick: load, text: 'Retry' }) : null;
  els.detail.replaceChildren(stateBox(ICON.clock, 'Activity unavailable', msg, action));
}

function section(label, content) {
  return h('div', {}, h('div', { class: 'section-label', text: label }), content);
}

function buildAskZone() {
  const answerBox = h('div', { class: 'ask-answer', hidden: !state.answer });
  answerBox.textContent = state.answer || '';

  const input = h('input', {
    id: 'dash-ask-input', type: 'text',
    placeholder: 'Ask AI about this meeting…', autocomplete: 'off', spellcheck: 'false',
    'aria-label': 'Ask AI about this meeting',
  });
  const form = h('form', { class: 'askbar', onsubmit: (e) => {
    e.preventDefault();
    const text = input.value.trim();
    if (!text) return;
    input.value = '';
    ask(text, answerBox);
  } },
    icon(ICON.spark, 12),
    input,
    h('button', { class: 'ask-round send', type: 'submit', title: 'Ask', 'aria-label': 'Ask' }, icon(ICON.send, 11)));

  return h('div', { class: 'ask-zone' }, answerBox, h('div', { class: 'ask-line' }, form));
}

function buildDetail(detail, meta) {
  const name = detail.name || (meta && meta.name) || 'Untitled session';
  const saved = detail.savedAt || (meta && meta.savedAt);
  const summary = summaryOf(detail);
  const steps = stepsOf(detail);
  const entries = entriesOf(detail);
  const dur = detail.elapsedSeconds != null ? ` · ${formatDuration(detail.elapsedSeconds)}` : '';

  const head = h('div', { class: 'detail-head' },
    h('div', {},
      h('div', { class: 'detail-title', text: name }),
      h('div', { class: 'detail-meta', text: `Saved ${formatDate(saved)}${dur}` })),
    h('div', { class: 'detail-actions' },
      h('button', { class: 'btn-ghost', type: 'button', title: 'Copy transcript', onclick: copyTranscript },
        icon(ICON.copy, 12), h('span', { text: 'Copy transcript' })),
      h('button', { class: 'btn-ghost', type: 'button', title: 'Resume in overlay', onclick: resumeActive },
        icon(ICON.play, 12), h('span', { text: 'Resume' })),
      deleteButton()));

  const summaryCard = h('div', { class: 'card' },
    summary ? h('div', { class: 'card-text', text: summary })
      : h('div', { class: 'muted', text: 'No summary was saved for this session.' }));

  const stepsBox = steps.length
    ? h('div', { class: 'steps-list' }, ...steps.map((it) => {
      const text = typeof it === 'string' ? it : (it.action || it.text || it.title || '');
      const owner = typeof it === 'string' ? '' : (it.owner || '');
      const due = typeof it === 'string' ? '' : (it.due || '');
      const metaText = [owner, due].filter(Boolean).join(' · ');
      return h('div', { class: 'step' },
        h('span', { class: 'step-dot' }),
        h('div', { class: 'step-body' },
          h('div', { class: 'step-text', text }),
          metaText ? h('div', { class: 'step-meta', text: metaText }) : null));
    }))
    : h('div', { class: 'muted', text: 'No next steps recorded.' });

  const transcriptBox = entries.length
    ? h('div', { class: 'transcript-list' }, ...entries.map((e) => h('div', { class: 'tr-line' },
      h('span', { class: 'tr-speaker', text: e.label || e.speaker || 'Unknown' }),
      h('span', { class: 'tr-body', text: e.text || '' }))))
    : h('div', { class: 'muted', text: 'This session has no transcript.' });

  const scroll = h('div', { class: 'detail-scroll' },
    head,
    section('Summary', summaryCard),
    section('Next steps', stepsBox),
    section('Transcript', transcriptBox));

  return h('div', { class: 'detail-content' }, scroll, buildAskZone());
}

function renderDetail() {
  if (!state.detail) return;
  const meta = state.sessions.find((s) => s.id === state.activeId);
  els.detail.replaceChildren(buildDetail(state.detail, meta));
}

/* ---------------- actions ---------------- */

async function select(id) {
  if (!id) return;
  state.activeId = id;
  state.answer = '';
  const token = ++state.loadToken;
  renderList();
  renderLoading();

  let detail;
  try { detail = normalizeDetail(await ovl.sessionGet?.(id)); } catch { detail = null; }
  if (token !== state.loadToken) return;

  if (!detail) {
    const meta = state.sessions.find((s) => s.id === id);
    if (!meta) { renderError('This session could not be loaded.'); return; }
    detail = { name: meta.name, savedAt: meta.savedAt, preview: meta.preview };
  }

  state.detail = detail;
  const meta = state.sessions.find((s) => s.id === id);
  if (meta) {
    meta.name = detail.name || meta.name;
    meta.savedAt = detail.savedAt || meta.savedAt;
    if (!meta.preview) meta.preview = summaryOf(detail).slice(0, 140) || null;
    renderList();
  }
  renderDetail();
  setStatus('Details loaded');
}

async function load() {
  setStatus('Loading…');
  let list;
  try { list = await ovl.listSessions?.(); } catch { list = null; }

  if (!Array.isArray(list)) {
    state.sessions = [];
    state.detail = null;
    renderCount();
    renderList();
    renderError('Could not reach the session store. The bridge may still be starting up.', true);
    setStatus('Bridge unavailable');
    return;
  }

  state.sessions = list.map((s) => ({ ...s }));
  state.detail = null;
  renderCount();
  renderList();
  setStatus(`${state.sessions.length} saved`);

  if (state.sessions.length) await select(state.sessions[0].id);
  else renderEmpty();
}

async function copyTranscript() {
  const text = transcriptText();
  if (!text) { toast('Nothing to copy yet', true); return; }
  try {
    await ovl.copy?.(text);
    toast('Transcript copied');
  } catch { toast('Could not copy transcript', true); }
}

async function resumeActive() {
  try {
    const res = await ovl.sessionResume?.(state.activeId);
    if (res && res.ok === false) throw new Error(res.error || 'failed');
    toast('Session resumed in overlay');
  } catch { toast('Could not resume this session', true); }
}

function deleteButton() {
  const btn = h('button', { class: 'danger-btn', type: 'button', title: 'Delete session' },
    icon(ICON.trash, 12), h('span', { text: 'Delete' }));
  let armed = false;
  let timer = null;
  const disarm = () => { armed = false; btn.classList.remove('armed'); btn.querySelector('span').textContent = 'Delete'; };

  btn.addEventListener('click', async () => {
    if (!armed) {
      armed = true;
      btn.classList.add('armed');
      btn.querySelector('span').textContent = 'Confirm';
      timer = setTimeout(disarm, 3000);
      return;
    }
    clearTimeout(timer);
    try {
      const res = await ovl.sessionDelete?.(state.activeId);
      if (res && res.ok === false) throw new Error(res.error || 'failed');
      toast('Session deleted');
      await load();
    } catch { disarm(); toast('Could not delete this session', true); }
  });
  return btn;
}

async function ask(text, answerBox) {
  try {
    // Resume first so main loads this meeting as context before answering.
    await ovl.sessionResume?.(state.activeId);
    const res = await ovl.ask?.(text);
    if (res && res.ok === false) throw new Error(res.error || 'LLM error');
    const answer = typeof res === 'string' ? res : (res && (res.answer || res.text || res.response));
    if (answer) {
      state.answer = String(answer);
      answerBox.textContent = state.answer;
      answerBox.hidden = false;
    } else {
      toast('Question sent');
    }
  } catch { toast('Could not ask right now', true); }
}

/* ---------------- bootstrap ---------------- */

els.search?.addEventListener('input', () => { state.query = els.search.value; renderList(); });
els.refresh?.addEventListener('click', () => load());
document.addEventListener('keydown', (e) => {
  if (e.key === 'Escape' && els.search) { els.search.value = ''; state.query = ''; renderList(); }
  if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') {
    const input = document.getElementById('dash-ask-input');
    const form = input && input.closest('form');
    if (form) { e.preventDefault(); form.requestSubmit(); }
  }
});

if (typeof ovl.onToast === 'function') {
  try {
    ovl.onToast((p) => toast(typeof p === 'string' ? p : (p && (p.message || p.text || p.title)) || ''));
  } catch { /* best effort */ }
}

load();

/* ---------------- lightweight mock (for standalone preview only) ---------------- */

function mockBridge() {
  const transcript = { entries: [
    { label: 'Interviewer', text: 'Walk me through a hard rollout you handled.' },
    { label: 'You', text: 'I split it into a reversible pilot with one team for two weeks.' },
    { label: 'Interviewer', text: 'How did you get procurement on board?' },
    { label: 'You', text: 'I named an ops lead as the reference and kept a written exit path.' },
  ] };
  const detail = {
    name: 'Northwind · rollout interview',
    savedAt: Date.now() - 1000 * 60 * 42,
    elapsedSeconds: 724,
    summary: 'Discussed a six-week rollout objection. Framed a reversible 14-day pilot with a named engineer and the Northwind ops lead as reference.',
    nextSteps: [
      { action: 'Send the 14-day pilot plan to procurement', owner: 'You', due: 'Fri' },
      { action: 'Introduce the Northwind ops lead as reference', owner: 'You' },
    ],
    transcript,
  };
  const sessions = [
    { id: 'mock-1.json', name: detail.name, savedAt: detail.savedAt, path: '/mock/1' },
    { id: 'mock-2.json', name: 'Weekly sync · pricing', savedAt: Date.now() - 86400000, path: '/mock/2' },
  ];
  return {
    listSessions: async () => sessions,
    sessionGet: async (id) => (id === 'mock-1.json' ? detail : {
      name: 'Weekly sync · pricing', savedAt: sessions[1].savedAt,
      summary: 'Reviewed pricing deck v4 and aligned on rollout messaging.',
      nextSteps: [], transcript: { entries: [{ label: 'You', text: 'I will share the revised deck.' }] },
    }),
    copy: async () => ({}),
    sessionResume: async () => ({ ok: true }),
    sessionDelete: async () => ({ ok: true }),
    ask: async () => ({ answer: 'Lead with the reversible pilot and name the ops lead as your reference.' }),
    onToast: () => {},
  };
}

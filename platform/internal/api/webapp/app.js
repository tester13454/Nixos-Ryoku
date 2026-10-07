// app.js — first-party web client for the AI Character Platform.
//
// Served BY the Go backend on the same origin (the backend embeds this
// directory and serves it at "/"). Every request therefore uses a RELATIVE
// path and rides the same origin: no absolute URL, no CORS, no third-party
// script on the page that could read the token.
//
// Token storage: the opaque session token lives in localStorage under
// TOKEN_KEY and is sent only as an `Authorization: Bearer` header. That is
// acceptable *here* and would not be inside the SillyTavern panel: this app is
// first-party and same-origin, so there is no third-party script running in
// this page's context that could read the key. It is never placed in a URL,
// never logged, and never written into the DOM.
//
// Untrusted text: message content, character card fields, memory card text,
// ledger reasons and ad creative ids are all user- or third-party-controlled.
// None of them ever reaches innerHTML. Every insertion goes through textContent
// (see make/clear below), which is the escaping mechanism: the string is
// assigned as a text node, never parsed as markup.

const TOKEN_KEY = 'platform.session.token';

let token = localStorage.getItem(TOKEN_KEY);

// --- tiny DOM helpers ---------------------------------------------------

// All user-controlled text enters the DOM here, via textContent. That is the
// whole escaping story: no markup is ever parsed from a string.
function make(tag, className, text) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text !== undefined && text !== null) node.textContent = String(text);
  return node;
}

function clear(node) {
  while (node.firstChild) node.removeChild(node.firstChild);
}

function $(id) {
  return document.getElementById(id);
}

function when(iso) {
  if (!iso) return '—';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return String(iso);
  return d.toLocaleString();
}

function plural(n, one, many) {
  return n === 1 ? one : many;
}

let toastTimer = null;
function toast(msg, kind) {
  const t = $('toast');
  t.textContent = msg;
  t.className = 'toast' + (kind ? ' toast-' + kind : '');
  t.hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { t.hidden = true; }, 5000);
}

// --- API ----------------------------------------------------------------

class ApiError extends Error {
  constructor(status, message, data) {
    super(message);
    this.status = status;
    this.data = data || {};
  }
}

// authHeaders builds the request headers. The token is read from the in-memory
// variable, never from a URL, and never logged.
function authHeaders(withBody, withAuth) {
  const h = { Accept: 'application/json' };
  if (withBody) h['Content-Type'] = 'application/json';
  if (withAuth !== false && token) h.Authorization = 'Bearer ' + token;
  return h;
}

// api() is the single non-streaming request path. Relative path only.
async function api(path, options) {
  const opts = options || {};
  const method = opts.method || 'GET';
  let res;
  try {
    res = await fetch(path, {
      method,
      headers: authHeaders(opts.body !== undefined, opts.auth !== false),
      body: opts.body === undefined ? undefined : JSON.stringify(opts.body),
    });
  } catch (err) {
    throw new ApiError(0, 'Could not reach the server (' + method + ' ' + path + '). Is the platform running?');
  }

  const raw = await res.text();
  let data = null;
  if (raw) {
    try { data = JSON.parse(raw); } catch (err) { data = null; }
  }

  if (!res.ok) {
    // The server writes OpenAI-shaped errors: error.message carries the reason.
    const msg = (data && data.error && data.error.message) || res.statusText || ('HTTP ' + res.status);
    if (res.status === 401) {
      onUnauthorized(msg);
    } else if (res.status === 429) {
      const wait = res.headers.get('Retry-After');
      throw new ApiError(429, msg + (wait ? ' — retry in ' + wait + 's.' : ' — slow down and retry.'), data);
    } else if (res.status === 402) {
      // Not a crash: the gate is telling us to spend coins or watch an ad.
      throw new ApiError(402, msg, data);
    }
    throw new ApiError(res.status, msg, data);
  }
  return data || {};
}

// --- state --------------------------------------------------------------

const state = {
  user: null,
  usage: null,
  models: [],
  characters: [],
  conversations: [],
  conversationId: null,
  characterId: '',
  messages: [],
  view: 'chat',
  streaming: false,
  busy: false,
  pendingCheckpoint: null,
};

// --- auth ---------------------------------------------------------------

let authMode = 'login';

function setAuthMode(mode) {
  authMode = mode;
  $('auth-toggle').textContent = mode === 'login' ? 'Create an account' : 'I already have an account';
  $('auth-submit').textContent = mode === 'login' ? 'Sign in' : 'Create account';
  $('auth-register-only').hidden = mode !== 'register';
  $('auth-pw-hint').hidden = mode !== 'register';
  $('auth-blurb').textContent = mode === 'login'
    ? 'Sign in to talk to your characters.'
    : 'Create an account. Password must be at least 10 characters.';
}

function showAuth(message) {
  $('app').hidden = true;
  $('auth-view').hidden = false;
  if (message) {
    $('auth-error').textContent = message;
    $('auth-error').hidden = false;
  } else {
    $('auth-error').hidden = true;
  }
}

function onUnauthorized(message) {
  token = null;
  localStorage.removeItem(TOKEN_KEY);
  closeAdModal();
  state.conversationId = null;
  state.messages = [];
  clear($('messages'));
  showAuth('Session ended or invalid (' + (message || 'unauthorized') + '). Sign in again.');
}

$('auth-toggle').addEventListener('click', () => {
  setAuthMode(authMode === 'login' ? 'register' : 'login');
});

$('auth-form').addEventListener('submit', async (ev) => {
  ev.preventDefault();
  const email = $('auth-email').value.trim();
  const password = $('auth-password').value;
  $('auth-error').hidden = true;
  $('auth-submit').disabled = true;
  try {
    let out;
    if (authMode === 'register') {
      out = await api('/api/auth/register', {
        method: 'POST',
        auth: false,
        body: {
          email,
          password,
          display_name: $('auth-display-name').value.trim(),
          country: $('auth-country').value.trim().toUpperCase(),
        },
      });
    } else {
      out = await api('/api/auth/login', { method: 'POST', auth: false, body: { email, password } });
    }
    // Only the token is persisted; the password is dropped with the form.
    token = out.token;
    localStorage.setItem(TOKEN_KEY, token);
    $('auth-password').value = '';
    state.user = out.user;
    await enterApp();
  } catch (err) {
    $('auth-error').textContent = err.message;
    $('auth-error').hidden = false;
  } finally {
    $('auth-submit').disabled = false;
  }
});

$('logout-btn').addEventListener('click', async () => {
  try {
    await api('/api/auth/logout', { method: 'POST' });
  } catch (err) {
    // A failed logout call still clears the client copy below.
  }
  onUnauthorized('signed out');
});

// --- startup ------------------------------------------------------------

async function enterApp() {
  $('auth-view').hidden = true;
  $('app').hidden = false;
  await Promise.all([refreshMe(), refreshModels(), refreshCharacters(), refreshConversations(), refreshUsage()]);
  await refreshCheckpoint();
  await loadConversation(state.conversations.length ? state.conversations[0].id : null);
}

async function refreshMe() {
  const me = await api('/api/me');
  state.user = me;
  $('profile-summary').textContent = me.display_name || me.email || 'Account';
  $('profile-name').textContent = me.display_name || '—';
  $('profile-email').textContent = me.email || '—';
  $('profile-tier').textContent = 'tier ' + me.tier + ' · geo ' + me.geo_tier + ' · ' + me.coins + ' coins';
  setBalance(me.coins);
  setQuietHours(false);
}

function setBalance(balance) {
  $('coin-balance').textContent = balance === undefined || balance === null ? '—' : String(balance);
}

function setQuietHours(on) {
  $('quiet-indicator').hidden = !on;
}

async function refreshUsage() {
  const usage = await api('/api/me/usage');
  state.usage = usage;
  renderUsageSnapshot(usage);
  $('strip-balance').textContent = String(usage.coins);
  $('strip-turns').textContent = usage.turns_used + ' / ' + usage.daily_cap;
  $('strip-cap').textContent = String(usage.daily_cap);
  $('strip-heavy').textContent = String(usage.heavy_turns_used);
  $('strip-budget').textContent = String(usage.session_budget);
  $('tier-note').textContent = 'Current tier: ' + usage.tier + ' · day ' + usage.day +
    ' · checkpoints seen ' + usage.checkpoints_seen + ' · quiet hours ' + (usage.quiet_hours ? 'active' : 'off');
  setBalance(usage.coins);
  setQuietHours(!!usage.quiet_hours);
  return usage;
}

// renderUsageSnapshot paints the gate state as tiles. Every value comes from
// the server snapshot; the client computes nothing about the caps.
function renderUsageSnapshot(usage) {
  const box = $('usage-snapshot');
  clear(box);
  const tiles = [
    ['balance', usage.coins + ' coins'],
    ['turns used', usage.turns_used + ' / ' + usage.daily_cap],
    ['heavy turns', usage.heavy_turns_used],
    ['session budget', usage.session_budget],
    ['checkpoints seen', usage.checkpoints_seen],
    ['geo tier', usage.geo_tier],
    ['quiet hours', usage.quiet_hours ? 'active' : 'off'],
    ['tier', usage.tier],
    ['day', usage.day],
  ];
  for (const [k, v] of tiles) {
    const tile = make('div', 'tile');
    tile.appendChild(make('div', 'k', k));
    tile.appendChild(make('div', 'v', v));
    box.appendChild(tile);
  }
}

async function refreshModels() {
  const out = await api('/api/models');
  state.models = out.data || [];
  const sel = $('model-select');
  const wanted = sel.value;
  clear(sel);
  // An explicit "server default" option, sent as an empty model string so the
  // backend applies its own configured default. The list order is not a
  // preference order -- on this deployment the first entry is an embedding
  // model, and defaulting a chat to it would just fail.
  const dflt = make('option', null, 'server default');
  dflt.value = '';
  sel.appendChild(dflt);
  for (const m of state.models) {
    const opt = make('option', null, m.id + (m.heavy ? '  (heavy · ' + m.cost_coins + ' coins)' : '  (light)'));
    opt.value = m.id;
    sel.appendChild(opt);
  }
  if (wanted && state.models.some((m) => m.id === wanted)) sel.value = wanted;
  $('model-note').textContent = state.models.length
    ? 'Models: ' + state.models.map((m) => m.id + (m.heavy ? '*' : '')).join(', ') + '  (* costs coins)'
    : 'No models reported by the backend.';
}

async function refreshCharacters() {
  const out = await api('/api/characters');
  state.characters = out.characters || [];
  renderSearchResults();
}

async function refreshConversations() {
  const out = await api('/api/conversations');
  state.conversations = out.conversations || [];
  renderChatList();
}

function currentConversation() {
  return state.conversations.find((c) => c.id === state.conversationId) || null;
}

function renderChatList() {
  const list = $('chat-list');
  clear(list);
  if (!state.conversations.length) {
    list.appendChild(make('li', 'muted tiny', 'No chats yet.'));
    return;
  }
  for (const c of state.conversations) {
    const li = make('li');
    const btn = make('button', 'chat-item' + (c.id === state.conversationId ? ' current' : ''), c.title || 'Untitled');
    btn.type = 'button';
    btn.dataset.conversationId = c.id;
    btn.addEventListener('click', () => { loadConversation(c.id); });
    li.appendChild(btn);
    const sub = make('span', 'tiny muted', c.model + ' · ' + when(c.updated_at || c.created_at));
    li.appendChild(sub);
    list.appendChild(li);
  }
}

$('new-chat-btn').addEventListener('click', async () => {
  if (state.busy) return;
  state.busy = true;
  try {
    const conv = await api('/api/conversations', {
      method: 'POST',
      body: { title: 'New chat', model: $('model-select').value || '', character_id: state.characterId || null },
    });
    await refreshConversations();
    state.characterId = conv.character_id || '';
    await loadConversation(conv.id);
    switchView('chat');
  } catch (err) {
    toast(err.message, 'error');
  } finally {
    state.busy = false;
  }
});

async function loadConversation(id) {
  state.conversationId = id || null;
  const conv = currentConversation();
  state.characterId = conv && conv.character_id ? conv.character_id : '';
  $('chat-title').textContent = conv ? (conv.title || 'Untitled') : 'New chat';
  if (conv && conv.model) $('model-select').value = conv.model;
  state.messages = [];
  clear($('messages'));
  if (id) {
    const out = await api('/api/conversations/' + encodeURIComponent(id) + '/messages');
    state.messages = out.messages || [];
  }
  renderMessages();
  renderChatList();
}

function renderMessages() {
  const list = $('messages');
  clear(list);
  for (const m of state.messages) {
    list.appendChild(messageNode(m.role, m.content));
  }
  if (!state.messages.length) {
    const empty = make('li', 'muted');
    empty.appendChild(make('p', null, 'No turns yet. Say something to begin.'));
    list.appendChild(empty);
  }
  list.scrollTop = list.scrollHeight;
}

// messageNode builds one bubble. Content is assigned as a text node.
function messageNode(role, content) {
  const li = make('li', 'msg msg-' + role);
  li.appendChild(make('span', 'msg-role', role));
  li.appendChild(make('span', 'msg-body', content));
  return li;
}

// --- character search ---------------------------------------------------

function renderSearchResults() {
  const box = $('search-results');
  clear(box);
  const q = $('char-search').value.trim().toLowerCase();
  if (!q) {
    box.hidden = true;
    return;
  }
  const hits = state.characters.filter((c) =>
    (c.name || '').toLowerCase().includes(q) ||
    (c.creator || '').toLowerCase().includes(q) ||
    (Array.isArray(c.tags) ? c.tags.join(' ') : '').toLowerCase().includes(q));
  box.hidden = false;
  if (!hits.length) {
    box.appendChild(make('li', 'muted tiny', 'No character matches.'));
    return;
  }
  for (const c of hits) {
    const li = make('li');
    const btn = make('button', 'chat-item', c.name);
    btn.type = 'button';
    btn.addEventListener('click', () => startChatWithCharacter(c));
    li.appendChild(btn);
    li.appendChild(make('span', 'tiny muted', (c.creator || 'unknown creator') + ' · ' + (c.owner_source || '')));
    box.appendChild(li);
  }
}

async function startChatWithCharacter(character) {
  if (state.busy) return;
  state.busy = true;
  try {
    const conv = await api('/api/conversations', {
      method: 'POST',
      body: { title: character.name, model: $('model-select').value || '', character_id: character.id },
    });
    state.characterId = character.id;
    await refreshConversations();
    await loadConversation(conv.id);
    // Seed the canvas with the card's first message, as the card intends.
    if (character.first_mes) {
      state.messages.push({ role: 'assistant', content: character.first_mes });
      renderMessages();
    }
    switchView('chat');
  } catch (err) {
    toast(err.message, 'error');
  } finally {
    state.busy = false;
  }
}

$('char-search').addEventListener('input', renderSearchResults);

// --- views --------------------------------------------------------------

function switchView(name) {
  state.view = name;
  for (const v of ['chat', 'memory', 'usage', 'import']) {
    $('view-' + v).hidden = v !== name;
  }
  for (const btn of document.querySelectorAll('.tool')) {
    btn.classList.toggle('active', btn.dataset.view === name);
  }
  if (name === 'memory') refreshMemory();
  if (name === 'usage') refreshUsageView();
}

for (const btn of document.querySelectorAll('.tool')) {
  btn.addEventListener('click', () => switchView(btn.dataset.view));
}

// --- chat / streaming ---------------------------------------------------

$('composer').addEventListener('submit', (ev) => {
  ev.preventDefault();
  sendTurn();
});

$('composer-input').addEventListener('keydown', (ev) => {
  if (ev.key === 'Enter' && !ev.shiftKey) {
    ev.preventDefault();
    sendTurn();
  }
});

// characterPrefix builds the static block for the prompt prefix (WS3 §3): it
// is byte-identical across turns so the upstream KV cache can hit.
function characterPrefix() {
  const c = state.characters.find((x) => x.id === state.characterId);
  if (!c) return '';
  const parts = [
    'You are ' + c.name + '.',
    c.description ? 'Description: ' + c.description : '',
    c.personality ? 'Personality: ' + c.personality : '',
    c.scenario ? 'Scenario: ' + c.scenario : '',
    c.lorebook ? 'Lorebook: ' + c.lorebook : '',
  ];
  return parts.filter(Boolean).join('\n');
}

function buildRequestMessages(text) {
  const msgs = state.messages
    .filter((m) => m.role === 'user' || m.role === 'assistant' || m.role === 'system')
    .map((m) => ({ role: m.role, content: m.content }));
  msgs.push({ role: 'user', content: text });
  return msgs;
}

// ensureConversation gives a turn a conversation to live in. Without it the
// backend creates one implicitly per request, and the client would never learn
// its id -- so each turn would land in its own stray conversation.
async function ensureConversation(text) {
  if (state.conversationId || state.busy) return;
  state.busy = true;
  try {
    const conv = await api('/api/conversations', {
      method: 'POST',
      body: {
        title: text.length > 48 ? text.slice(0, 48) : text,
        model: $('model-select').value || '',
        character_id: state.characterId || null,
      },
    });
    state.conversationId = conv.id;
    if (conv.character_id) state.characterId = conv.character_id;
    $('chat-title').textContent = conv.title;
    await refreshConversations();
  } catch (err) {
    // Not fatal: with no conversation_id the backend still persists the turn
    // into an implicit conversation. Losing the grouping is better than
    // refusing to chat.
    toast('Could not create a chat for this turn; the backend will file it under a new one.', 'warn');
  } finally {
    state.busy = false;
  }
}

async function sendTurn() {
  const input = $('composer-input');
  const text = input.value.trim();
  if (!text || state.streaming) return;
  input.value = '';
  await ensureConversation(text);
  state.streaming = true;
  $('send-btn').disabled = true;

  state.messages.push({ role: 'user', content: text });
  // Re-render rather than appending one node: this is also what drops the
  // "no turns yet" placeholder.
  renderMessages();
  const bubble = messageNode('assistant', '');
  $('messages').appendChild(bubble);
  $('messages').scrollTop = $('messages').scrollHeight;
  $('strip-spent').textContent = '…';

  const payload = {
    model: $('model-select').value || '',
    messages: buildRequestMessages(text),
    stream: true,
    metadata: {
      conversation_id: state.conversationId || '',
      character_id: state.characterId || '',
      group_chat: false,
      prefix: characterPrefix(),
    },
  };

  let res;
  try {
    res = await fetch('/v1/chat/completions', {
      method: 'POST',
      headers: authHeaders(true),
      body: JSON.stringify(payload),
    });
  } catch (err) {
    finishStream(bubble, 'Could not reach the server. The turn was not sent.');
    return;
  }

  if (res.status === 402) {
    // Payment required is a normal outcome, not a crash: the gate wants coins or
    // an ad. needs_ad and balance are hoisted to the top level for this reason.
    const data = await readJSON(res);
    const plat = data.platform || {};
    applyPlatform(plat);
    if (typeof data.balance === 'number') setBalance(data.balance);
    const needAd = data.needs_ad !== undefined ? data.needs_ad : plat.needs_ad;
    const reason = (data.error && data.error.message) || 'Turn refused by the usage gate.';
    finishStream(bubble, reason);
    toast(reason + (needAd ? ' Watch an ad to earn coins, or buy a heavier model.' : ' Balance is short.'), 'warn');
    if (needAd) openCheckpoint();
    else refreshUsage();
    return;
  }

  if (res.status === 401) {
    finishStream(bubble, '');
    onUnauthorized('token rejected');
    return;
  }

  if (res.status === 429) {
    const wait = res.headers.get('Retry-After');
    const data = await readJSON(res);
    finishStream(bubble, (data && data.error && data.error.message) || 'rate limited');
    toast('Rate limited — retry in ' + (wait || 'a little') + 's.', 'warn');
    return;
  }

  if (!res.ok) {
    const data = await readJSON(res);
    finishStream(bubble, (data && data.error && data.error.message) || ('HTTP ' + res.status));
    return;
  }

  await readStream(res, bubble);
}

async function readJSON(res) {
  try {
    return await res.json();
  } catch (err) {
    return null;
  }
}

// readStream consumes the SSE body incrementally and appends deltas as they
// arrive. The trailing metadata chunk carries `platform`, which is the only
// place a streaming client learns the new balance or that a checkpoint is due.
async function readStream(res, bubble) {
  const bodySpan = bubble.querySelector('.msg-body');
  let full = '';
  let sawPlatform = false;
  let streamError = null;

  if (!res.body) {
    const data = await readJSON(res);
    full = ((data.choices || [])[0] || {}).message ? data.choices[0].message.content || '' : '';
    applyPlatform(data.platform || {});
  } else {
    const reader = res.body.getReader();
    const decoder = new TextDecoder();
    let buffer = '';
    for (;;) {
      let chunk;
      try {
        chunk = await reader.read();
      } catch (err) {
        streamError = 'The stream was interrupted after ' + full.length + ' characters.';
        break;
      }
      if (chunk.done) break;
      buffer += decoder.decode(chunk.value, { stream: true });

      // SSE frames are separated by a blank line.
      let split;
      while ((split = buffer.indexOf('\n\n')) !== -1) {
        const frame = buffer.slice(0, split);
        buffer = buffer.slice(split + 2);
        const payload = parseSSEFrame(frame);
        if (payload === undefined) continue;
        if (payload === '[DONE]') continue;
        if (payload.error) {
          streamError = payload.error.message || 'the model backend reported an error';
          continue;
        }
        if (payload.platform) {
          // Trailing state chunk: balance, spend, quiet hours, checkpoint.
          sawPlatform = true;
          applyPlatform(payload.platform);
        }
        const choice = (payload.choices || [])[0];
        const delta = choice && choice.delta ? choice.delta.content : null;
        if (delta) {
          full += delta;
          bodySpan.textContent = full;
          $('messages').scrollTop = $('messages').scrollHeight;
        }
      }
    }
  }

  if (streamError) {
    finishStream(bubble, streamError + (full ? ' The partial reply above was kept.' : ''));
    return;
  }
  if (full) state.messages.push({ role: 'assistant', content: full });
  finishStream(bubble, full ? '' : 'The model returned an empty reply.');
  if (!sawPlatform) refreshUsage();
}

function parseSSEFrame(frame) {
  const dataLines = [];
  for (const line of frame.split('\n')) {
    if (line.startsWith('data:')) dataLines.push(line.slice(5).trim());
  }
  if (!dataLines.length) return undefined;
  const raw = dataLines.join('\n');
  if (raw === '[DONE]') return '[DONE]';
  try {
    return JSON.parse(raw);
  } catch (err) {
    return undefined;
  }
}

function finishStream(bubble, problem) {
  const bodySpan = bubble.querySelector('.msg-body');
  if (problem && !bodySpan.textContent) {
    bodySpan.textContent = problem;
    bubble.classList.add('msg-error');
  }
  // A stream that ended early (backend error, dropped connection) never sends
  // the trailing platform chunk, so clear the pending marker rather than
  // leaving it spinning forever.
  if ($('strip-spent').textContent === '…') $('strip-spent').textContent = '—';
  state.streaming = false;
  $('send-btn').disabled = false;
  refreshUsage();
  refreshConversations();
  // Ask for the checkpoint directly rather than trusting the stream to have
  // carried it. The trailing platform chunk is the fast path, but the
  // authoritative answer is always this GET.
  refreshCheckpoint();
}

// applyPlatform updates the UI from the server's platform metadata. This is
// authoritative for the balance: the client never computes coin arithmetic.
function applyPlatform(plat) {
  if (!plat) return;
  if (typeof plat.balance === 'number') setBalance(plat.balance);
  if (typeof plat.coins_spent === 'number') $('strip-spent').textContent = String(plat.coins_spent);
  if (typeof plat.quiet_hours === 'boolean') setQuietHours(plat.quiet_hours);
  if (plat.checkpoint) {
    state.pendingCheckpoint = plat.checkpoint;
    $('strip-ad').hidden = false;
  }
  if (plat.needs_ad) $('strip-ad').hidden = false;
}

$('model-select').addEventListener('change', () => {
  const m = state.models.find((x) => x.id === $('model-select').value);
  if (m && m.heavy) {
    toast('"' + m.id + '" is a heavy model: ' + m.cost_coins + ' coins per turn.', 'warn');
  }
});

// The strip indicator is the affordance for an ad that the gate has flagged but
// not yet taken. Clicking it is how the user opts in; it never auto-plays.
$('strip-ad').addEventListener('click', () => openCheckpoint());

// --- memory cards -------------------------------------------------------

function refreshMemory() {
  api('/api/memory/cards').then(renderMemory).catch((err) => toast(err.message, 'error'));
}

function renderMemory(out) {
  const body = $('memory-body');
  clear(body);
  const cards = out.cards || [];

  const superseded = cards.filter((c) => c.superseded_by || c.is_active === false);
  $('superseded-count').textContent = String(superseded.length);

  const active = cards.filter((c) => c.is_active !== false);
  if (!active.length) {
    body.appendChild(make('p', 'muted', 'No active memory cards yet. They are extracted after a turn.'));
    return;
  }

  const groups = new Map();
  for (const c of active) {
    const key = c.slot_key || (c.subject + ' / ' + (c.predicate || c.kind || 'fact'));
    if (!groups.has(key)) groups.set(key, []);
    groups.get(key).push(c);
  }

  for (const [slot, list] of groups) {
    const section = make('section', 'slot');
    const head = make('h3', 'slot-head');
    head.appendChild(make('span', 'slot-key', slot));
    head.appendChild(make('span', 'hint', list.length + ' ' + plural(list.length, 'card', 'cards')));
    section.appendChild(head);
    for (const c of list) {
      section.appendChild(memoryCardNode(c));
    }
    body.appendChild(section);
  }
}

function memoryCardNode(card) {
  const row = make('div', 'card');
  const line = make('div', 'card-line');

  line.appendChild(make('span', 'badge badge-layer', card.layer || 'L3'));
  line.appendChild(make('span', 'badge badge-kind', card.kind || 'fact'));

  if (card.predicate) {
    const triple = make('span', 'triple');
    triple.appendChild(make('b', null, card.subject || '—'));
    triple.appendChild(make('span', 'pred', card.predicate));
    triple.appendChild(make('span', null, card.object || ''));
    line.appendChild(triple);
  } else {
    line.appendChild(make('span', 'card-text', card.content || card.subject || ''));
  }
  row.appendChild(line);

  const meta = make('div', 'card-meta');
  meta.appendChild(confidenceIndicator(card.confidence));
  meta.appendChild(make('span', 'tiny muted', 'valid from ' + when(card.valid_from)));
  if (card.conversation_id) {
    meta.appendChild(make('span', 'tiny muted', 'conversation ' + String(card.conversation_id).slice(0, 8)));
  }

  const del = make('button', 'danger tiny-btn', 'Delete');
  del.type = 'button';
  del.addEventListener('click', () => deleteMemoryCard(card.id));
  meta.appendChild(del);
  row.appendChild(meta);
  return row;
}

// confidenceIndicator renders the extractor's confidence as a text value plus a
// bar width. The width is a CSS custom property, not an inline style object,
// so there is no untrusted string in a style attribute.
function confidenceIndicator(value) {
  const wrap = make('span', 'conf');
  const pct = Math.max(0, Math.min(1, typeof value === 'number' ? value : 0));
  const bar = make('span', 'conf-bar');
  bar.style.setProperty('--fill', Math.round(pct * 100) + '%');
  bar.dataset.level = pct >= 0.8 ? 'high' : pct >= 0.5 ? 'mid' : 'low';
  bar.appendChild(make('span', 'conf-fill'));
  wrap.appendChild(bar);
  wrap.appendChild(make('span', 'tiny muted', 'confidence ' + Math.round(pct * 100) + '%'));
  return wrap;
}

async function deleteMemoryCard(id) {
  try {
    await api('/api/memory/cards/' + encodeURIComponent(id), { method: 'DELETE' });
    toast('Card deleted. The row is retained server-side for audit.', 'ok');
    refreshMemory();
  } catch (err) {
    toast(err.message, 'error');
  }
}

$('memory-refresh').addEventListener('click', refreshMemory);

// --- usage / subscription -----------------------------------------------

async function refreshUsageView() {
  try {
    await refreshUsage();
  } catch (err) {
    toast(err.message, 'error');
  }
  // Each table reports its own failure in place, so one broken panel cannot
  // blank out the others.
  try {
    const ledger = await api('/api/me/ledger');
    renderLedger(ledger.entries || []);
  } catch (err) {
    renderTableError($('ledger-table'), err.message);
  }
  try {
    const rewards = await api('/api/me/ad-rewards');
    renderAdRewards(rewards.rewards || []);
  } catch (err) {
    renderTableError($('ad-rewards-table'), err.message);
    toast('Ad reward history unavailable: ' + err.message, 'error');
  }
}

function renderTableError(table, message) {
  const tbody = table.querySelector('tbody');
  clear(tbody);
  const tr = make('tr');
  const td = make('td', 'error', message);
  td.colSpan = table.querySelectorAll('thead th').length;
  tr.appendChild(td);
  tbody.appendChild(tr);
}

function renderLedger(entries) {
  const tbody = $('ledger-table').querySelector('tbody');
  clear(tbody);
  if (!entries.length) {
    const tr = make('tr');
    const td = make('td', 'muted', 'No coin movements yet.');
    td.colSpan = 7;
    tr.appendChild(td);
    tbody.appendChild(tr);
    return;
  }
  for (const e of entries) {
    const tr = make('tr');
    tr.appendChild(make('td', 'tiny', when(e.created_at)));
    const delta = make('td', e.delta >= 0 ? 'pos' : 'neg', (e.delta >= 0 ? '+' : '') + e.delta);
    tr.appendChild(delta);
    tr.appendChild(make('td', null, String(e.balance)));
    tr.appendChild(make('td', null, e.reason || '—'));
    tr.appendChild(make('td', null, e.source || '—'));
    tr.appendChild(make('td', null, e.geo_tier || '—'));
    tr.appendChild(make('td', 'tiny', typeof e.multiplier === 'number' ? e.multiplier.toFixed(2) : '—'));
    tbody.appendChild(tr);
  }
}

function renderAdRewards(rows) {
  const tbody = $('ad-rewards-table').querySelector('tbody');
  clear(tbody);
  if (!rows.length) {
    const tr = make('tr');
    const td = make('td', 'muted', 'No ad rewards recorded yet.');
    td.colSpan = 6;
    tr.appendChild(td);
    tbody.appendChild(tr);
    return;
  }
  for (const r of rows) {
    const tr = make('tr');
    tr.appendChild(make('td', null, String(r.reward_coins)));
    tr.appendChild(make('td', 'tiny', r.completed_at ? when(r.completed_at) : '—'));
    tr.appendChild(make('td', 'tiny', typeof r.viewable_ratio === 'number' ? r.viewable_ratio.toFixed(2) : '—'));
    tr.appendChild(make('td', 'tiny', String(r.viewable_seconds ?? '—')));
    tr.appendChild(make('td', null, r.network || '—'));
    tr.appendChild(make('td', 'tiny', r.creative_id || '—'));
    tbody.appendChild(tr);
  }
}

$('usage-refresh').addEventListener('click', refreshUsageView);

async function subscribe(tier) {
  try {
    const out = await api('/api/me/subscription', { method: 'POST', body: { tier } });
    toast('Subscribed: ' + out.tier + ' (subscription ' + out.subscription_id + ')', 'ok');
    await refreshMe();
    await refreshUsageView();
  } catch (err) {
    toast(err.message, 'error');
  }
}

$('sub-temporal').addEventListener('click', () => subscribe('temporal'));
$('sub-power').addEventListener('click', () => subscribe('power'));

// --- ad checkpoint ------------------------------------------------------

// The reward here pays for genuinely watching an ad. There is intentionally no
// quiz, no scoring, no click-tracking and no fabricated interaction events:
// inventing engagement to move eCPM is ad fraud, and it would also invalidate
// the impression the platform reports to the network. What is reported is
// measured locally and unmodified.
//
// The block below is a PLACEHOLDER slot. A real rewarded-video SDK replaces it
// and supplies the creative, the MRC viewability measurement and the single
// impression per checkpoint. Until then viewable_ratio is reported as 0
// because a div cannot measure pixel viewability — claiming 1.0 would be a
// fabricated impression. With 0 the server records no impression at all, which
// is the honest behaviour for a placeholder.
const adWatch = {
  open: false,
  checkpoint: null,
  elapsedMs: 0,
  focusMs: 0,
  lastTick: 0,
  timer: null,
  sending: false,
};

function refreshCheckpoint() {
  return api('/api/ad/checkpoint')
    .then((out) => {
      if (out.due && out.checkpoint) {
        state.pendingCheckpoint = out.checkpoint;
        $('strip-ad').hidden = false;
      } else if (!state.pendingCheckpoint) {
        $('strip-ad').hidden = true;
      }
    })
    .catch(() => { /* the strip indicator simply stays as it was */ });
}

function openCheckpoint() {
  if (!state.pendingCheckpoint) {
    refreshCheckpoint().then(() => {
      if (state.pendingCheckpoint) openCheckpoint();
      else {
        // Honest outcome: the gate asked for an ad, but no checkpoint row is
        // payable right now (one is materialised only after a turn that falls
        // due). Coins are the other way to satisfy the gate.
        $('strip-ad').hidden = true;
        toast('The gate wants an ad, but no checkpoint is open for you yet. ' +
          'A checkpoint is created after a turn that falls due; coins are the other way through.', 'warn');
      }
    });
    return;
  }
  adWatch.checkpoint = state.pendingCheckpoint;
  adWatch.elapsedMs = 0;
  adWatch.focusMs = 0;
  adWatch.sending = false;
  adWatch.open = true;
  adWatch.lastTick = performance.now();
  $('ad-modal').hidden = false;
  $('ad-error').hidden = true;
  $('ad-watched').disabled = true;
  renderAdWatch();
  adWatch.timer = setInterval(tickAdWatch, 100);
  document.addEventListener('visibilitychange', onVisibility);
}

// tickAdWatch accrues elapsed wall time, and foreground time only while the tab
// is actually visible. Both numbers are reported as measured.
function tickAdWatch() {
  const now = performance.now();
  const dt = now - adWatch.lastTick;
  adWatch.lastTick = now;
  adWatch.elapsedMs += dt;
  if (document.visibilityState === 'visible') adWatch.focusMs += dt;
  renderAdWatch();
}

function renderAdWatch() {
  $('ad-elapsed').textContent = (adWatch.elapsedMs / 1000).toFixed(1) + 's';
  const ratio = adWatch.elapsedMs > 0 ? adWatch.focusMs / adWatch.elapsedMs : 0;
  $('ad-focus').textContent = (adWatch.focusMs / 1000).toFixed(1) + 's (' + Math.round(ratio * 100) + '%)';
  $('ad-tab').textContent = document.visibilityState;
  // The button unlocks after a moment of real watching; it never auto-submits.
  $('ad-watched').disabled = adWatch.elapsedMs < 1000 || adWatch.sending;
}

function onVisibility() {
  // Re-baseline the clock so the hidden interval is attributed honestly.
  adWatch.lastTick = performance.now();
  renderAdWatch();
}

function closeAdModal() {
  adWatch.open = false;
  clearInterval(adWatch.timer);
  adWatch.timer = null;
  document.removeEventListener('visibilitychange', onVisibility);
  $('ad-modal').hidden = true;
}

$('ad-later').addEventListener('click', () => {
  closeAdModal();
  state.pendingCheckpoint = null;
  $('strip-ad').hidden = true;
});

$('ad-watched').addEventListener('click', async () => {
  if (!adWatch.checkpoint || adWatch.sending) return;
  adWatch.sending = true;
  $('ad-watched').disabled = true;
  const ratio = adWatch.elapsedMs > 0 ? adWatch.focusMs / adWatch.elapsedMs : 0;

  // watch_ms is foreground time, not wall time: time spent in another tab was
  // not watching. focus_ratio is the share of the slot that was foregrounded.
  // tab_visible is read from the page at the moment of submission.
  const body = {
    network: 'placeholder',
    creative_id: '',
    viewable_ratio: 0,
    viewable_seconds: 0,
    watch_ms: Math.round(adWatch.focusMs),
    focus_ratio: Number(ratio.toFixed(3)),
    tab_visible: document.visibilityState === 'visible',
  };

  try {
    const out = await api('/api/ad/checkpoints/' + encodeURIComponent(adWatch.checkpoint.id) + '/complete', {
      method: 'POST',
      body,
    });
    closeAdModal();
    state.pendingCheckpoint = null;
    $('strip-ad').hidden = true;
    // Refresh first, report second: a later panel refresh must not overwrite
    // the reward message with its own error.
    await Promise.all([refreshUsage(), refreshUsageView(), refreshCheckpoint()]);
    toast('Rewarded ' + out.awarded + ' ' + plural(out.awarded, 'coin', 'coins') +
      (out.session_budget ? ' and ' + out.session_budget + ' session ' + plural(out.session_budget, 'turn', 'turns') : '') + '.', 'ok');
  } catch (err) {
    // 422 is the server's honest grading verdict; show it verbatim.
    $('ad-error').textContent = err.message + ' Keep the tab in the foreground and watch a little longer, then try again.';
    $('ad-error').hidden = false;
    adWatch.elapsedMs = 0;
    adWatch.focusMs = 0;
    adWatch.lastTick = performance.now();
    if (err.status === 404 || err.status === 409) {
      closeAdModal();
      state.pendingCheckpoint = null;
      $('strip-ad').hidden = true;
    }
  } finally {
    adWatch.sending = false;
    renderAdWatch();
  }
});

// --- import -------------------------------------------------------------

// decodeBase64 turns a base64 string into UTF-8 text without the deprecated
// escape()/unescape() pair, which mangles anything above U+00FF.
function decodeBase64(b64) {
  const bin = atob(b64.replace(/\s+/g, ''));
  const bytes = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
  return new TextDecoder().decode(bytes);
}

// readCardFromPNG pulls the character card JSON out of a PNG's tEXt chunk
// ("chara", base64) or iTXt ("chara"). It reads a local file only: the app
// never fetches anything, from this panel or anywhere else.
function readCardFromPNG(buffer) {
  const view = new DataView(buffer);
  const sig = [0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a];
  for (let i = 0; i < sig.length; i++) {
    if (view.getUint8(i) !== sig[i]) return null;
  }
  let offset = 8;
  while (offset + 8 <= view.byteLength) {
    const len = view.getUint32(offset);
    const type = String.fromCharCode(
      view.getUint8(offset + 4), view.getUint8(offset + 5),
      view.getUint8(offset + 6), view.getUint8(offset + 7));
    const dataStart = offset + 8;
    if (type === 'tEXt') {
      const bytes = new Uint8Array(buffer, dataStart, len);
      let z = 0;
      while (z < bytes.length && bytes[z] !== 0) z++;
      const keyword = new TextDecoder().decode(bytes.slice(0, z));
      if (keyword === 'chara' || keyword === 'ccv3') {
        return JSON.parse(decodeBase64(new TextDecoder().decode(bytes.slice(z + 1))));
      }
    } else if (type === 'iTXt') {
      const bytes = new Uint8Array(buffer, dataStart, len);
      const nulIdx = [];
      for (let i = 0; i < bytes.length && nulIdx.length < 3; i++) if (bytes[i] === 0) nulIdx.push(i);
      if (nulIdx.length === 3) {
        const keyword = new TextDecoder().decode(bytes.slice(0, nulIdx[0]));
        if (keyword === 'chara' || keyword === 'ccv3') {
          const text = new TextDecoder().decode(bytes.slice(nulIdx[2] + 1));
          return JSON.parse(text);
        }
      }
    } else if (type === 'IEND') {
      break;
    }
    offset = dataStart + len + 4;
  }
  return null;
}

// normaliseImportedJSON turns the shapes a user's disk can hold into the one
// payload POST /api/characters/import accepts. Recognised: an st-importer
// payload, a bare character card, and a transcript (either an array of turns
// or an object with `messages`). A transcript that also carries card fields
// keeps them, so the order of these checks matters.
function normaliseImportedJSON(parsed, filename) {
  const stem = filename.replace(/\.[^.]+$/, '') || 'Imported character';

  // An st-importer payload is already the API shape.
  if (parsed && typeof parsed === 'object' && !Array.isArray(parsed) && parsed.character_card) return parsed;

  const transcript = Array.isArray(parsed)
    ? parsed
    : (parsed && typeof parsed === 'object' && Array.isArray(parsed.messages) ? parsed.messages : null);

  if (transcript) {
    const history = transcript
      .filter((m) => m && typeof m.content === 'string' && m.content.trim())
      .map((m) => ({ role: String(m.role || 'user'), content: m.content }));
    const meta = (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) ? parsed : {};
    return {
      character_card: {
        name: meta.name || stem,
        creator: meta.creator || '',
        description: meta.description || '',
        personality: meta.personality || '',
        scenario: meta.scenario || '',
        first_mes: meta.first_mes || '',
        tags: Array.isArray(meta.tags) ? meta.tags : [],
        avatar_url: '',
        content_rating: meta.content_rating || '',
        lorebook: meta.lorebook || '',
      },
      imported_history: history,
      source: meta.source || 'file-import',
    };
  }

  // A bare card: {name, description, personality, scenario, first_mes, ...}
  if (parsed && typeof parsed === 'object' && (parsed.name || parsed.description)) {
    return {
      character_card: {
        name: parsed.name || filename,
        creator: parsed.creator || '',
        description: parsed.description || '',
        personality: parsed.personality || '',
        scenario: parsed.scenario || '',
        first_mes: parsed.first_mes || '',
        tags: Array.isArray(parsed.tags) ? parsed.tags : [],
        avatar_url: '',
        content_rating: parsed.content_rating || '',
        lorebook: parsed.lorebook || '',
      },
      source: 'file-import',
    };
  }

  return null;
}

$('import-file').addEventListener('change', async (ev) => {
  const file = ev.target.files && ev.target.files[0];
  const out = $('import-file-result');
  clear(out);
  out.hidden = false;
  if (!file) return;

  let payload = null;
  try {
    const buffer = await file.arrayBuffer();
    const isPNG = file.type === 'image/png' || /\.png$/i.test(file.name);
    if (isPNG) {
      const card = readCardFromPNG(buffer);
      if (!card) {
        out.appendChild(make('p', 'error', 'No embedded character card found in that PNG (expected a tEXt/iTXt "chara" chunk).'));
        return;
      }
      payload = normaliseImportedJSON(card.data ? card.data : card, file.name);
    } else {
      payload = normaliseImportedJSON(JSON.parse(new TextDecoder().decode(buffer)), file.name);
    }
  } catch (err) {
    out.appendChild(make('p', 'error', 'Could not read that file: ' + err.message));
    return;
  }

  if (!payload) {
    out.appendChild(make('p', 'error', 'Unrecognised JSON. Expected a character card, an st-importer payload, or a transcript of {role, content} entries.'));
    return;
  }
  // Show the user exactly what will be sent, and let them edit before posting.
  $('import-json').value = JSON.stringify(payload, null, 2);
  out.appendChild(make('p', 'ok', 'Loaded ' + file.name + '. The payload is in the box below — review it, then press Import.'));
});

$('import-preview').addEventListener('click', () => {
  const out = $('import-result');
  clear(out);
  out.hidden = false;
  let parsed;
  try {
    parsed = JSON.parse($('import-json').value);
  } catch (err) {
    out.appendChild(make('p', 'error', 'Not valid JSON: ' + err.message));
    return;
  }
  if (!parsed || typeof parsed !== 'object' || !parsed.character_card || !parsed.character_card.name) {
    out.appendChild(make('p', 'error', 'character_card.name is required by POST /api/characters/import.'));
    return;
  }
  const card = parsed.character_card;
  const dl = make('dl', 'kv');
  dl.appendChild(make('dt', null, 'name'));
  dl.appendChild(make('dd', null, card.name));
  dl.appendChild(make('dt', null, 'creator'));
  dl.appendChild(make('dd', null, card.creator || '—'));
  dl.appendChild(make('dt', null, 'history'));
  dl.appendChild(make('dd', null, String((parsed.imported_history || []).length) + ' ' + plural((parsed.imported_history || []).length, 'message', 'messages')));
  dl.appendChild(make('dt', null, 'source'));
  dl.appendChild(make('dd', null, parsed.source || 'import'));
  out.appendChild(dl);
  out.appendChild(make('p', 'muted tiny', 'Valid. Import will create the character and a conversation carrying the history.'));
});

$('import-submit').addEventListener('click', async () => {
  const out = $('import-result');
  clear(out);
  out.hidden = false;
  let parsed;
  try {
    parsed = JSON.parse($('import-json').value);
  } catch (err) {
    out.appendChild(make('p', 'error', 'Not valid JSON: ' + err.message));
    return;
  }
  $('import-submit').disabled = true;
  try {
    const res = await api('/api/characters/import', { method: 'POST', body: parsed });
    out.appendChild(make('p', 'ok', 'Imported "' + (res.character && res.character.name) + '": ' +
      res.messages + ' ' + plural(res.messages, 'message', 'messages') + ' restored into conversation ' +
      String(res.conversation_id).slice(0, 8) + '.'));
    state.characterId = res.character.id;
    await refreshCharacters();
    await refreshConversations();
    await loadConversation(res.conversation_id);
  } catch (err) {
    out.appendChild(make('p', 'error', 'Import failed: ' + err.message));
  } finally {
    $('import-submit').disabled = false;
  }
});

// --- boot ---------------------------------------------------------------

async function boot() {
  if (!token) {
    setAuthMode('login');
    showAuth();
    return;
  }
  $('app').hidden = false;
  $('auth-view').hidden = true;
  try {
    // Probe the session: a stale token answers 401 and onUnauthorized shows login.
    await refreshMe();
    await enterApp();
  } catch (err) {
    if (err.status === 0) {
      $('app').hidden = true;
      $('auth-view').hidden = false;
      $('auth-error').textContent = err.message;
      $('auth-error').hidden = false;
    }
  }
}

boot();
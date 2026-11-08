'use strict';

/**
 * Integration tests for the main process.
 *
 * main.js is loaded with a stubbed `electron` module so the real wiring
 * (IPC registration, command handling, transcript merge, provider dispatch)
 * runs without a display server, audio devices or network access.
 */

const test = require('node:test');
const assert = require('node:assert/strict');
const path = require('node:path');
const Module = require('node:module');

const APP_DIR = path.join(__dirname, '..', '..', 'app');

/* ------------------------- electron stub ------------------------- */

const handlers = new Map();
const sent = [];
const windows = [];
let clipboardText = '';

function makeWindow() {
  return {
    webContents: { send: (channel, payload) => sent.push([channel, payload]) },
    isDestroyed: () => false,
    isVisible: () => true,
    showInactive() {},
    show() {},
    hide() {},
    setBounds() {},
    setAlwaysOnTop() {},
    setVisibleOnAllWorkspaces() {},
    setContentProtection() {},
    loadFile() {},
    on() {},
    once(event, cb) { if (event === 'ready-to-show') cb(); },
  };
}

const electronStub = {
  app: {
    requestSingleInstanceLock: () => true,
    whenReady: () => Promise.resolve(),
    on() {},
    quit() {},
    getPath: () => '/tmp/ai-overlay-test',
  },
  BrowserWindow: class {
    constructor() {
      this.win = makeWindow();
      windows.push(this.win);
      return this.win;
    }
  },
  ipcMain: {
    handle: (channel, handler) => handlers.set(channel, handler),
  },
  screen: {
    getPrimaryDisplay: () => ({ workArea: { x: 0, y: 0, width: 1920, height: 1080 } }),
    on() {},
  },
  shell: {},
  nativeTheme: {},
  clipboard: { writeText: (text) => { clipboardText = text; } },
};

async function loadMain(env = {}) {
  for (const key of Object.keys(require.cache)) {
    if (key.startsWith(APP_DIR)) delete require.cache[key];
  }
  const originalLoad = Module._load;
  Module._load = function patched(request, parent, isMain) {
    if (request === 'electron') return electronStub;
    return originalLoad(request, parent, isMain);
  };
  const savedEnv = { ...process.env };
  Object.assign(process.env, env);
  let mod;
  try {
    mod = require(path.join(APP_DIR, 'main.js'));
  } finally {
    Module._load = originalLoad;
    for (const key of Object.keys(env)) delete process.env[key];
    Object.assign(process.env, savedEnv);
  }
  // Let the whenReady().then(...) chain in main.js run before assertions.
  await new Promise((resolve) => setImmediate(resolve));
  await new Promise((resolve) => setImmediate(resolve));
  return mod;
}

/** Electron IPC handlers take (event, payload); call them the same way. */
function invoke(channel, payload) {
  const handler = handlers.get(channel);
  assert.ok(handler, `no handler registered for ${channel}`);
  return handler({}, payload);
}

function lastState() {
  const messages = sent.filter(([channel]) => channel === 'state:changed');
  return messages[messages.length - 1][1];
}

/* ----------------------------- tests ----------------------------- */

test('main: registers every IPC channel the renderers call', async () => {
  await loadMain();
  for (const channel of [
    'state:get', 'state:set', 'ask', 'ask:vision', 'profile:set', 'tab:set',
    'view:set', 'mode:set', 'mode:cycle', 'menu:set', 'menu:action',
    'capture:toggle', 'end:request',
    'end:cancel', 'end:confirm', 'hide', 'show', 'listening:toggle',
    'visible:toggle', 'pill:toggle', 'gallery:open', 'clipboard:write',
  ]) {
    assert.ok(handlers.has(channel), `missing ipc channel ${channel}`);
  }
});

test('main: state:get returns the sheet payload', async () => {
  await loadMain();
  const payload = await invoke('state:get');
  assert.equal(payload.state, 'idle');
  assert.equal(payload.view, 'answer');
  assert.equal(payload.captureHidden, true);
  assert.equal(payload.hidden, false);
  assert.ok(payload.surfaces);
  assert.equal(payload.surfaces.panel, true);
  assert.equal(payload.session.name.length > 0, true);
  assert.ok(['gemini', 'ollama', 'llamacpp'].includes(payload.provider));
});

test('main: the session name can be set from the environment', async () => {
  const main = await loadMain({ AI_OVERLAY_SESSION: 'Acme · renewal' });
  assert.equal(main.session.name, 'Acme · renewal');
});

test('main: capture starts hidden unless explicitly disabled', async () => {
  const on = await loadMain();
  assert.equal(on.session.captureHidden, true);
  const off = await loadMain({ AI_OVERLAY_CAPTURE_HIDDEN: '0' });
  assert.equal(off.session.captureHidden, false);
});

test('main: profile:set updates the session profile and pushes state', async () => {
  const main = await loadMain();
  await invoke('profile:set', { role: 'engineer', company: 'Acme', jobDescription: 'JD' });
  assert.equal(main.session.profile.role, 'engineer');
  assert.equal(main.session.profile.jobDescription, 'JD');
  assert.equal(lastState().session.name, main.session.name);
});

test('main: tab:set maps to the transcript and answer views', async () => {
  const main = await loadMain();
  await invoke('tab:set', 'transcript');
  assert.equal(main.session.view, 'transcript');
  await invoke('tab:set', 'answer');
  assert.equal(main.session.view, 'answer');
});

test('main: view:set accepts sheet views and ignores unknown ones', async () => {
  const main = await loadMain();
  for (const view of ['answer', 'why', 'more', 'stealth', 'transcript', 'end-confirm']) {
    assert.equal(main.setView(view), view);
  }
  assert.equal(main.setView('nope'), 'end-confirm');
});

test('main: opening the more view opens the menu, other views close it', async () => {
  const main = await loadMain();
  main.setView('more');
  assert.equal(main.session.menuOpen, true);
  main.setView('answer');
  assert.equal(main.session.menuOpen, false);
});

test('main: menu:set toggles between more and answer', async () => {
  const main = await loadMain();
  assert.equal(await invoke('menu:set', true), true);
  assert.equal(main.session.view, 'more');
  assert.equal(await invoke('menu:set', false), false);
  assert.equal(main.session.view, 'answer');
});

test('main: menu:action rejects unknown ids without calling the provider', async () => {
  const main = await loadMain();
  const result = await main.runMenuAction('definitely-not-real');
  assert.equal(result.ok, false);
  assert.match(result.error, /unknown action/);
});

test('main: the four menu actions are wired and ask distinct questions', async () => {
  const main = await loadMain();
  const originalFetch = global.fetch;
  const prompts = [];
  global.fetch = async (url, init) => {
    const body = JSON.parse(init.body);
    prompts.push(body.messages[body.messages.length - 1].content);
    return { ok: true, status: 200, json: async () => ({ message: { content: 'answer' } }) };
  };
  try {
    for (const id of ['follow-ups', 'fact-check', 'who', 'recap']) {
      const result = await main.runMenuAction(id);
      assert.equal(result.ok, true, `${id} should answer`);
      assert.equal(main.session.menuOpen, false);
    }
  } finally {
    global.fetch = originalFetch;
  }
  assert.equal(prompts.length, 4);
  assert.equal(new Set(prompts).size, 4);
  assert.match(prompts[0], /follow-up/);
  assert.match(prompts[1], /Fact check/);
});

test('main: capture:toggle flips the stealth switch', async () => {
  const main = await loadMain();
  assert.equal(main.session.captureHidden, true);
  assert.equal(await invoke('capture:toggle'), false);
  assert.equal(await invoke('capture:toggle'), true);
});

test('main: hide collapses to the pill, show restores the panel', async () => {
  const main = await loadMain();
  await invoke('hide');
  assert.equal(main.store.state, 'hidden');
  assert.equal(main.buildPayload().surfaces.minimized, true);
  assert.equal(main.buildPayload().surfaces.panel, false);

  await invoke('show');
  assert.equal(main.store.state, 'idle');
  assert.equal(main.buildPayload().surfaces.panel, true);
});

test('main: visible:toggle reports the new visibility', async () => {
  const main = await loadMain();
  const after = await invoke('visible:toggle');
  assert.equal(after, false);
  assert.equal(main.store.state, 'hidden');
  assert.equal(await invoke('visible:toggle'), true);
});

test('main: the end flow confirms, cancels and resets the session', async () => {
  const main = await loadMain();
  await invoke('end:request');
  assert.equal(main.session.endConfirm, true);
  await invoke('end:cancel');
  assert.equal(main.session.endConfirm, false);

  await invoke('end:request');
  await invoke('end:confirm');
  assert.equal(main.session.endConfirm, false);
  assert.equal(main.session.view, 'answer');
  assert.equal(main.session.transcript.live, false);
});

test('main: commands drive listening, visibility and the transcript view', async () => {
  const main = await loadMain();

  main.handleCommand({ cmd: 'hide' });
  assert.equal(main.store.state, 'hidden');
  main.handleCommand({ cmd: 'show' });
  assert.equal(main.store.state, 'idle');

  main.handleCommand({ cmd: 'transcript' });
  assert.equal(main.session.view, 'transcript');
  main.handleCommand({ cmd: 'transcript' });
  assert.equal(main.session.view, 'answer');

  main.handleCommand({ cmd: 'toggle-stealth' });
  assert.equal(main.session.captureHidden, false);
});

test('main: command channel ignores unknown commands without crashing', async () => {
  const main = await loadMain();
  assert.doesNotThrow(() => main.handleCommand({ cmd: 'definitely-not-real' }));
});

test('main: appendEntries merges diarized words and names the speakers', async () => {
  const main = await loadMain();
  const added = main.appendEntries({
    words: [
      { text: 'Six', start: 0.2, end: 0.5 },
      { text: 'weeks', start: 0.5, end: 0.9 },
      { text: 'is', start: 1.6, end: 1.8 },
      { text: 'long.', start: 1.8, end: 2.1 },
    ],
    turns: [
      { speaker: 0, start: 0, end: 1.2 },
      { speaker: 1, start: 1.2, end: 2.5 },
    ],
    micWords: [{ text: 'Understood.', start: 2.2, end: 2.6 }],
  });

  assert.equal(added, true);
  assert.equal(main.session.transcript.entries.length, 3);
  assert.equal(main.session.transcript.entries[0].label, 'Speaker 1');
  assert.equal(main.session.transcript.entries[1].label, 'Speaker 2');
  assert.equal(main.session.transcript.entries[2].label, 'You');
  assert.equal(main.session.transcript.live, true);
});

test('main: each chunk is offset by the chunk length', async () => {
  const main = await loadMain();
  const words = [{ text: 'one', start: 0, end: 0.5 }];
  const turns = [{ speaker: 0, start: 0, end: 1 }];
  main.appendEntries({ words, turns, micWords: [] });
  main.appendEntries({ words, turns, micWords: [] });
  assert.equal(main.session.transcript.entries[0].start, 0);
  assert.equal(main.session.transcript.entries[1].start, 5);
});

test('main: diarized speakers become participant tiles, in first-seen order', async () => {
  const main = await loadMain();
  main.appendEntries({
    words: [
      { text: 'a', start: 0, end: 0.3 },
      { text: 'b', start: 1, end: 1.3 },
      { text: 'c', start: 2, end: 2.3 },
    ],
    turns: [
      { speaker: 1, start: 0, end: 0.5 },
      { speaker: 0, start: 0.5, end: 1.5 },
      { speaker: 1, start: 1.5, end: 3 },
    ],
    micWords: [],
  });
  const speakers = main.session.participants.filter((p) => p.speaker !== 'self');
  assert.deepEqual(speakers.map((p) => p.speaker), [1, 0]);
  assert.equal(speakers[0].name, 'Speaker 2');
});

test('main: whisper fallback segments become Call entries', async () => {
  const main = await loadMain();
  const added = main.appendEntries({
    segments: [
      { start: 0.2, end: 1.4, text: 'Hello there.' },
      { start: 1.5, end: 2.8, text: 'Thanks.' },
    ],
  });
  assert.equal(added, true);
  assert.deepEqual(main.session.transcript.entries.map((e) => e.label), ['Call', 'Call']);
  assert.equal(main.session.transcript.entries[1].start, 1.5);
});

test('main: empty results never add transcript entries', async () => {
  const main = await loadMain();
  assert.equal(main.appendEntries(null), false);
  assert.equal(main.appendEntries({ words: [], turns: [], micWords: [] }), false);
  assert.equal(main.appendEntries({ segments: [{ start: 0, end: 1, text: '  ' }] }), false);
  assert.equal(main.session.transcript.entries.length, 0);
  assert.equal(main.session.audioOffset, 0);
});

test('main: ask routes to the selected provider and stores the answer', async () => {
  const main = await loadMain({ GEMINI_API_KEY: 'test-key' });

  const originalFetch = global.fetch;
  let captured = null;
  global.fetch = async (url, init) => {
    captured = { url, init };
    return {
      ok: true,
      status: 200,
      json: async () => ({ candidates: [{ content: { parts: [{ text: 'bulleted answer' }] } }] }),
    };
  };
  try {
    const result = await main.answerQuestion('what should I say?');
    assert.equal(result.ok, true);
    assert.equal(result.text, 'bulleted answer');
    assert.equal(main.session.answer, 'bulleted answer');
    assert.equal(main.session.view, 'answer');
    assert.ok(captured.url.includes('gemini-2.0-flash'));
    const body = JSON.parse(captured.init.body);
    const promptText = body.contents[0].parts.map((p) => p.text).join('\n');
    assert.ok(promptText.includes('what should I say?'));
  } finally {
    global.fetch = originalFetch;
  }
});

test('main: ask surfaces provider errors instead of throwing', async () => {
  const main = await loadMain({ GEMINI_API_KEY: 'test-key' });
  const originalFetch = global.fetch;
  global.fetch = async () => ({
    ok: false,
    status: 429,
    json: async () => ({ error: { message: 'quota exceeded' } }),
  });
  try {
    const result = await main.answerQuestion('q');
    assert.equal(result.ok, false);
    assert.match(result.error, /quota exceeded/);
  } finally {
    global.fetch = originalFetch;
  }
});

test('main: ask falls back to Ollama when no key is configured', async () => {
  const main = await loadMain({ OLLAMA_URL: 'http://127.0.0.1:11434', OLLAMA_MODEL: 'llama3.2' });
  const originalFetch = global.fetch;
  let captured = null;
  global.fetch = async (url, init) => {
    captured = { url, init };
    return { ok: true, status: 200, json: async () => ({ message: { content: 'local answer' } }) };
  };
  try {
    const result = await main.answerQuestion('hello');
    assert.equal(result.text, 'local answer');
    assert.ok(captured.url.endsWith('/api/chat'));
    assert.equal(JSON.parse(captured.init.body).model, 'llama3.2');
  } finally {
    global.fetch = originalFetch;
  }
});

test('main: the ask prompt carries the labelled transcript', async () => {
  const main = await loadMain();
  main.appendEntries({
    words: [{ text: 'We need six weeks.', start: 0, end: 1 }],
    turns: [{ speaker: 0, start: 0, end: 1.2 }],
    micWords: [],
  });
  let promptText = '';
  const originalFetch = global.fetch;
  global.fetch = async (url, init) => {
    const body = JSON.parse(init.body);
    promptText = body.messages.map((m) => m.content).join('\n');
    return { ok: true, status: 200, json: async () => ({ message: { content: 'ok' } }) };
  };
  try {
    await main.answerQuestion('what next?');
    assert.match(promptText, /Speaker 1: We need six weeks\./);
    assert.match(promptText, /what next\?/);
  } finally {
    global.fetch = originalFetch;
  }
});

test('main: clipboard:write forwards text and rejects non-strings', async () => {
  await loadMain();
  clipboardText = '';
  assert.equal(await invoke('clipboard:write', 'hello'), true);
  assert.equal(clipboardText, 'hello');
  assert.equal(await invoke('clipboard:write', 42), false);
});

test('main: state changes are broadcast to every renderer', async () => {
  await loadMain();
  sent.length = 0;
  await invoke('view:set', 'why');
  const stateMessages = sent.filter(([channel]) => channel === 'state:changed');
  assert.ok(stateMessages.length > 0);
  assert.equal(lastState().view, 'why');
});

test('main: the mode chip cycles modes and the stealth mode takes the panel', async () => {
  const main = await loadMain();
  assert.equal(main.session.mode.id, 'sales');
  await invoke('mode:cycle');
  assert.equal(main.session.mode.id, 'technical');
  await invoke('mode:set', 'code');
  assert.equal(main.session.mode.id, 'code');
  assert.equal(main.session.mode.stealth, true);
  assert.equal(main.session.view, 'stealth');
  await invoke('mode:set', 'sales');
  assert.equal(main.session.view, 'answer');
});

test('main: the mode reaches the prompt', async () => {
  const main = await loadMain();
  await invoke('mode:set', 'technical');
  let promptText = '';
  const originalFetch = global.fetch;
  global.fetch = async (url, init) => {
    const body = JSON.parse(init.body);
    promptText = body.messages.map((m) => m.content).join('\n');
    return { ok: true, status: 200, json: async () => ({ message: { content: 'ok' } }) };
  };
  try {
    await main.answerQuestion('what next?');
    assert.match(promptText, /SESSION MODE:\nTechnical/);
  } finally {
    global.fetch = originalFetch;
  }
});

test('main: capture ticks never overlap, a queued tick runs once as catch-up', async () => {
  const main = await loadMain();
  let running = 0;
  let maxRunning = 0;
  let runs = 0;
  main.audio.runTick = async () => {
    runs += 1;
    running += 1;
    maxRunning = Math.max(maxRunning, running);
    await new Promise((resolve) => setTimeout(resolve, 40));
    running -= 1;
  };
  main.session.listening = true;
  try {
    // Four ticks requested while transcription is "slow" (longer than the
    // 5 s interval): only one may run at a time, then one catch-up tick.
    await Promise.all([
      main.captureTick(),
      main.captureTick(),
      main.captureTick(),
      main.captureTick(),
    ]);
    await new Promise((resolve) => setTimeout(resolve, 150));
    assert.equal(maxRunning, 1, 'ticks must never run concurrently');
    assert.equal(runs, 2, 'one in-flight tick plus a single catch-up tick');
    assert.equal(main.audio.pendingTick, false);
  } finally {
    main.session.listening = false;
    delete main.audio.runTick;
  }
});

test('main: capture tick stops requesting work once listening stops', async () => {
  const main = await loadMain();
  let runs = 0;
  main.audio.runTick = async () => { runs += 1; };
  main.session.listening = false;
  await main.captureTick();
  assert.equal(runs, 0);
  delete main.audio.runTick;
});

test('main: the capture command forwards a region to the vision path', async () => {
  const main = await loadMain();
  const seen = [];
  main.captureRegion = async (region) => {
    seen.push(region);
    // pretend grim wrote a 1x1 png
    const fs = require('node:fs');
    const os = require('node:os');
    const path = require('node:path');
    const file = path.join(os.tmpdir(), 'ai-overlay-test-region.png');
    fs.writeFileSync(file, Buffer.from('89504e470d0a1a0a0000000d49484452', 'hex'));
    return file;
  };
  const originalFetch = global.fetch;
  let body = '';
  global.fetch = async (url, init) => {
    body = init.body;
    return { ok: true, status: 200, json: async () => ({ choices: [{ message: { content: 'two-sum: use a hash map' } }] }) };
  };
  try {
    main.handleCommand({ cmd: 'capture', text: 'solve it', region: '10,20,300,200' });
    for (let i = 0; i < 40 && main.session.view !== 'stealth'; i += 1) {
      await new Promise((resolve) => setTimeout(resolve, 50));
    }
    assert.deepEqual(seen, ['10,20,300,200']);
    assert.equal(main.session.view, 'stealth');
    assert.match(main.session.answer, /hash map/);
    assert.ok(JSON.parse(body).messages[0].content.some((p) => p.type === 'image_url' && String(p.image_url.url).startsWith('data:image/png;base64,')));
  } finally {
    global.fetch = originalFetch;
  }
});

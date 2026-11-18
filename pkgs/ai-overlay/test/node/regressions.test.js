'use strict';

/**
 * Focused regression tests for the coordinator's newly landed behaviors.
 *
 * main.js is loaded with the same electron-stub pattern as main.test.js.
 * All network/subprocess work is stubbed: global.fetch for LLM calls and a
 * fake child_process (spawn/execFile) for the capture/engine path.
 */

const test = require('node:test');
const assert = require('node:assert/strict');
const path = require('node:path');
const Module = require('node:module');
const EventEmitter = require('node:events');

const APP_DIR = path.join(__dirname, '..', '..', 'app');
const providers = require(path.join(APP_DIR, 'lib', 'providers'));
const diarize = require(path.join(APP_DIR, 'lib', 'diarize'));
const { COMMANDS, parseCommandLine } = require(path.join(APP_DIR, 'lib', 'commands'));

/* ------------------------- electron stub ------------------------- */

let quitCalls = 0;
const sent = [];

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
    quit() { quitCalls += 1; },
    getPath: () => '/tmp/ai-overlay-test',
  },
  BrowserWindow: class {
    constructor() { return makeWindow(); }
  },
  ipcMain: { handle() {} },
  screen: {
    getPrimaryDisplay: () => ({ workArea: { x: 0, y: 0, width: 1920, height: 1080 } }),
    on() {},
  },
  shell: {},
  nativeTheme: {},
  clipboard: { writeText() {} },
};

/** Stub electron (and optionally node:child_process) while requiring main.js. */
async function loadMain(env = {}, childStub = null) {
  for (const key of Object.keys(require.cache)) {
    if (key.startsWith(APP_DIR)) delete require.cache[key];
  }
  const originalLoad = Module._load;
  Module._load = function patched(request, parent, isMain) {
    if (request === 'electron') return electronStub;
    if (childStub && (request === 'node:child_process' || request === 'child_process')) return childStub;
    return originalLoad(request, parent, isMain);
  };
  const savedEnv = { ...process.env };
  // Default to the local provider so request bodies have a predictable shape;
  // individual tests may override with env (e.g. GEMINI_API_KEY).
  Object.assign(process.env, { GEMINI_API_KEY: '' }, env);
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

function stubFetch(responder) {
  const original = global.fetch;
  global.fetch = responder;
  return () => { global.fetch = original; };
}

function lastState() {
  const messages = sent.filter(([channel]) => channel === 'state:changed');
  return messages[messages.length - 1][1];
}

async function waitFor(predicate, tries = 20) {
  for (let i = 0; i < tries && !predicate(); i += 1) {
    await new Promise((resolve) => setImmediate(resolve));
  }
}

/**
 * Fake child_process for the capture/engine path:
 *  - spawn('timeout', ...pw-record) exits immediately (recording done)
 *  - spawn(engineBin) stays alive and answers JSONL transcribe requests
 *  - execFile('pactl', ...) returns a default source/sink name
 */
function makeEngineChild(engineResult) {
  const requests = [];
  function fakeProc() {
    const proc = new EventEmitter();
    proc.stdout = new EventEmitter();
    proc.stdout.setEncoding = () => {};
    proc.stderr = new EventEmitter();
    proc.stderr.setEncoding = () => {};
    proc.stdin = {
      write(line) {
        let msg;
        try { msg = JSON.parse(String(line).trim()); } catch { return; }
        requests.push(msg);
        const result = msg.cmd === 'transcribe' ? engineResult : {};
        setImmediate(() => {
          proc.stdout.emit('data', `${JSON.stringify({ id: msg.id, ok: true, result })}\n`);
        });
      },
      end() {},
      setEncoding() {},
    };
    proc.kill = () => {};
    return proc;
  }
  return {
    requests,
    child: {
      spawn(cmd) {
        const proc = fakeProc();
        if (cmd === 'timeout') setImmediate(() => proc.emit('exit', 0));
        return proc;
      },
      execFile(file, args, opts, cb) {
        if (typeof opts === 'function') { cb = opts; opts = {}; }
        setImmediate(() => cb(null, 'fake-default\n', ''));
      },
    },
  };
}

/* ----------------------------- tests ----------------------------- */

test('regression: callLLM throws on an empty model response', async () => {
  const main = await loadMain();
  const restore = stubFetch(async () => ({
    ok: true,
    status: 200,
    json: async () => ({ choices: [{ message: { content: '' } }] }),
  }));
  try {
    await assert.rejects(() => main.callLLM('hello'), /empty model response/);
  } finally {
    restore();
  }
});

test('regression: callLLM falls back to reasoning_content when content is absent', async () => {
  const main = await loadMain();
  let body;
  const restore = stubFetch(async (url, init) => {
    body = JSON.parse(init.body);
    return {
      ok: true,
      status: 200,
      // Gemma 4 E2B can answer in reasoning_content when the budget is tight.
      json: async () => ({ choices: [{ message: { reasoning_content: '  The pilot answer  ' } }] }),
    };
  });
  try {
    assert.equal(await main.callLLM('hello'), 'The pilot answer');
    assert.equal(body.model, 'gemma4-e2b');
    assert.equal(body.chat_template_kwargs.enable_thinking, false);
  } finally {
    restore();
  }
});

test('regression: sayNext returns one spoken line on the answer path', async () => {
  const main = await loadMain();
  main.appendEntries({ segments: [{ start: 0, end: 1, text: 'We discussed the rollout.' }] });
  let prompt = '';
  const restore = stubFetch(async (url, init) => {
    prompt = JSON.parse(init.body).messages.map((m) => m.content).join('\n');
    return {
      ok: true,
      status: 200,
      json: async () => ({ message: { content: '- Let us start with a pilot.\nSecond bullet.\nThird bullet.' } }),
    };
  });
  try {
    const result = await main.runMenuAction('what-to-say');
    assert.equal(result.ok, true);
    assert.equal(main.session.answer, 'Let us start with a pilot.');
    assert.equal(main.session.view, 'answer');
    assert.match(prompt, /What should I say next\?/);
    assert.match(prompt, /We discussed the rollout\./);
  } finally {
    restore();
  }
});

test('regression: summary/action-items/what-to-say menu actions route to distinct prompts', async () => {
  const main = await loadMain();
  main.appendEntries({ segments: [{ start: 0, end: 1, text: 'We agreed to pilot next week.' }] });
  const prompts = [];
  const restore = stubFetch(async (url, init) => {
    const p = JSON.parse(init.body).messages.map((m) => m.content).join('\n');
    prompts.push(p);
    let content = 'answer';
    if (/Extract action items/.test(p)) content = '[{"owner":"Alex","action":"pilot","due":null}]';
    else if (/Summarize this meeting/.test(p)) content = 'summary bullets';
    else content = '- spoken line\nignored';
    return { ok: true, status: 200, json: async () => ({ message: { content } }) };
  });
  try {
    const summary = await main.runMenuAction('summary');
    assert.equal(summary.ok, true);
    assert.equal(summary.text, 'summary bullets');
    assert.equal(main.session.answer, 'summary bullets');

    const items = await main.runMenuAction('action-items');
    assert.equal(items.ok, true);
    assert.deepEqual(items.items.map((i) => i.action), ['pilot']);

    const say = await main.runMenuAction('what-to-say');
    assert.equal(say.ok, true);
    assert.equal(say.text, 'spoken line');

    assert.equal(prompts.length, 3);
    assert.match(prompts[0], /Summarize this meeting/);
    assert.match(prompts[1], /Extract action items/);
    assert.match(prompts[2], /What should I say next\?/);
  } finally {
    restore();
  }
});

test('regression: auto-answer skips mic/self entries and answers call questions', async () => {
  // Mic question comes first in time; if it were not skipped it would be
  // answered (and break) before the call question is reached.
  const engineResult = {
    words: [
      { text: 'What', start: 1, end: 1.2 },
      { text: 'if', start: 1.2, end: 1.4 },
      { text: 'we', start: 1.4, end: 1.6 },
      { text: 'pilot', start: 1.6, end: 1.9 },
    ],
    turns: [{ speaker: 3, start: 1, end: 2 }],
    micWords: [
      { text: 'Can', start: 0, end: 0.2 },
      { text: 'you', start: 0.2, end: 0.4 },
      { text: 'explain?', start: 0.4, end: 0.7 },
    ],
  };
  const fake = makeEngineChild(engineResult);
  const main = await loadMain({}, fake.child);
  let prompt = '';
  const restore = stubFetch(async (url, init) => {
    prompt = JSON.parse(init.body).messages.map((m) => m.content).join('\n');
    return { ok: true, status: 200, json: async () => ({ message: { content: 'Answer.' } }) };
  });
  const savedEmotionBin = process.env.AI_OVERLAY_EMOTION_PYTHON;
  try {
    main.session.autoAnswer = true;
    main.session.listening = true;
    // runCaptureTick bails out after appendEntries unless the optional emotion
    // detector is configured; set it so the auto-answer block is reached.
    process.env.AI_OVERLAY_EMOTION_PYTHON = 'python3';
    await main.captureTick();
    await waitFor(() => main.session.answeredEntryIds.size > 0 && main.session.answer === 'Answer.');

    const entries = main.session.transcript.entries;
    assert.equal(entries.length, 2);
    assert.equal(entries[0].label, 'You');
    assert.equal(entries[0].channel, 'mic');
    assert.equal(entries[0].speaker, diarize.SELF);
    assert.equal(entries[1].channel, 'call');

    const micQ = 'Can you explain?';
    const callQ = 'What if we pilot';
    const answered = [...main.session.answeredEntryIds];
    assert.equal(answered.some((k) => k.includes(micQ)), false, 'mic question must not be answered');
    assert.equal(answered.some((k) => k.includes(callQ)), true, 'call question must be answered');
    assert.match(prompt, /QUESTION:\nWhat if we pilot/);
    assert.doesNotMatch(prompt, /QUESTION:\nCan you explain\?/);
    assert.equal(main.session.answer, 'Answer.');
  } finally {
    restore();
    main.session.autoAnswer = false;
    main.session.listening = false;
    if (savedEmotionBin === undefined) delete process.env.AI_OVERLAY_EMOTION_PYTHON;
    else process.env.AI_OVERLAY_EMOTION_PYTHON = savedEmotionBin;
  }
});

test('regression: whisper-fallback mic segments become You entries via appendEntries', async () => {
  const main = await loadMain();
  // Exact shape returned by transcribeFallback().
  const raw = {
    words: [],
    turns: [],
    micWords: [],
    segments: [{ start: 0.2, end: 1.4, text: 'What is your timeline?' }],
    micSegments: [{ start: 1.5, end: 2.8, text: 'I can do next week.' }],
  };
  assert.equal(main.appendEntries(raw), true);
  const entries = main.session.transcript.entries;
  assert.deepEqual(entries.map((e) => e.label), ['Call', 'You']);
  assert.equal(entries[1].speaker, diarize.SELF);
  assert.equal(entries[1].channel, 'mic');
  assert.equal(entries[1].text, 'I can do next week.');
  assert.equal(entries[1].start, 1.5);
  assert.equal(main.session.audioOffset, main.audio.chunkSeconds);
});

test('regression: smart mode injects web search results into the ask prompt', async () => {
  const realCp = require('node:child_process');
  let searchArgs;
  const searchStub = (file, args, opts, cb) => {
    if (typeof opts === 'function') { cb = opts; opts = {}; }
    searchArgs = { file, args };
    const out = { results: [
      { title: 'Pricing page', url: 'https://example.com/pricing', snippet: 'Plans start at 20 dollars.' },
    ] };
    setImmediate(() => cb(null, `${JSON.stringify(out)}\n`, ''));
  };
  // main.js captures execFile at load time; inject the stub through the
  // child_process seam used by loadMain (searchWeb calls that captured binding).
  const main = await loadMain({}, { spawn: realCp.spawn, execFile: searchStub });
  main.session.smartMode = true;
  let prompt = '';
  const restoreFetch = stubFetch(async (url, init) => {
    prompt = JSON.parse(init.body).messages.map((m) => m.content).join('\n');
    return { ok: true, status: 200, json: async () => ({ message: { content: 'Based on the docs.' } }) };
  });
  try {
    const result = await main.answerQuestion('What is our pricing?');
    assert.equal(result.ok, true);
    assert.ok(searchArgs, 'smart mode should run the search subprocess');
    assert.match(searchArgs.file, /python/);
    assert.match(searchArgs.args[0], /search\.py$/);
    assert.equal(searchArgs.args[1], 'What is our pricing?');
    assert.match(prompt, /WEB SEARCH RESULTS/);
    assert.match(prompt, /Pricing page/);
    assert.match(prompt, /https:\/\/example\.com\/pricing/);
    assert.match(prompt, /Plans start at 20 dollars\./);
    assert.match(prompt, /What is our pricing\?/);
    assert.equal(main.session.lastSearchResults.length, 1);
  } finally {
    restoreFetch();
    main.session.smartMode = false;
  }
});

test('regression: buildPayload exposes profile/smartMode/ambientMode/languages/sources/autoAnswer', async () => {
  const main = await loadMain({
    AI_OVERLAY_SMART_MODE: '1',
    AI_OVERLAY_AMBIENT_MODE: '1',
    AI_OVERLAY_AUTO_ANSWER: '1',
    AI_OVERLAY_STT_LANGUAGE: 'fr',
    AI_OVERLAY_OUTPUT_LANGUAGE: 'de',
  });
  main.session.profile.role = 'engineer';
  const sources = [{ title: 'src', url: 'https://x', snippet: 's' }];
  main.session.lastSearchResults = sources;
  const payload = main.buildPayload('test');
  assert.equal(payload.reason, 'test');
  assert.equal(payload.profile.role, 'engineer');
  assert.equal(payload.smartMode, true);
  assert.equal(payload.ambientMode, true);
  assert.deepEqual(payload.languages, { transcription: 'fr', output: 'de' });
  assert.deepEqual(payload.sources, sources);
  assert.equal(payload.autoAnswer, true);
});

test('regression: quit and clear-context commands and the answer alias', async () => {
  const main = await loadMain();

  // Aliases / command constants still normalize to the canonical commands.
  assert.deepEqual(parseCommandLine('quit'), { cmd: COMMANDS.QUIT });
  assert.deepEqual(parseCommandLine('clear-context'), { cmd: COMMANDS.CLEAR_CONTEXT });
  assert.deepEqual(parseCommandLine('answer what next?'), { cmd: COMMANDS.ASK, text: 'what next?' });

  // CLEAR_CONTEXT wipes transcript/insight/answer and pushes a state update.
  main.appendEntries({ segments: [{ start: 0, end: 1, text: 'old line' }] });
  main.session.insight = { title: 'old' };
  main.session.answer = 'old answer';
  main.handleCommand({ cmd: COMMANDS.CLEAR_CONTEXT });
  assert.equal(main.session.transcript.entries.length, 0);
  assert.equal(main.session.insight, null);
  assert.equal(main.session.answer, '');
  assert.equal(lastState().reason, 'context-cleared');

  // QUIT reaches app.quit().
  quitCalls = 0;
  main.handleCommand({ cmd: COMMANDS.QUIT });
  assert.equal(quitCalls, 1);
});

test('regression: Gemma 4 llama.cpp body disables thinking and constrains decoding', () => {
  const provider = providers.selectProvider({ LLAMA_CPP_MODEL: 'gemma4-e2b' });
  const request = providers.buildRequest(provider, 'hello');
  assert.equal(request.provider, 'llamacpp');
  assert.equal(request.body.model, 'gemma4-e2b');
  assert.equal(request.body.stream, false);
  assert.equal(request.body.temperature, 0.2);
  assert.equal(request.body.max_tokens, 256);
  assert.equal(request.body.chat_template_kwargs.enable_thinking, false);
});

test('regression: the llama.cpp request sent by callLLM carries the Gemma 4 decoding knobs', async () => {
  const main = await loadMain({ LLAMA_CPP_MODEL: 'gemma4-e2b', LLAMA_CPP_URL: 'http://127.0.0.1:8080/' });
  let body;
  const restore = stubFetch(async (url, init) => {
    body = JSON.parse(init.body);
    return { ok: true, status: 200, json: async () => ({ choices: [{ message: { content: 'ok' } }] }) };
  });
  try {
    assert.equal(await main.callLLM('hi'), 'ok');
    assert.equal(body.model, 'gemma4-e2b');
    assert.equal(body.temperature, 0.2);
    assert.equal(body.max_tokens, 256);
    assert.equal(body.chat_template_kwargs.enable_thinking, false);
  } finally {
    restore();
  }
});

test('regression: a missing engine binary rejects immediately instead of timing out', async () => {
  const main = await loadMain({ AI_OVERLAY_ENGINE_BIN: '/definitely/not/here' });
  const started = Date.now();
  await assert.rejects(
    () => main.engineCall({ cmd: 'ping' }, 5000),
    /ENOENT|not\/here/,
  );
  assert.ok(Date.now() - started < 2000, 'spawn failures must be reported at once, not after the call timeout');
});

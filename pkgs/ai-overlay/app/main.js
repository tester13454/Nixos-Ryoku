'use strict';

/**
 * ai-overlay — main process.
 *
 * Three surfaces, one session model:
 *   * panel — session column (participants) + glass card (insight/transcript)
 *   * pill  — session controls; collapses to a two-chip status when hidden
 *   * gallery — the design sheet, drawn by the real renderer
 *
 * Audio
 *   System audio (the call) and the local microphone are recorded as two
 *   parallel 5 s chunks. The engine sidecar transcribes both with Voz and
 *   diarizes the call channel with Who, so the transcript is labelled per
 *   speaker and the local user is "You" without guessing.
 *
 * Everything that can be pure lives in app/lib and is unit tested; this file
 * is the wiring: windows, IPC, capture, engine, LLM.
 */

const { app, BrowserWindow, ipcMain, screen, shell, nativeTheme, clipboard } = require('electron');
const path = require('node:path');
const fs = require('node:fs');
const os = require('node:os');
const { spawn, execFile } = require('node:child_process');

const { STATES, StateStore, visibleSurfaces } = require('./lib/state');
const { COMMANDS, parseCommands } = require('./lib/commands');
const providers = require('./lib/providers');
const promptLib = require('./lib/prompt');
const insightsLib = require('./lib/insights');
const diarizeLib = require('./lib/diarize');
const uiLib = require('./lib/ui');
const contextLib = require('./lib/context');
const timingLib = require('./lib/timing');
const ocrLib = require('./lib/ocr');

const APP_DIR = __dirname;
const RENDERER = path.join(APP_DIR, 'renderer');
const DESIGN = {
  panel: { width: 720, height: 470 },
  pill: { width: 340, height: 64 },
};

// Snapshot the environment at load time so provider selection is stable for
// the lifetime of the process (and so tests can inject a deterministic env).
const appEnv = { ...process.env };

const store = new StateStore(STATES.IDLE);

const session = {
  name: appEnv.AI_OVERLAY_SESSION || 'Northwind · discovery',
  startedAt: null,
  elapsedSeconds: 0,
  listening: false,
  captureHidden: appEnv.AI_OVERLAY_CAPTURE_HIDDEN !== '0',
  transcribingNotice: appEnv.AI_OVERLAY_TRANSCRIBING_NOTICE !== '0',
  view: uiLib.PANEL_VIEWS.ANSWER,
  menuOpen: false,
  endConfirm: false,
  mode: uiLib.modeById(appEnv.AI_OVERLAY_MODE_ID || 'sales'),
  participants: [
    { id: 'you', name: 'You', role: '', speaker: diarizeLib.SELF },
  ],
  speakerNames: {},
  transcript: { entries: [], live: false },
  insights: [],
  insight: null,
  answer: '',
  stealth: null,
  question: '',
  profile: {
    role: appEnv.AI_OVERLAY_ROLE || '',
    company: appEnv.AI_OVERLAY_COMPANY || '',
    jobDescription: appEnv.AI_OVERLAY_JD || '',
    resume: appEnv.AI_OVERLAY_RESUME || '',
  },
  provider: null,
  audioOffset: 0,
  context: contextLib.createContext(),
  lastChunkWords: [],
  autoAnswer: process.env.AI_OVERLAY_AUTO_ANSWER === '1',
  answeredEntryIds: new Set(),
  actionItems: [],
  notes: '',
  lastSearchResults: [],
  tone: 'neutral',
  smartMode: appEnv.AI_OVERLAY_SMART_MODE === '1',
  ambientMode: appEnv.AI_OVERLAY_AMBIENT_MODE === '1',
  languages: {
    transcription: appEnv.AI_OVERLAY_STT_LANGUAGE || 'en',
    output: appEnv.AI_OVERLAY_OUTPUT_LANGUAGE || 'en',
  },
};

const windows = {
  panel: null,
  pill: null,
  gallery: null,
  dashboard: null,
};

/* ------------------------------------------------------------------ */
/* helpers                                                            */
/* ------------------------------------------------------------------ */

function runtimeDir() {
  return process.env.XDG_RUNTIME_DIR || path.join(os.tmpdir(), `ai-overlay-${process.getuid()}`);
}

function commandFile() {
  return path.join(runtimeDir(), 'ai-overlay', 'command');
}

function shortcutsFile() {
  return path.join(os.homedir(), '.config', 'ai-overlay', 'shortcuts.json');
}

function sessionFile() {
  return path.join(app.getPath('userData'), 'session.json');
}

const recentToasts = new Map();

function broadcast(channel, payload) {
  // Repeated per-chunk failures must not produce an identical toast every 5 s.
  if (channel === 'toast' && payload && payload.message) {
    const now = Date.now();
    if (now - (recentToasts.get(payload.message) || 0) < 10000) return;
    if (recentToasts.size > 100) recentToasts.clear();
    recentToasts.set(payload.message, now);
  }
  for (const win of Object.values(windows)) {
    if (win && !win.isDestroyed() && win.webContents) {
      win.webContents.send(channel, payload);
    }
  }
}

function hidden() {
  return store.state === STATES.HIDDEN;
}

function buildPayload(reason = 'update') {
  return {
    state: store.state,
    reason,
    surfaces: visibleSurfaces(store.state),
    listening: session.listening,
    visible: !hidden(),
    captureHidden: session.captureHidden,
    transcribingNotice: session.transcribingNotice,
    hidden: hidden(),
    pillExpanded: false,
    view: session.view,
    menuOpen: session.menuOpen,
    endConfirm: session.endConfirm,
    session: {
      name: session.name,
      recording: session.listening,
      clock: uiLib.formatClock(new Date()),
    },
    participants: session.participants,
    mode: session.mode,
    insight: session.insight,
    answer: session.answer,
    question: session.question,
    transcript: session.transcript,
    insights: session.insights,
    actionItems: session.actionItems || [],
    notes: session.notes || '',
    sessions: listSessions(),
    shortcuts: loadShortcuts(),
    tone: session.tone || 'neutral',
    stealth: session.stealth,
    elapsedSeconds: session.elapsedSeconds,
    autoAnswer: session.autoAnswer,
    smartMode: session.smartMode,
    ambientMode: session.ambientMode,
    languages: session.languages,
    profile: session.profile,
    sources: session.lastSearchResults || [],
    provider: session.provider ? session.provider.name : null,
    engineError: engine.lastError || null,
  };
}

function pushState(reason = 'update') {
  const payload = buildPayload(reason);
  broadcast('state:changed', payload);
  applyWindowVisibility();
  return payload;
}

function applyWindowVisibility() {
  if (windows.panel && !windows.panel.isDestroyed()) {
    const showPanel = !hidden();
    if (showPanel && !windows.panel.isVisible()) windows.panel.showInactive();
    if (!showPanel && windows.panel.isVisible()) windows.panel.hide();
  }
  if (windows.pill && !windows.pill.isDestroyed()) {
    if (!windows.pill.isVisible()) windows.pill.showInactive();
  }
}

/** Position the panel above the pill, both centred on the active display. */
/**
 * Dev helper: `--shoot <dir>` writes a PNG of every surface and quits.
 * It uses Electron's own capturePage, so it works on any workspace and needs
 * no screen-sharing permission.
 */
async function shoot(dir) {
  fs.mkdirSync(dir, { recursive: true });
  if (!windows.gallery || windows.gallery.isDestroyed()) windows.gallery = createGalleryWindow();
  windows.gallery.setBounds({ x: 0, y: 0, width: 1180, height: 900 });
  await new Promise((resolve) => setTimeout(resolve, 1500));

  const delay = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

  for (const [name, win] of Object.entries(windows)) {
    if (!win || win.isDestroyed()) continue;
    if (name !== 'gallery') {
      const image = await win.webContents.capturePage();
      fs.writeFileSync(path.join(dir, `${name}.png`), image.toPNG());
    }
  }

  const gallery = windows.gallery;
  if (gallery && !gallery.isDestroyed()) {
    const root = "document.querySelector('.sheet')";
    const { height } = gallery.getContentBounds();
    const total = await gallery.webContents.executeJavaScript(`${root}.scrollHeight`);
    console.log('[shoot] gallery contentBounds height', height, 'scrollHeight', total);
    const step = Math.max(250, height - 70);
    let index = 0;
    for (let y = 0; y < total; y += step) {
      await gallery.webContents.executeJavaScript(`${root}.scrollTo(0, ${y})`);
      await delay(350);
      const image = await gallery.webContents.capturePage();
      fs.writeFileSync(path.join(dir, `gallery-${index}.png`), image.toPNG());
      index += 1;
    }
    app.quit();
  }
}

function selectedDisplay() {
  const pref = process.env.AI_OVERLAY_DISPLAY;
  const displays = (typeof screen.getAllDisplays === 'function') ? screen.getAllDisplays() : [screen.getPrimaryDisplay()];
  if (pref === 'cursor' && typeof screen.getCursorScreenPoint === 'function') {
    const pt = screen.getCursorScreenPoint();
    if (typeof screen.getDisplayNearestPoint === 'function') return screen.getDisplayNearestPoint(pt);
  }
  if (pref !== undefined && pref !== '' && !Number.isNaN(Number(pref))) {
    const idx = Number(pref);
    if (displays[idx]) return displays[idx];
  }
  return screen.getPrimaryDisplay();
}

function layoutWindows() {
  const display = selectedDisplay();
  const area = display.workArea;
  if (windows.panel && !windows.panel.isDestroyed()) {
    const x = Math.round(area.x + (area.width - DESIGN.panel.width) / 2);
    const y = Math.round(area.y + area.height * 0.1);
    windows.panel.setBounds({ x, y, width: DESIGN.panel.width, height: DESIGN.panel.height });
  }
  if (windows.pill && !windows.pill.isDestroyed()) {
    const x = Math.round(area.x + (area.width - DESIGN.pill.width) / 2);
    const y = Math.round(area.y + area.height * 0.1 + DESIGN.panel.height + 10);
    windows.pill.setBounds({ x, y, width: DESIGN.pill.width, height: DESIGN.pill.height });
  }
}

/** Relative move of both overlay surfaces (pill drag / window hotkeys). */
function moveOverlay(delta = {}) {
  const dx = Number(delta.dx) || 0;
  const dy = Number(delta.dy) || 0;
  for (const win of [windows.panel, windows.pill]) {
    if (!win || win.isDestroyed()) continue;
    const b = win.getBounds();
    win.setBounds({ ...b, x: b.x + dx, y: b.y + dy });
  }
  return true;
}

/* ------------------------------------------------------------------ */
/* window creation                                                    */
/* ------------------------------------------------------------------ */

function baseWebPreferences() {
  return {
    contextIsolation: true,
    nodeIntegration: false,
    sandbox: true,
    spellcheck: false,
    backgroundThrottling: false,
  };
}

function hardenWindow(win) {
  win.setAlwaysOnTop(true, 'screen-saver');
  win.setVisibleOnAllWorkspaces(true, { visibleOnFullScreen: true });
  // Best-effort content protection: effective on macOS/Windows, a no-op on
  // Linux where Hyprland's `noscreenshare` window rule does the real work.
  try { win.setContentProtection(true); } catch { /* unsupported */ }
}

function createPanelWindow() {
  const win = new BrowserWindow({
    width: DESIGN.panel.width,
    height: DESIGN.panel.height,
    transparent: true,
    frame: false,
    resizable: false,
    maximizable: false,
    minimizable: false,
    fullscreenable: false,
    alwaysOnTop: true,
    skipTaskbar: true,
    hasShadow: false,
    show: false,
    title: 'ai-overlay',
    webPreferences: { ...baseWebPreferences(), preload: path.join(APP_DIR, 'preload.js') },
  });
  hardenWindow(win);
  win.loadFile(path.join(RENDERER, 'panel.html'));
  win.on('closed', () => { windows.panel = null; });
  return win;
}

function createPillWindow() {
  const win = new BrowserWindow({
    width: DESIGN.pill.width,
    height: DESIGN.pill.height,
    transparent: true,
    frame: false,
    resizable: false,
    alwaysOnTop: true,
    skipTaskbar: true,
    hasShadow: false,
    show: false,
    title: 'ai-overlay-pill',
    webPreferences: { ...baseWebPreferences(), preload: path.join(APP_DIR, 'preload.js') },
  });
  hardenWindow(win);
  win.loadFile(path.join(RENDERER, 'pill.html'));
  win.on('closed', () => { windows.pill = null; });
  return win;
}

function createDashboardWindow() {
  const win = new BrowserWindow({
    width: 1180,
    height: 820,
    backgroundColor: '#0a0b0e',
    title: 'ai-overlay — activity',
    webPreferences: { ...baseWebPreferences(), preload: path.join(APP_DIR, 'preload.js') },
  });
  win.loadFile(path.join(RENDERER, 'dashboard.html'));
  win.on('closed', () => { windows.dashboard = null; });
  return win;
}

function openDashboard() {
  if (!windows.dashboard || windows.dashboard.isDestroyed()) windows.dashboard = createDashboardWindow();
  windows.dashboard.show();
  return true;
}

function createGalleryWindow() {
  const win = new BrowserWindow({
    width: 1180,
    height: 900,
    transparent: false,
    frame: true,
    backgroundColor: '#0a0b0e',
    title: 'ai-overlay — states',
    webPreferences: { ...baseWebPreferences(), preload: path.join(APP_DIR, 'preload.js') },
  });
  win.loadFile(path.join(RENDERER, 'gallery.html'));
  win.on('closed', () => { windows.gallery = null; });
  return win;
}

/* ------------------------------------------------------------------ */
/* engine sidecar (Voz + Who)                                         */
/* ------------------------------------------------------------------ */

const engine = {
  proc: null,
  nextId: 1,
  pending: new Map(),
  buffer: '',
  lastError: '',
};

function engineBinPath() {
  if (process.env.AI_OVERLAY_ENGINE_BIN) return process.env.AI_OVERLAY_ENGINE_BIN;
  return path.join(app.getPath('userData'), 'bin', 'ai-overlay-engine');
}

function engineStart() {
  if (engine.proc) return engine.proc;
  const bin = engineBinPath();
  const proc = spawn(bin, [], { stdio: ['pipe', 'pipe', 'pipe'] });
  engine.proc = proc;
  proc.stdout.setEncoding('utf8');
  proc.stdout.on('data', (chunk) => {
    engine.buffer += chunk;
    let index;
    while ((index = engine.buffer.indexOf('\n')) >= 0) {
      const line = engine.buffer.slice(0, index).trim();
      engine.buffer = engine.buffer.slice(index + 1);
      if (!line) continue;
      let message;
      try { message = JSON.parse(line); } catch { continue; }
      if (message.event) {
        broadcast('engine', message);
        continue;
      }
      const pending = engine.pending.get(message.id);
      if (!pending) continue;
      engine.pending.delete(message.id);
      if (message.ok) pending.resolve(message.result);
      else pending.reject(new Error(message.error || 'engine error'));
    }
  });
  proc.stderr.setEncoding('utf8');
  proc.stderr.on('data', (chunk) => { engine.lastError = String(chunk).trim(); });
  proc.on('error', (error) => {
    engine.lastError = error.message;
    // A failed spawn emits 'error' but may never emit 'exit' — reject now so
    // the caller can toast instead of waiting for the 240 s call timeout.
    engine.proc = null;
    for (const [id, pending] of engine.pending) {
      engine.pending.delete(id);
      pending.reject(new Error(error.message));
    }
  });
  proc.on('exit', () => {
    engine.proc = null;
    for (const [id, pending] of engine.pending) {
      engine.pending.delete(id);
      pending.reject(new Error(engine.lastError || 'engine exited'));
    }
  });
  return proc;
}

function engineCall(payload, timeoutMs = 240000) {
  const proc = engineStart();
  const id = engine.nextId;
  engine.nextId += 1;
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => {
      engine.pending.delete(id);
      reject(new Error('engine timeout'));
    }, timeoutMs);
    engine.pending.set(id, {
      resolve: (value) => { clearTimeout(timer); resolve(value); },
      reject: (error) => { clearTimeout(timer); reject(error); },
    });
    try {
      proc.stdin.write(`${JSON.stringify({ id, ...payload })}\n`);
    } catch (error) {
      engine.pending.delete(id);
      clearTimeout(timer);
      reject(error);
    }
  });
}

function engineStop() {
  if (!engine.proc) return;
  try { engine.proc.stdin.end(); } catch { /* ignore */ }
  try { engine.proc.kill(); } catch { /* ignore */ }
  engine.proc = null;
}

/* ------------------------------------------------------------------ */
/* audio capture                                                      */
/* ------------------------------------------------------------------ */

const audio = {
  timer: null,
  chunkSeconds: 5,
  procs: [],
  autoSaveTimer: null,
  // Re-entrancy guard: transcription can take longer than chunkSeconds on a
  // CPU-only box, and setInterval keeps firing. Without this guard several
  // ticks record into the SAME chunk files at once, corrupting the WAVs
  // (pw-record instances clobber each other) so the model only ever sees
  // "no samples to transcribe" and the transcript never grows.
  tickRunning: false,
  pendingTick: false,
  tickSeq: 0,
};

function pactlDefault(kind) {
  return new Promise((resolve) => {
    execFile('pactl', [`get-default-${kind}`], (err, stdout) => {
      if (err) return resolve('');
      resolve(String(stdout).trim());
    });
  });
}

function recordChunk(file, target, seconds) {
  return new Promise((resolve) => {
    const args = ['--rate', '16000', '--channels', '1', '--format', 's16'];
    if (target) args.push(`--target=${target}`);
    args.push(file);
    const proc = spawn('timeout', [String(seconds), 'pw-record', ...args], { stdio: 'ignore' });
    audio.procs.push(proc);
    const done = () => {
      audio.procs = audio.procs.filter((p) => p !== proc);
      resolve();
    };
    proc.on('exit', (code) => {
      // `timeout` exits 124 on its normal deadline; any other non-zero code
      // means the source/target was invalid — surface it instead of silent empty chunks.
      if (code && code !== 124) {
        broadcast('toast', { kind: 'error', message: `audio capture failed (${target || 'default source'}, exit ${code})` });
      }
      done();
    });
    proc.on('error', done);
  });
}

async function transcribePair(systemPath, micPath) {
  try {
    const result = await engineCall({ cmd: 'transcribe', system: systemPath, mic: micPath });
    // Treat 'no samples to transcribe' as empty (silence), not an error.
    return {
      words: result.words || [],
      turns: result.turns || [],
      micWords: result.micWords || [],
      text: result.text || '',
      micText: result.micText || '',
    };
  } catch (error) {
    const msg = String(error.message || '');
    if (msg.includes('no samples to transcribe') || msg.includes('no sample')) {
      // Silence or undecodable chunk — not an error.
      return { words: [], turns: [], micWords: [], text: '', micText: '' };
    }
    broadcast('toast', {
      kind: 'error',
      message: `engine unavailable (${msg}) — whisper fallback`,
    });
    const fallback = await transcribeFallback(systemPath, micPath);
    if (!fallback) {
      broadcast('toast', { kind: 'error', message: 'transcription unavailable: check the engine and STT worker' });
    }
    return fallback;
  }
}

/**
 * Offline fallback: faster-whisper, no diarization. Call segments become
 * "Call" entries and mic segments become "You", so the transcript keeps both
 * sides when the neural engine cannot load.
 */
async function transcribeFallback(systemPath, micPath) {
  const bin = process.env.AI_OVERLAY_STT_BIN;
  if (!bin) return null;
  const decode = (file) => new Promise((resolve) => {
    execFile(bin, ['--file', file], {
      timeout: 180000,
      maxBuffer: 8 * 1024 * 1024,
      env: { ...process.env, AI_OVERLAY_STT_LANGUAGE: session.languages.transcription || 'en' },
    }, (err, stdout) => {
      if (err) return resolve([]);
      try {
        const parsed = JSON.parse(String(stdout).trim().split('\n').pop());
        resolve(parsed.segments || []);
      } catch { resolve([]); }
    });
  });
  const [segments, micSegments] = await Promise.all([
    decode(systemPath),
    micPath ? decode(micPath) : [],
  ]);
  if (!segments.length && !micSegments.length) return null;
  return { words: [], turns: [], micWords: [], segments, micSegments };
}

function detectCorrections(raw, previousWords) {
  const corrections = [];
  const newWords = (raw && Array.isArray(raw.words)) ? raw.words : [];
  if (!previousWords || !previousWords.length || !newWords.length) return corrections;
  // Compare first few new words with last few previous words by text similarity.
  const tail = previousWords.slice(-4);
  const head = newWords.slice(0, 4);
  for (let i = 0; i < Math.min(tail.length, head.length); i++) {
    const a = String(tail[i] && tail[i].word || tail[i] || '').trim().toLowerCase();
    const b = String(head[i] && head[i].word || head[i] || '').trim().toLowerCase();
    if (a && b && a !== b && levenshtein(a, b) <= 2) {
      // Match by speaker, not index: the context window is capped at 200
      // entries so transcript indexes drift from context indexes.
      const entry = session.transcript.entries[session.transcript.entries.length - tail.length + i];
      corrections.push({ speaker: entry ? entry.speaker : undefined, text: (head[i].word || head[i]) });
    }
  }
  return corrections;
}

function levenshtein(a, b) {
  if (a === b) return 0;
  if (!a.length) return b.length;
  if (!b.length) return a.length;
  let prev = Array.from({ length: b.length + 1 }, (_, i) => i);
  for (let i = 1; i <= a.length; i++) {
    let cur = [i];
    for (let j = 1; j <= b.length; j++) {
      const cost = a[i - 1] === b[j - 1] ? 0 : 1;
      cur.push(Math.min(prev[j] + 1, cur[j - 1] + 1, prev[j - 1] + cost));
    }
    prev = cur;
  }
  return prev[b.length];
}

function appendEntries(raw) {
  if (!raw) return false;
  const offset = session.audioOffset;

  if ((Array.isArray(raw.segments) && raw.segments.length > 0)
      || (Array.isArray(raw.micSegments) && raw.micSegments.length > 0)) {
    const entries = (raw.segments || [])
      .map((segment) => ({
        speaker: 'call',
        channel: 'call',
        label: 'Call',
        start: (Number(segment.start) || 0) + offset,
        end: (Number(segment.end) || 0) + offset,
        text: String(segment.text || '').trim(),
      }))
      .filter((entry) => entry.text.length > 0);
    const local = (Array.isArray(raw.micSegments) ? raw.micSegments : []).map((segment) => ({
      speaker: diarizeLib.SELF,
      channel: 'mic',
      label: 'You',
      start: (Number(segment.start) || 0) + offset,
      end: (Number(segment.end) || 0) + offset,
      text: String(segment.text || '').trim(),
    })).filter((entry) => entry.text.length > 0);
    const merged = [...entries, ...local].sort((a, b) => a.start - b.start);
    if (merged.length === 0) return false;
    session.transcript.entries.push(...merged);
    session.transcript.live = true;
    session.audioOffset += audio.chunkSeconds;
    try {
      session.context.addTranscript(merged.map((e) => ({
        speaker: e.speaker, label: e.label, channel: e.channel,
        start: e.start, end: e.end, text: e.text, source: 'said',
      })));
    } catch { /* best effort */ }
    return true;
  }

  const corrections = detectCorrections(raw, session.lastChunkWords);
  if (corrections.length) {
    if (!Array.isArray(raw.corrections)) raw.corrections = [];
    raw.corrections = raw.corrections.concat(corrections);
  }
  session.lastChunkWords = raw.words || [];

  const merged = diarizeLib.mergeTranscript({
    words: raw.words || [],
    turns: raw.turns || [],
    micWords: raw.micWords || [],
    names: session.speakerNames,
  });
  if (merged.entries.length === 0) return false;

  const entries = merged.entries.map((entry) => ({
    ...entry,
    start: entry.start + offset,
    end: entry.end + offset,
  }));
  session.transcript.entries.push(...entries);
  session.transcript.live = true;
  session.audioOffset += audio.chunkSeconds;

  try {
    session.context.addTranscript(entries.map((e) => ({
      speaker: e.speaker, label: e.label, channel: e.channel,
      start: e.start, end: e.end, text: e.text, source: 'said',
    })));
  } catch { /* best effort */ }

  // Apply in-place corrections emitted by the engine, if any.
  if (Array.isArray(raw.corrections)) {
    for (const c of raw.corrections) {
      try { session.context.correctTranscript(c); } catch { /* ignore */ }
    }
  }

  syncParticipants(entries);
  return true;
}

/** Keep the participant tiles in step with the speakers Who has heard. */
function syncParticipants(entries) {
  const speakers = diarizeLib.speakerList(entries);
  for (const speaker of speakers) {
    if (speaker === diarizeLib.SELF) continue;
    if (!session.participants.some((p) => p.speaker === speaker)) {
      session.participants.push({
        id: `speaker-${speaker}`,
        name: diarizeLib.speakerLabel(speaker, session.speakerNames),
        role: '',
        speaker,
      });
    }
  }
}

async function refreshInsight() {
  const text = session.context.recentTranscriptText() || session.transcript.entries.map((entry) => `${entry.label}: ${entry.text}`).join(' ');
  if (!text) return;
  session.insights = insightsLib.detectInsights(text, {
    ageSeconds: 4,
    source: session.context.currentScreenText() ? 'on screen' : null,
  });
  const heuristic = insightsLib.heuristicInsight(session.insights);
  if (heuristic) {
    heuristic.tone = insightsLib.detectTone(heuristic.title + ' ' + (heuristic.rationale || ''));
    session.insight = heuristic;
  }

  if (session.provider && text.length > 60) {
    try {
      const raw = await callLLM(
        `${promptLib.systemPrompt(session.profile)}\n\n${promptLib.buildInsightPrompt(text, { mode: session.mode.label })}`,
      );
      const parsed = insightsLib.parseInsightResponse(raw);
      if (parsed) session.insight = parsed;
    } catch {
      /* keep the heuristic card */
    }
  }
  pushState('insight');
}

async function captureTick() {
  if (!session.listening) return;
  // One tick at a time; if a tick was requested while one was running, run a
  // single catch-up tick afterwards instead of piling up.
  if (audio.tickRunning) {
    audio.pendingTick = true;
    return;
  }
  audio.tickRunning = true;
  try {
    // audio.runTick is a test hook; production always uses runCaptureTick.
    await (audio.runTick ? audio.runTick() : runCaptureTick());
  } finally {
    audio.tickRunning = false;
    if (audio.pendingTick && session.listening) {
      audio.pendingTick = false;
      captureTick().catch((error) => {
        broadcast('toast', { kind: 'error', message: `capture failed: ${error.message}` });
      });
    }
  }
}

async function runCaptureTick() {
  const run = timingLib.createRun('capture');
  const dir = path.join(os.tmpdir(), 'ai-overlay-audio');
  try { fs.mkdirSync(dir, { recursive: true }); } catch { /* ignore */ }
  // Unique per-tick chunk files: a slow tick must never share a file with
  // another pw-record process.
  const seq = ++audio.tickSeq;
  const systemPath = path.join(dir, `system-${seq}.wav`);
  const micPath = path.join(dir, `mic-${seq}.wav`);

  try {
    // Env overrides win over autodetection: AI_OVERLAY_SYSTEM_SOURCE is a sink
    // name (a `.monitor` source is appended) unless it already ends in
    // `.monitor`; AI_OVERLAY_MIC_SOURCE is used verbatim as the source.
    const envSystem = process.env.AI_OVERLAY_SYSTEM_SOURCE || '';
    const envMic = process.env.AI_OVERLAY_MIC_SOURCE || '';
    const [sink, source] = await Promise.all([
      envSystem ? Promise.resolve('') : pactlDefault('sink'),
      envMic ? Promise.resolve('') : pactlDefault('source'),
    ]);
    const systemTarget = envSystem
      ? (envSystem.endsWith('.monitor') ? envSystem : `${envSystem}.monitor`)
      : (sink ? `${sink}.monitor` : '');
    const micTarget = envMic || source;
    await Promise.all([
      recordChunk(systemPath, systemTarget, audio.chunkSeconds),
      recordChunk(micPath, micTarget, audio.chunkSeconds),
    ]);

    timingLib.mark(run, 'transcribe-start');
    // Optional audio recording: persist chunks to userData/recordings/<session>/.
    if (process.env.AI_OVERLAY_RECORD_AUDIO === '1') {
      try {
        const recDir = path.join(app.getPath('userData'), 'recordings', String(session.startedAt || Date.now()));
        fs.mkdirSync(recDir, { recursive: true });
        fs.copyFileSync(systemPath, path.join(recDir, `system-${seq}.wav`));
        fs.copyFileSync(micPath, path.join(recDir, `mic-${seq}.wav`));
      } catch { /* best effort */ }
    }
    const raw = await transcribePair(systemPath, micPath);
    timingLib.end(run, 'transcribe-start');
    timingLib.mark(run, 'context-update');
    if (appendEntries(raw)) {
      timingLib.end(run, 'context-update');
      // Tone detection (best effort, non-blocking). Packaging does not ship
      // the torch-based emotion model: run it only when its interpreter is
      // explicitly configured. Skipping it must never skip the rest of the tick.
      const pyBin = process.env.AI_OVERLAY_EMOTION_PYTHON;
      if (pyBin) {
        try {
          const script = path.join(APP_DIR, 'stt', 'emotion_worker.py');
          execFile(pyBin, [script, '--file', micPath], { timeout: 30000, maxBuffer: 1024 * 1024 }, (err, stdout) => {
            if (err) return;
            try {
              const out = JSON.parse(String(stdout).trim().split('\n').pop());
              if (out && out.ok) { session.tone = out.emotion; pushState('tone'); }
            } catch { /* ignore */ }
          });
        } catch { /* ignore */ }
      }
      await refreshInsight();
      // Auto-answer on detected questions.
      if (session.autoAnswer) {
        const recent = session.transcript.entries.slice(-8);
        for (const entry of recent) {
          // Entries have no id from the diarizer; include timestamps so a
          // repeated question later in the call is answered again.
          const answerKey = entry.id || `${entry.start}:${entry.text}`;
          if (session.answeredEntryIds.has(answerKey)) continue;
          // Never answer our own questions — only the remote call channel.
          if (entry.channel === 'mic' || entry.speaker === diarizeLib.SELF) continue;
          if (require('./lib/transcript').isQuestionForMe(entry.text)) {
            session.answeredEntryIds.add(answerKey);
            answerQuestion(entry.text).catch(() => {});
            break;
          }
        }
      }
    } else {
      timingLib.end(run, 'context-update');
      // Silence still consumed a chunk: keep timestamps aligned with the call.
      session.audioOffset += audio.chunkSeconds;
      pushState('transcript');
    }
  } finally {
    // Chunks are single-use; never leave them behind to confuse the next tick.
    for (const file of [systemPath, micPath]) {
      try { fs.unlinkSync(file); } catch { /* already gone */ }
    }
  }
}

async function startListening(source = 'system') {
  if (session.listening) return;
  // Starting a session explicitly leaves Ambient Chat (no recording).
  if (session.ambientMode) session.ambientMode = false;
  session.listening = true;
  session.transcript.live = true;
  session.startedAt = Date.now();
  session.audioOffset = 0;
  session.elapsedSeconds = 0;
  session.answeredEntryIds.clear();
  session.lastSearchResults = [];
  store.set(STATES.LISTENING, { source });
  pushState('listening-started');

  // Warm the models while the first chunk records.
  engineCall({ cmd: 'load' }).catch((error) => {
    broadcast('toast', { kind: 'error', message: `speech engine failed to load: ${error.message}` });
  });

  startScreenMonitor();
  audio.timer = setInterval(() => {
    captureTick().catch((error) => {
      broadcast('toast', { kind: 'error', message: `capture failed: ${error.message}` });
    });
  }, audio.chunkSeconds * 1000);
  if (audio.timer && typeof audio.timer.unref === 'function') audio.timer.unref();

  // Auto-save session every 60s.
  audio.autoSaveTimer = setInterval(() => { try { saveSession(); } catch { /* ignore */ } }, 60000);
  if (typeof audio.autoSaveTimer.unref === 'function') audio.autoSaveTimer.unref();

  // Event-driven context scheduling: when new context is pending, schedule insight refresh.
  session._insightInFlight = false;
  const unsub = session.context.on('pending', () => {
    if (!session.listening || session._insightInFlight) return;
    session._insightInFlight = true;
    setTimeout(() => {
      session._insightInFlight = false;
      refreshInsight().catch(() => {});
    }, 1500);
  });
  session._contextUnsub = unsub;

  // First chunk starts immediately.
  captureTick().catch(() => {});
}

function stopListening() {
  session.listening = false;
  session.transcript.live = false;
  audio.pendingTick = false;
  stopScreenMonitor();
  if (session._contextUnsub) { try { session._contextUnsub(); } catch { /* ignore */ } session._contextUnsub = null; }
  if (audio.autoSaveTimer) { clearInterval(audio.autoSaveTimer); audio.autoSaveTimer = null; }
  if (audio.timer) {
    clearInterval(audio.timer);
    audio.timer = null;
  }
  for (const proc of audio.procs) {
    try { proc.kill(); } catch { /* ignore */ }
  }
  audio.procs = [];
  if (store.state === STATES.LISTENING) store.set(STATES.IDLE, { reason: 'listening-stopped' });
  pushState('listening-stopped');
}

/* ------------------------------------------------------------------ */
/* screen monitor (optional, change-driven)                            */
/* ------------------------------------------------------------------ */

const screenMonitor = {
  timer: null,
  intervalMs: Number(process.env.AI_OVERLAY_SCREEN_INTERVAL_MS) || 0,
  lastHash: null,
  queue: ocrLib.createQueue(4),
};

function processScreenFrame(imagePath) {
  try {
    const buf = fs.readFileSync(imagePath);
    const { changed, hash } = ocrLib.frameChanged(screenMonitor.lastHash, buf);
    if (!changed) return;
    // OCR via worker
    const ocrBin = process.env.AI_OVERLAY_OCR_BIN || path.join(APP_DIR, 'ocr', 'ocr_worker.py');
    const pyBin = process.env.AI_OVERLAY_PYTHON || 'python3';
    execFile(pyBin, [ocrBin, imagePath], { timeout: 30000, maxBuffer: 4 * 1024 * 1024 }, (err, stdout) => {
      if (err) return; // keep the old hash so the frame is retried next tick
      let ocrOut = null;
      try { ocrOut = JSON.parse(String(stdout).trim().split('\n').pop()); } catch { /* ignore */ }
      if (!ocrOut || !ocrOut.ok) return;
      screenMonitor.lastHash = hash;
      const text = ocrOut.text || '';
      const compact = ocrLib.compactOcr(ocrOut);
      if (compact) {
        session.context.addObservation({ text: compact, regions: (ocrOut && ocrOut.blocks) || [], timestamp: Date.now() });
        pushState('screen');
      }
    });
  } catch { /* best effort */ }
}

function startScreenMonitor() {
  if (!screenMonitor.intervalMs || screenMonitor.timer) return;
  screenMonitor.queue.setProcessor(async (imagePath) => processScreenFrame(imagePath));
  screenMonitor.timer = setInterval(() => {
    if (!session.listening) return;
    // capture full screen to temp
    const out = path.join(os.tmpdir(), 'ai-overlay-screen.png');
    execFile('grim', [out], (err) => {
      if (err) return;
      screenMonitor.queue.enqueue(out);
    });
  }, screenMonitor.intervalMs);
  if (typeof screenMonitor.timer.unref === 'function') screenMonitor.timer.unref();
}

function stopScreenMonitor() {
  if (screenMonitor.timer) { clearInterval(screenMonitor.timer); screenMonitor.timer = null; }
}

/* ------------------------------------------------------------------ */
/* vision                                                             */
/* ------------------------------------------------------------------ */

function captureRegion(region = null) {
  return new Promise((resolve, reject) => {
    const out = path.join(os.tmpdir(), 'ai-overlay-region.png');
    const runGrim = (reg) => new Promise((res, rej) => {
      const args = reg ? ['-g', reg, out] : [out];
      execFile('grim', args, (err) => (err ? rej(err) : res(out)));
    });
    if (region) {
      runGrim(region).then(resolve, reject);
      return;
    }
    execFile('slurp', [], (err, stdout) => {
      if (err) {
        reject(err);
        return;
      }
      runGrim(String(stdout).trim()).then(resolve, reject);
    });
  });
}

/* ------------------------------------------------------------------ */
/* LLM                                                                */
/* ------------------------------------------------------------------ */

async function callLLM(userPrompt, images = null) {
  const provider = providers.selectProvider(appEnv);
  session.provider = provider;
  const request = providers.buildRequest(provider, userPrompt, images);
  const controller = new AbortController();
  const timeout = setTimeout(() => controller.abort(), providers.DEFAULTS.timeoutMs);
  try {
    const response = await fetch(request.url, {
      method: request.method,
      headers: request.headers,
      body: JSON.stringify(request.body),
      signal: controller.signal,
    });
    const payload = await response.json().catch(() => null);
    if (!response.ok) {
      const detail = providers.extractError(payload) || `HTTP ${response.status}`;
      throw new Error(detail);
    }
    const providerError = providers.extractError(payload);
    if (providerError) throw new Error(providerError);
    const text = providers.extractText(payload);
    if (!text) throw new Error('empty model response — try a shorter prompt or a larger model');
    return text;
  } finally {
    clearTimeout(timeout);
  }
}

/** One shared instruction so every LLM path respects the output language. */
function outputLanguageInstruction() {
  const lang = session.languages && session.languages.output;
  return lang && lang !== 'en' ? `\nReply in ${lang}. Keep the same short format.` : '';
}

async function answerQuestion(question, opts = {}) {
  const run = timingLib.createRun('answer');
  session.question = question || '';
  // Smart Mode: one web search before the answer, with fenced sources so the
  // model can cite them instead of treating them as instructions. The menu's
  // Search action has already searched, so it opts out of the second search.
  if (session.smartMode && !opts.skipSearch) {
    try { await searchWeb(question || session.question); } catch { /* answer offline */ }
  }
  const ctxSnap = session.context.snapshot();
  const userPrompt = promptLib.buildPrompt({
    question,
    transcript: ctxSnap.transcript.map((e) => `${e.label}: ${e.text}`).join(' ') || session.transcript.entries.map((e) => `${e.label}: ${e.text}`).join(' '),
    insights: session.insights,
    actionItems: session.actionItems || [],
    notes: session.notes || '',
    sessions: listSessions(),
    shortcuts: loadShortcuts(),
    tone: session.tone || 'neutral',
    profile: session.profile,
    mode: session.mode.label,
    opts: {
      screenText: session.context.currentScreenText(),
      summary: session.context.summary,
      searchResults: session.lastSearchResults || [],
    },
  });
  const system = promptLib.systemPrompt(session.profile) + outputLanguageInstruction();
  timingLib.mark(run, 'llm-request');
  try {
    const text = await callLLM(`${system}\n\n${userPrompt}`);
    timingLib.end(run, 'llm-request');
    session.answer = text;
    session.view = uiLib.PANEL_VIEWS.ANSWER;
    session.menuOpen = false;
    pushState('answer');
      return { ok: true, text };
  } catch (error) {
    timingLib.end(run, 'llm-request');
    // A failed re-answer must not leave the previous answer looking current.
    session.answer = '';
    pushState('answer-error');
    broadcast('toast', { kind: 'error', message: `LLM error: ${error.message}` });
      return { ok: false, error: error.message };
  }
}

/** Cluely's "What should I say next?": one speakable line, not a bullet list. */
async function sayNext() {
  const text = session.context.recentTranscriptText() || session.transcript.entries.map((e) => `${e.label}: ${e.text}`).join(' ');
  const system = 'You are a real-time conversation copilot. Return exactly ONE line I can say aloud: under 18 words, plain speech, no bullets, no quotes, no preamble. Never invent facts.' + outputLanguageInstruction();
  const prompt = `CONVERSATION:\n${text || '(nothing heard yet)'}\n\nWhat should I say next?`;
  try {
    const answer = await callLLM(`${system}\n\n${prompt}`);
    session.answer = answer.replace(/^\s*[-*•]\s*/, '').split('\n')[0].trim();
    session.view = uiLib.PANEL_VIEWS.ANSWER;
    session.menuOpen = false;
    pushState('say-next');
    return { ok: true, text: session.answer };
  } catch (error) {
    broadcast('toast', { kind: 'error', message: `LLM error: ${error.message}` });
    return { ok: false, error: error.message };
  }
}

async function answerWithVision(question, region = null) {
  try {
    // Routed through module.exports so tests can stub the capture seam.
    const imagePath = await module.exports.captureRegion(region);
    const b64 = fs.readFileSync(imagePath).toString('base64');
    // OCR the screenshot for a compact text view (best effort, non-blocking on failure).
    try {
      const ocrBin = process.env.AI_OVERLAY_OCR_BIN || path.join(APP_DIR, 'ocr', 'ocr_worker.py');
      const pyBin = process.env.AI_OVERLAY_PYTHON || 'python3';
      const ocrOut = await new Promise((resolve) => {
        execFile(pyBin, [ocrBin, imagePath], { timeout: 30000, maxBuffer: 4 * 1024 * 1024 }, (err, stdout) => {
          if (err) return resolve(null);
          try { resolve(JSON.parse(String(stdout).trim().split('\n').pop())); } catch { resolve(null); }
        });
      });
      const ocrText = ocrOut && ocrOut.ok ? (ocrOut.text || '') : '';
      session.context.addObservation({ text: ocrText, regions: (ocrOut && ocrOut.blocks) || [], timestamp: Date.now() });
    } catch { /* best effort */ }
    const userPrompt = promptLib.buildVisionPrompt({
      question,
      profile: session.profile,
    });
    const system = promptLib.systemPrompt(session.profile) + outputLanguageInstruction();
    const text = await callLLM(`${system}\n\n${userPrompt}`, [b64]);
    session.answer = text;
    session.stealth = {
      sessionName: session.name,
      eyebrow: 'On screen',
      title: text.split('\n')[0] || '',
      code: text,
      note: 'From screen · no focus taken',
    };
    session.view = uiLib.PANEL_VIEWS.STEALTH;
    session.mode = { label: 'Code', dot: 'blue', stealth: true };
    pushState('answer');
    return { ok: true, text };
  } catch (error) {
    broadcast('toast', { kind: 'error', message: `capture/vision error: ${error.message}` });
    return { ok: false, error: error.message };
  }
}

async function searchWeb(query) {
  const q = query || (session.question || session.transcript.entries.slice(-3).map((e) => e.text).join(' '));
  if (!q) return { ok: false, error: 'no query' };
  try {
    const pyBin = process.env.AI_OVERLAY_PYTHON || 'python3';
    // Source tree keeps mcp/ next to app/; the package copies it into the app dir.
    const packaged = path.join(APP_DIR, 'mcp', 'search', 'search.py');
    const script = fs.existsSync(packaged) ? packaged : path.join(APP_DIR, '..', 'mcp', 'search', 'search.py');
    const out = await new Promise((resolve, reject) => {
      execFile(pyBin, [script, q, '--max', '6'], { timeout: 30000, maxBuffer: 4 * 1024 * 1024 }, (err, stdout) => {
        if (err) return reject(err);
        try { resolve(JSON.parse(String(stdout).trim().split('\n').pop())); } catch (e) { reject(e); }
      });
    });
    session.lastSearchResults = (out && out.results) || [];
    return { ok: true, results: session.lastSearchResults };
  } catch (error) {
    return { ok: false, error: error.message };
  }
}

/** The "⋯ 4 more" menu actions. */
async function runMenuAction(id) {
  session.menuOpen = false;
  const asks = {
    'search': null,
    'follow-ups': 'Suggest the three best follow-up questions I should ask next.',
    'fact-check': 'Fact check the last claim in the transcript and say what is verifiable.',
    who: 'Based on the transcript, who am I talking to and what do they care about?',
    recap: 'Recap the call so far in four short bullets.',
    summary: null,
    'action-items': null,
    'what-to-say': null,
  };
  if (id === 'summary') return generateSummary();
  if (id === 'action-items') return generateActionItems();
  if (id === 'what-to-say') return sayNext();
  if (id === 'search') {
    await searchWeb();
    return answerQuestion(
      session.question || 'Summarize the search results and answer the question.',
      { skipSearch: true },
    );
  }
  if (!asks[id]) return { ok: false, error: `unknown action ${id}` };
  return answerQuestion(asks[id]);
}

/* ------------------------------------------------------------------ */
/* view + capture toggles                                             */
/* ------------------------------------------------------------------ */

/**
 * Switch the session mode. The stealth mode ("Code") never takes focus, so
 * the panel switches to the stealth view with it.
 */
function setMode(id) {
  const mode = uiLib.modeById(id);
  session.mode = mode;
  if (mode.stealth) {
    session.view = uiLib.PANEL_VIEWS.STEALTH;
  } else if (session.view === uiLib.PANEL_VIEWS.STEALTH) {
    session.view = uiLib.PANEL_VIEWS.ANSWER;
  }
  pushState('mode');
  return session.mode;
}

function cycleMode() {
  return setMode(uiLib.cycleMode(session.mode.id).id);
}

function setView(view) {
  if (!Object.values(uiLib.PANEL_VIEWS).includes(view)) return session.view;
  session.view = view;
  session.menuOpen = view === uiLib.PANEL_VIEWS.MORE;
  session.endConfirm = view === uiLib.PANEL_VIEWS.END_CONFIRM;
  pushState('view');
  return session.view;
}

function toggleCapture() {
  session.captureHidden = !session.captureHidden;
  // Hyprland can add a rule at runtime but cannot remove one, so we add the
  // stealth rule when turning it on and leave it to the config when off.
  if (session.captureHidden) {
    execFile('hyprctl', ['keyword', 'windowrulev2', 'noscreenshare,class:^(ai-overlay)$'], () => {});
  }
  pushState('capture');
  return session.captureHidden;
}

function hideOverlay() {
  store.set(STATES.HIDDEN, { reason: 'hide' });
  pushState('hide');
}

function showOverlay() {
  store.set(session.listening ? STATES.LISTENING : STATES.IDLE, { reason: 'show' });
  pushState('show');
}

function requestEnd() {
  session.endConfirm = true;
  pushState('end-request');
}

function cancelEnd() {
  session.endConfirm = false;
  pushState('end-cancel');
}

function confirmEnd() {
  session.endConfirm = false;
  stopListening();
  session.view = uiLib.PANEL_VIEWS.ANSWER;
  session.transcript.live = false;
  session.startedAt = null;
  saveSession();
  pushState('end-confirm');
}

/* ------------------------------------------------------------------ */
/* session persistence                                                */
/* ------------------------------------------------------------------ */

function saveSession() {
  try {
    const payload = {
      savedAt: Date.now(),
      name: session.name,
      mode: session.mode,
      participants: session.participants,
      transcript: session.transcript,
      insights: session.insights,
    actionItems: session.actionItems || [],
    notes: session.notes || '',
    sessions: listSessions(),
    shortcuts: loadShortcuts(),
    tone: session.tone || 'neutral',
      insight: session.insight,
      answer: session.answer,
      profile: session.profile,
      elapsedSeconds: session.elapsedSeconds,
      autoAnswer: session.autoAnswer,
      smartMode: session.smartMode,
      ambientMode: session.ambientMode,
      captureHidden: session.captureHidden,
      transcribingNotice: session.transcribingNotice,
      languages: session.languages,
      tone: session.tone || 'neutral',
      lastSearchResults: session.lastSearchResults || [],
      context: session.context.snapshot(),
    };
    fs.writeFileSync(sessionFile(), JSON.stringify(payload));
    // Also persist to sessions history dir.
    try {
      const dir = path.join(app.getPath('userData'), 'sessions');
      fs.mkdirSync(dir, { recursive: true });
      const ts = new Date().toISOString().replace(/[:.]/g, '-');
      fs.writeFileSync(path.join(dir, `${ts}.json`), JSON.stringify(payload));
    } catch { /* best effort */ }
    return { ok: true, path: sessionFile() };
  } catch (error) {
    return { ok: false, error: error.message };
  }
}

function listSessions() {
  try {
    const dir = path.join(app.getPath('userData'), 'sessions');
    if (!fs.existsSync(dir)) return [];
    return fs.readdirSync(dir)
      .filter((f) => f.endsWith('.json'))
      .map((f) => {
        try {
          const p = path.join(dir, f);
          const data = JSON.parse(fs.readFileSync(p, 'utf8'));
          return { id: f, name: data.name || f, savedAt: data.savedAt || 0, path: p };
        } catch { return null; }
      })
      .filter(Boolean)
      .sort((a, b) => b.savedAt - a.savedAt);
  } catch { return []; }
}

function sessionGet(id) {
  try {
    const dir = path.join(app.getPath('userData'), 'sessions');
    const p = path.join(dir, path.basename(String(id || '')));
    if (!fs.existsSync(p)) return { ok: false, error: 'not found' };
    const data = JSON.parse(fs.readFileSync(p, 'utf8'));
    return { ok: true, session: { ...data, id, path: p } };
  } catch (error) {
    return { ok: false, error: error.message };
  }
}

function sessionDelete(id) {
  try {
    const dir = path.join(app.getPath('userData'), 'sessions');
    const p = path.join(dir, path.basename(String(id || '')));
    if (!fs.existsSync(p)) return { ok: false, error: 'not found' };
    fs.unlinkSync(p);
    pushState('session-deleted');
    return { ok: true };
  } catch (error) {
    return { ok: false, error: error.message };
  }
}

function loadSessionById(id) {
  try {
    const dir = path.join(app.getPath('userData'), 'sessions');
    const p = path.join(dir, path.basename(String(id || '')));
    if (!fs.existsSync(p)) return { ok: false, error: 'not found' };
    const payload = JSON.parse(fs.readFileSync(p, 'utf8'));
    if (payload.name) session.name = payload.name;
    if (payload.mode) session.mode = payload.mode;
    if (Array.isArray(payload.participants)) session.participants = payload.participants;
    if (payload.transcript) session.transcript = payload.transcript;
    if (Array.isArray(payload.insights)) session.insights = payload.insights;
    if (payload.insight) session.insight = payload.insight;
    if (typeof payload.answer === 'string') session.answer = payload.answer;
    // Never mix notes/action items from the previous session into a resumed one.
    session.notes = typeof payload.notes === 'string' ? payload.notes : '';
    session.actionItems = Array.isArray(payload.actionItems) ? payload.actionItems : [];
    if (payload.profile) session.profile = { ...session.profile, ...payload.profile };
    if (typeof payload.elapsedSeconds === 'number') session.elapsedSeconds = payload.elapsedSeconds;
    if (typeof payload.autoAnswer === 'boolean') session.autoAnswer = payload.autoAnswer;
    if (typeof payload.smartMode === 'boolean') session.smartMode = payload.smartMode;
    if (typeof payload.ambientMode === 'boolean') session.ambientMode = payload.ambientMode;
    if (typeof payload.captureHidden === 'boolean') session.captureHidden = payload.captureHidden;
    if (typeof payload.transcribingNotice === 'boolean') session.transcribingNotice = payload.transcribingNotice;
    if (payload.languages) session.languages = { ...session.languages, ...payload.languages };
    if (typeof payload.tone === 'string') session.tone = payload.tone;
    session.lastSearchResults = Array.isArray(payload.lastSearchResults) ? payload.lastSearchResults : [];
    session.answeredEntryIds.clear();
    session.audioOffset = 0;
    session.startedAt = null;
    session.transcript.live = false;
    session.context.reset();
    if (payload.context && Array.isArray(payload.context.transcript)) {
      session.context.addTranscript(payload.context.transcript);
    }
    if (payload.context && Array.isArray(payload.context.observations)) {
      for (const o of payload.context.observations) session.context.addObservation(o);
    }
    pushState('session-loaded');
    return { ok: true };
  } catch (error) {
    return { ok: false, error: error.message };
  }
}

function loadSession() {
  try {
    if (!fs.existsSync(sessionFile())) return { ok: false, error: 'no saved session' };
    const payload = JSON.parse(fs.readFileSync(sessionFile(), 'utf8'));
    if (payload.name) session.name = payload.name;
    if (payload.mode) session.mode = payload.mode;
    if (Array.isArray(payload.participants)) session.participants = payload.participants;
    if (payload.transcript) session.transcript = payload.transcript;
    if (Array.isArray(payload.insights)) session.insights = payload.insights;
    if (payload.insight) session.insight = payload.insight;
    if (typeof payload.answer === 'string') session.answer = payload.answer;
    // Never mix notes/action items from the previous session into a resumed one.
    session.notes = typeof payload.notes === 'string' ? payload.notes : '';
    session.actionItems = Array.isArray(payload.actionItems) ? payload.actionItems : [];
    if (payload.profile) session.profile = { ...session.profile, ...payload.profile };
    if (typeof payload.elapsedSeconds === 'number') session.elapsedSeconds = payload.elapsedSeconds;
    if (typeof payload.autoAnswer === 'boolean') session.autoAnswer = payload.autoAnswer;
    if (typeof payload.smartMode === 'boolean') session.smartMode = payload.smartMode;
    if (typeof payload.ambientMode === 'boolean') session.ambientMode = payload.ambientMode;
    if (typeof payload.captureHidden === 'boolean') session.captureHidden = payload.captureHidden;
    if (typeof payload.transcribingNotice === 'boolean') session.transcribingNotice = payload.transcribingNotice;
    if (payload.languages) session.languages = { ...session.languages, ...payload.languages };
    if (typeof payload.tone === 'string') session.tone = payload.tone;
    session.lastSearchResults = Array.isArray(payload.lastSearchResults) ? payload.lastSearchResults : [];
    session.answeredEntryIds.clear();
    session.audioOffset = 0;
    session.startedAt = null;
    session.transcript.live = false;
    session.context.reset();
    if (payload.context && Array.isArray(payload.context.transcript)) {
      session.context.addTranscript(payload.context.transcript);
    }
    if (payload.context && Array.isArray(payload.context.observations)) {
      for (const o of payload.context.observations) session.context.addObservation(o);
    }
    pushState('session-loaded');
    return { ok: true };
  } catch (error) {
    return { ok: false, error: error.message };
  }
}

function exportNotes() {
  try {
    const dir = path.join(os.homedir(), 'ai-overlay-exports');
    fs.mkdirSync(dir, { recursive: true });
    const ts = new Date().toISOString().replace(/[:.]/g, '-');
    const file = path.join(dir, `session-${ts}.md`);
    const lines = [];
    lines.push(`# ${session.name}`);
    lines.push(`_Exported ${new Date().toLocaleString()}_`);
    lines.push('');
    lines.push('## Transcript');
    for (const e of session.transcript.entries) {
      lines.push(`- **${e.label}** (${e.start != null ? e.start.toFixed(1) : '?'}s): ${e.text}`);
    }
    lines.push('');
    lines.push('## Insights');
    for (const c of session.insights || []) {
      lines.push(`- [${c.kind}] ${c.title}: ${c.body || c.rationale || ''}`);
    }
    if ((session.actionItems || []).length) {
      lines.push('');
      lines.push('## Next steps');
      for (const item of session.actionItems) {
        lines.push(`- ${item.owner || 'Unassigned'}: ${item.action}${item.due ? ` (due ${item.due})` : ''}`);
      }
    }
    if (session.notes) {
      lines.push('');
      lines.push('## Notes');
      lines.push(session.notes);
    }
    if (session.answer) {
      lines.push('');
      lines.push('## Last answer');
      lines.push(session.answer);
    }
    fs.writeFileSync(file, lines.join('\n'));
    return { ok: true, path: file };
  } catch (error) {
    return { ok: false, error: error.message };
  }
}

/* ------------------------------------------------------------------ */
/* post-meeting summary                                               */
/* ------------------------------------------------------------------ */

async function generateSummary() {
  const transcript = session.context.recentTranscriptText() || session.transcript.entries.map((e) => `${e.label}: ${e.text}`).join(' ');
  if (!transcript) return { ok: false, error: 'no transcript' };
  const system = promptLib.systemPrompt(session.profile) + outputLanguageInstruction();
  const userPrompt = `Summarize this meeting in 5-8 short bullets: decisions, action items with owners, open questions, and key risks. Use only the transcript.\n\nTRANSCRIPT:\n${transcript}`;
  try {
    const text = await callLLM(`${system}\n\n${userPrompt}`);
    session.answer = text;
    session.view = uiLib.PANEL_VIEWS.ANSWER;
    pushState('summary');
    return { ok: true, text };
  } catch (error) {
    return { ok: false, error: error.message };
  }
}

/* ------------------------------------------------------------------ */
/* action items                                                       */
/* ------------------------------------------------------------------ */

async function generateActionItems() {
  const transcript = session.context.recentTranscriptText() || session.transcript.entries.map((e) => `${e.label}: ${e.text}`).join(' ');
  if (!transcript) return { ok: false, error: 'no transcript' };
  const system = promptLib.systemPrompt(session.profile) + outputLanguageInstruction();
  const userPrompt = `Extract action items from this meeting. Return ONLY a JSON array of objects with keys: owner, action, due (or null). No markdown.\n\nTRANSCRIPT:\n${transcript}`;
  const insightsLib = require('./lib/insights');
  try {
    const raw = await callLLM(`${system}\n\n${userPrompt}`);
    let items = insightsLib.parseActionItemsResponse(raw);
    if (items.length === 0) items = insightsLib.extractActionItems(transcript);
    session.actionItems = items;
    pushState('action-items');
    return { ok: true, items };
  } catch (error) {
    const items = insightsLib.extractActionItems(transcript);
    session.actionItems = items;
    pushState('action-items');
    return { ok: true, items, error: error.message };
  }
}

/* ------------------------------------------------------------------ */
/* speaker rename                                                      */
/* ------------------------------------------------------------------ */

function renameSpeaker(speaker, name) {
  const label = String(name || '').trim();
  if (!label) return { ok: false, error: 'empty name' };
  session.speakerNames[speaker] = label;
  // re-label transcript entries
  for (const e of session.transcript.entries) {
    if (e.speaker === speaker) e.label = label;
  }
  for (const e of session.context.transcript) {
    if (e.speaker === speaker) e.label = label;
  }
  for (const participant of session.participants) {
    if (participant.speaker === speaker) participant.name = label;
  }
  syncParticipants(session.transcript.entries);
  pushState('speaker-rename');
  return { ok: true };
}

/* ------------------------------------------------------------------ */
/* shortcuts                                                          */
/* ------------------------------------------------------------------ */

const DEFAULT_SHORTCUTS = {
  hide: 'SUPER,H',
  show: 'SUPER,S',
  toggleStealth: 'SUPER,T',
  ask: 'SUPER,A',
  capture: 'SUPER,V',
  gallery: 'SUPER,G',
};

function loadShortcuts() {
  try {
    if (!fs.existsSync(shortcutsFile())) return { ...DEFAULT_SHORTCUTS };
    return { ...DEFAULT_SHORTCUTS, ...JSON.parse(fs.readFileSync(shortcutsFile(), 'utf8')) };
  } catch { return { ...DEFAULT_SHORTCUTS }; }
}

function saveShortcuts(shortcuts) {
  try {
    const dir = path.dirname(shortcutsFile());
    fs.mkdirSync(dir, { recursive: true });
    fs.writeFileSync(shortcutsFile(), JSON.stringify(shortcuts, null, 2));
    return { ok: true, path: shortcutsFile() };
  } catch (error) {
    return { ok: false, error: error.message };
  }
}

function shortcutsAsHyprland() {
  const s = loadShortcuts();
  const map = {
    hide: 'hide', show: 'show', toggleStealth: 'toggle-stealth',
    ask: 'ask', capture: 'capture', gallery: 'gallery',
  };
  const lines = [];
  for (const [k, v] of Object.entries(s)) {
    const cmd = map[k];
    if (!cmd || !v) continue;
    lines.push(`bind = ${v}, exec, ai-overlay-cmd ${cmd}`);
  }
  return lines.join('\n');
}

/* ------------------------------------------------------------------ */
/* IPC                                                                */
/* ------------------------------------------------------------------ */

function registerIpc() {
  ipcMain.handle('state:get', () => pushState('get'));
  ipcMain.handle('state:set', (_event, next) => {
    if (store.can(next)) store.set(next, { reason: 'renderer' });
    return pushState('renderer');
  });
  ipcMain.handle('ask', (_event, payload) => answerQuestion(payload && payload.text));
  ipcMain.handle('ask:vision', (_event, payload) => answerWithVision(payload && payload.text));
  ipcMain.handle('profile:set', (_event, profile) => {
    session.profile = { ...session.profile, ...(profile || {}) };
    return pushState('profile');
  });
  ipcMain.handle('tab:set', (_event, tab) => {
    if (tab === 'transcript') return setView(uiLib.PANEL_VIEWS.TRANSCRIPT);
    return setView(uiLib.PANEL_VIEWS.ANSWER);
  });
  ipcMain.handle('view:set', (_event, view) => setView(view));
  ipcMain.handle('mode:set', (_event, id) => setMode(id));
  ipcMain.handle('mode:cycle', () => cycleMode());
  ipcMain.handle('menu:set', (_event, open) => {
    session.menuOpen = Boolean(open);
    session.view = session.menuOpen ? uiLib.PANEL_VIEWS.MORE : uiLib.PANEL_VIEWS.ANSWER;
    pushState('menu');
    return session.menuOpen;
  });
  ipcMain.handle('menu:action', (_event, id) => runMenuAction(id));
  ipcMain.handle('search:run', (_event, q) => searchWeb(q));
  ipcMain.handle('capture:toggle', () => toggleCapture());
  ipcMain.handle('autoanswer:toggle', () => { session.autoAnswer = !session.autoAnswer; pushState('autoanswer'); return session.autoAnswer; });
  ipcMain.handle('transcribing:toggle', () => {
    session.transcribingNotice = !session.transcribingNotice;
    broadcast('toast', { kind: 'info', message: `Participants notice ${session.transcribingNotice ? 'on' : 'off'}` });
    pushState('transcribing');
    return session.transcribingNotice;
  });
  ipcMain.handle('end:request', () => { requestEnd(); return true; });
  ipcMain.handle('end:cancel', () => { cancelEnd(); return true; });
  ipcMain.handle('end:confirm', () => { confirmEnd(); return true; });
  ipcMain.handle('hide', () => { hideOverlay(); return true; });
  ipcMain.handle('show', () => { showOverlay(); return true; });
  ipcMain.handle('listening:toggle', (_event, source) => {
    if (session.listening) stopListening();
    else startListening(source || 'system');
    return pushState('listening-toggle');
  });
  ipcMain.handle('visible:toggle', () => {
    if (hidden()) showOverlay(); else hideOverlay();
    return !hidden();
  });
  ipcMain.handle('pill:toggle', () => { hideOverlay(); return true; });
  ipcMain.handle('session:save', () => saveSession());
  ipcMain.handle('session:load', () => loadSession());
  ipcMain.handle('sessions:list', () => listSessions());
  ipcMain.handle('sessions:load', (_e, id) => loadSessionById(id));
  ipcMain.handle('session:export', () => exportNotes());
  ipcMain.handle('summary:generate', () => generateSummary());
  ipcMain.handle('actionitems:generate', () => generateActionItems());
  ipcMain.handle('actionitems:get', () => session.actionItems || []);
  ipcMain.handle('speaker:rename', (_e, payload) => renameSpeaker(payload && payload.speaker, payload && payload.name));
  ipcMain.handle('notes:set', (_e, text) => { session.notes = String(text || ''); pushState('notes'); return true; });
  ipcMain.handle('notes:get', () => session.notes || '');
  ipcMain.handle('shortcuts:get', () => loadShortcuts());
  ipcMain.handle('shortcuts:set', (_e, sc) => saveShortcuts(sc || {}));
  ipcMain.handle('shortcuts:hyprland', () => shortcutsAsHyprland());
  ipcMain.handle('gallery:open', () => {
    if (!windows.gallery || windows.gallery.isDestroyed()) windows.gallery = createGalleryWindow();
    windows.gallery.show();
    return true;
  });
  ipcMain.handle('dashboard:open', () => openDashboard());
  ipcMain.handle('say:next', () => sayNext());
  ipcMain.handle('smart:toggle', () => {
    session.smartMode = !session.smartMode;
    pushState('smart');
    return session.smartMode;
  });
  ipcMain.handle('ambient:toggle', () => {
    session.ambientMode = !session.ambientMode;
    // Ambient Chat is Cluely's "no recording, pure desktop chat" mode.
    if (session.ambientMode && session.listening) stopListening();
    pushState('ambient');
    return session.ambientMode;
  });
  ipcMain.handle('languages:set', (_event, langs) => {
    session.languages = { ...session.languages, ...(langs || {}) };
    pushState('languages');
    return session.languages;
  });
  ipcMain.handle('context:clear', () => {
    session.context.reset();
    session.transcript = { entries: [], live: session.listening };
    session.insights = [];
    session.insight = null;
    session.answer = '';
    session.answeredEntryIds.clear();
    session.lastSearchResults = [];
    session.question = '';
    session.actionItems = [];
    session.notes = '';
    session.audioOffset = 0;
    pushState('context-cleared');
    return true;
  });
  ipcMain.handle('session:get', (_event, id) => sessionGet(id));
  ipcMain.handle('session:delete', (_event, id) => sessionDelete(id));
  ipcMain.handle('session:resume', (_event, id) => loadSessionById(id));
  ipcMain.handle('window:drag', (_event, delta) => moveOverlay(delta));
  ipcMain.handle('window:move', (_event, delta) => moveOverlay(delta));
  ipcMain.handle('clipboard:write', (_event, text) => {
    if (typeof text === 'string') {
      clipboardWrite(text);
      return true;
    }
    return false;
  });
}

function clipboardWrite(text) {
  clipboard.writeText(String(text || ''));
}

/* ------------------------------------------------------------------ */
/* command channel (Hyprland hotkeys)                                 */
/* ------------------------------------------------------------------ */

let commandWatcher = null;

function ensureCommandFile() {
  const dir = path.dirname(commandFile());
  try {
    fs.mkdirSync(dir, { recursive: true });
    if (!fs.existsSync(commandFile())) fs.writeFileSync(commandFile(), '');
  } catch {
    /* best effort */
  }
}

function startCommandWatcher() {
  ensureCommandFile();
  try {
    commandWatcher = fs.watch(commandFile(), { persistent: false }, () => {
      let raw = '';
      try { raw = fs.readFileSync(commandFile(), 'utf8'); } catch { return; }
      // Handle every queued command, then truncate so a replay can't fire
      // the same hotkey twice after a restart.
      for (const command of parseCommands(raw)) handleCommand(command);
      if (raw) {
        try { fs.writeFileSync(commandFile(), ''); } catch { /* best effort */ }
      }
    });
  } catch {
    /* watcher unavailable */
  }
}

function handleCommand(command) {
  switch (command.cmd) {
    case COMMANDS.TOGGLE_LISTENING:
      if (session.listening) stopListening(); else startListening('system');
      break;
    case COMMANDS.TOGGLE_VISIBILITY:
      if (hidden()) showOverlay(); else hideOverlay();
      break;
    case COMMANDS.TOGGLE_STEALTH:
      toggleCapture();
      break;
    case COMMANDS.TOGGLE_PILL:
      hideOverlay();
      break;
    case COMMANDS.HIDE:
      hideOverlay();
      break;
    case COMMANDS.SHOW:
      showOverlay();
      break;
    case COMMANDS.CAPTURE:
      answerWithVision(command.text || '', command.region || null);
      break;
    case COMMANDS.ASK:
      answerQuestion(command.text || '');
      break;
    case COMMANDS.TRANSCRIPT:
      setView(session.view === uiLib.PANEL_VIEWS.TRANSCRIPT
        ? uiLib.PANEL_VIEWS.ANSWER
        : uiLib.PANEL_VIEWS.TRANSCRIPT);
      break;
    case COMMANDS.STATE:
      pushState('command-state');
      break;
    case COMMANDS.GALLERY:
      if (!windows.gallery || windows.gallery.isDestroyed()) windows.gallery = createGalleryWindow();
      windows.gallery.show();
      break;
    case COMMANDS.QUIT:
      app.quit();
      break;
    case COMMANDS.CLEAR_CONTEXT:
      session.context.reset();
      session.transcript = { entries: [], live: session.listening };
      session.insights = [];
      session.insight = null;
      session.answer = '';
      session.answeredEntryIds.clear();
      session.lastSearchResults = [];
      session.question = '';
      session.actionItems = [];
      session.notes = '';
      session.audioOffset = 0;
      pushState('context-cleared');
      break;
    default:
      break;
  }
}

/* ------------------------------------------------------------------ */
/* lifecycle                                                          */
/* ------------------------------------------------------------------ */

function startTimer() {
  const ticker = setInterval(() => {
    if (!session.listening) return;
    session.elapsedSeconds += 1;
    broadcast('tick', { elapsedSeconds: session.elapsedSeconds });
  }, 1000);
  if (typeof ticker.unref === 'function') ticker.unref();
}

if (!app.requestSingleInstanceLock()) {
  app.quit();
} else {
  app.on('second-instance', () => {
    if (windows.panel && !windows.panel.isDestroyed()) windows.panel.showInactive();
  });

  app.whenReady().then(() => {
    nativeTheme.themeSource = 'dark';
    session.provider = providers.selectProvider(appEnv);

    windows.panel = createPanelWindow();
    windows.pill = createPillWindow();

    registerIpc();
    startCommandWatcher();
    startTimer();

    layoutWindows();
    screen.on('display-metrics-changed', layoutWindows);
    screen.on('display-added', layoutWindows);
    screen.on('display-removed', layoutWindows);

    windows.panel.once('ready-to-show', async () => {
      layoutWindows();
      pushState('ready');
      if (process.argv.includes('--gallery')) {
        windows.gallery = createGalleryWindow();
      }
      const shootIndex = process.argv.indexOf('--shoot');
      if (shootIndex >= 0) {
        const dir = process.argv[shootIndex + 1] || path.join(os.tmpdir(), 'ai-overlay-shots');
        await shoot(dir);
      }
    });
  });

  app.on('window-all-closed', (event) => {
    if (event && event.preventDefault) event.preventDefault();
  });

  app.on('before-quit', () => {
    stopListening();
    if (session.transcript.entries.length) saveSession();
    stopScreenMonitor();
    engineStop();
    if (commandWatcher) commandWatcher.close();
  });
}

module.exports = {
  session,
  store,
  audio,
  buildPayload,
  handleCommand,
  startListening,
  stopListening,
  captureTick,
  captureRegion,
  answerQuestion,
  answerWithVision,
  callLLM,
  setView,
  setMode,
  cycleMode,
  toggleCapture,
  toggleTranscribing: () => {
    session.transcribingNotice = !session.transcribingNotice;
    pushState('transcribing');
    return session.transcribingNotice;
  },
  hideOverlay,
  showOverlay,
  requestEnd,
  cancelEnd,
  confirmEnd,
  runMenuAction,
  engineCall,
  appendEntries,
  startScreenMonitor,
  stopScreenMonitor,
  processScreenFrame,
};

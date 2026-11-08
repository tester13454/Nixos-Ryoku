'use strict';

/**
 * Real-time context engine.
 *
 * Maintains a bounded, event-driven view of the live session: transcript
 * segments with speaker + timestamp, screen observations correlated by time,
 * and a compact summary that retains older context. Nothing here touches the
 * network or the model; it only shapes state that the prompt layer consumes.
 *
 * Event-driven: callers register listeners via `on(event, fn)`. Events:
 *   - 'transcript'  when transcript entries are added or corrected
 *   - 'screen'      when a screen observation is added
 *   - 'summary'     when the compact summary changes
 *   - 'pending'     when there is new unprocessed context (debounced)
 */

const { tailWindow } = require('./transcript');
const { EventEmitter } = require('node:events');

const DEFAULTS = Object.freeze({
  maxTranscriptEntries: 200,
  rollingWords: 400,
  screenObservations: 8,
  summaryChars: 1200,
  significantScreenChangeChars: 40,
  debounceMs: 250,
});

function now() {
  return Date.now();
}

function makeEntry(entry = {}) {
  return {
    id: entry.id || `t-${now()}-${Math.random().toString(36).slice(2, 8)}`,
    speaker: entry.speaker !== undefined ? entry.speaker : null,
    label: entry.label || 'Unknown',
    channel: entry.channel || 'call',
    start: Number.isFinite(entry.start) ? entry.start : null,
    end: Number.isFinite(entry.end) ? entry.end : null,
    text: String(entry.text || '').trim(),
    source: entry.source || 'said', // said | seen | inferred | retrieved
    timestamp: Number.isFinite(entry.timestamp) ? entry.timestamp : now(),
    corrected: false,
  };
}

function makeObservation(obs = {}) {
  return {
    id: obs.id || `s-${now()}-${Math.random().toString(36).slice(2, 8)}`,
    text: String(obs.text || '').trim(),
    regions: Array.isArray(obs.regions) ? obs.regions : [],
    timestamp: Number.isFinite(obs.timestamp) ? obs.timestamp : now(),
    source: 'seen',
  };
}

function createContext(initial = {}) {
  const emitter = new EventEmitter();
  const state = {
    transcript: [],
    observations: [],
    summary: '',
    pendingSince: null,
    lastInferenceAt: null,
    debounceTimer: null,
  };

  const cfg = { ...DEFAULTS, ...(initial.config || {}) };

  function schedulePending() {
    if (state.debounceTimer) clearTimeout(state.debounceTimer);
    state.debounceTimer = setTimeout(() => {
      state.debounceTimer = null;
      emitter.emit('pending', { since: state.pendingSince });
    }, cfg.debounceMs);
    if (typeof state.debounceTimer.unref === 'function') state.debounceTimer.unref();
  }

  function addTranscript(entries) {
    const list = Array.isArray(entries) ? entries : [entries];
    let added = 0;
    for (const e of list) {
      const entry = makeEntry(e);
      if (!entry.text) continue;
      state.transcript.push(entry);
      added += 1;
    }
    if (state.transcript.length > cfg.maxTranscriptEntries) {
      const dropped = state.transcript.splice(0, state.transcript.length - cfg.maxTranscriptEntries);
      compactSummary(dropped);
    }
    if (added > 0) {
      state.pendingSince = state.pendingSince || now();
      emitter.emit('transcript', { added, total: state.transcript.length });
      schedulePending();
    }
    return state.transcript.length;
  }

  /**
   * Correct a previously transcribed entry in place. Matches by id; falls back
   * to the last entry with the same speaker when no id is given.
   */
  function correctTranscript(correction = {}) {
    let target = null;
    if (correction.id) {
      target = state.transcript.find((e) => e.id === correction.id);
    } else if (correction.index !== undefined) {
      target = state.transcript[correction.index];
    } else if (correction.speaker !== undefined) {
      for (let i = state.transcript.length - 1; i >= 0; i -= 1) {
        if (state.transcript[i].speaker === correction.speaker) { target = state.transcript[i]; break; }
      }
    }
    if (!target) return false;
    if (correction.text !== undefined) target.text = String(correction.text).trim();
    if (correction.label !== undefined) target.label = correction.label;
    if (correction.end !== undefined) target.end = correction.end;
    target.corrected = true;
    emitter.emit('transcript', { corrected: true, id: target.id });
    schedulePending();
    return true;
  }

  function compactSummary(dropped) {
    if (!dropped.length) return;
    const chunk = dropped.map((e) => `${e.label}: ${e.text}`).join(' ');
    const next = `${state.summary} ${chunk}`.trim();
    const prev = state.summary;
    state.summary = next.length > cfg.summaryChars
      ? `... ${next.slice(next.length - cfg.summaryChars)}`
      : next;
    if (state.summary !== prev) emitter.emit('summary', { summary: state.summary });
  }

  function addObservation(obs) {
    const o = makeObservation(obs);
    if (!o.text && (!o.regions || !o.regions.length)) return state.observations.length;
    const prev = state.observations[state.observations.length - 1];
    state.observations.push(o);
    if (state.observations.length > cfg.screenObservations) {
      state.observations.splice(0, state.observations.length - cfg.screenObservations);
    }
    // significant change? update summary with a screen note
    let significant = !prev || Math.abs((prev.text || '').length - o.text.length) >= cfg.significantScreenChangeChars
      || (prev.text || '').slice(0, 60) !== o.text.slice(0, 60);
    if (significant && o.text) {
      const note = `[screen] ${o.text.slice(0, 200)}`;
      const next = `${state.summary} ${note}`.trim();
      const trimmed = next.length > cfg.summaryChars ? `... ${next.slice(next.length - cfg.summaryChars)}` : next;
      if (trimmed !== state.summary) {
        state.summary = trimmed;
        emitter.emit('summary', { summary: state.summary, reason: 'screen' });
      }
    }
    state.pendingSince = state.pendingSince || now();
    emitter.emit('screen', { id: o.id, significant });
    schedulePending();
    return state.observations.length;
  }

  function recentTranscriptText() {
    const lines = state.transcript.map((e) => `${e.label}: ${e.text}`);
    return tailWindow(lines.join(' '), cfg.rollingWords);
  }

  function currentScreenText() {
    const last = state.observations[state.observations.length - 1];
    return last ? last.text : '';
  }

  function markInference() {
    state.lastInferenceAt = now();
    state.pendingSince = null;
    if (state.debounceTimer) { clearTimeout(state.debounceTimer); state.debounceTimer = null; }
  }

  function hasPending() {
    return state.pendingSince !== null;
  }

  function bounded() {
    return state.transcript.length <= cfg.maxTranscriptEntries &&
      state.observations.length <= cfg.screenObservations &&
      state.summary.length <= cfg.summaryChars;
  }

  function snapshot() {
    return {
      transcript: state.transcript.map((e) => ({ ...e })),
      observations: state.observations.map((o) => ({ ...o })),
      summary: state.summary,
      hasPending: hasPending(),
      lastInferenceAt: state.lastInferenceAt,
    };
  }

  function reset() {
    state.transcript = [];
    state.observations = [];
    state.summary = '';
    state.pendingSince = null;
    state.lastInferenceAt = null;
    if (state.debounceTimer) { clearTimeout(state.debounceTimer); state.debounceTimer = null; }
  }

  function on(event, fn) { emitter.on(event, fn); return () => emitter.off(event, fn); }

  return {
    config: cfg,
    on,
    addTranscript,
    correctTranscript,
    addObservation,
    recentTranscriptText,
    currentScreenText,
    markInference,
    hasPending,
    bounded,
    snapshot,
    reset,
    get summary() { return state.summary; },
    get transcript() { return state.transcript; },
    get observations() { return state.observations; },
  };
}

module.exports = {
  DEFAULTS,
  createContext,
  makeEntry,
  makeObservation,
};

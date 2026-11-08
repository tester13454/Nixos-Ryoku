'use strict';

/**
 * Deterministic mock session payloads used by the state gallery.
 *
 * The gallery loads the real renderer in an iframe with a `?mock=` parameter,
 * so every specimen is drawn by production code — the sheet can never drift
 * away from the app.
 */

const { STATES, visibleSurfaces } = require('./state');
const { PANEL_VIEWS, PILL_VARIANTS, modeById } = require('./ui');
const { detectInsights } = require('./insights');

const SESSION_NAME = 'Northwind · discovery';
const SESSION_CLOCK = '02:14 pm';

const PARTICIPANTS = [
  { id: 'p1', name: 'Priya Raman', role: 'VP Ops', speaker: 0 },
  { id: 'you', name: 'You', role: '', speaker: 'self' },
];

const TRANSCRIPT_ENTRIES = [
  { speaker: 0, label: 'Priya Raman', channel: 'call', start: 0.2, end: 3.1, text: 'Six weeks is longer than we planned for.' },
  { speaker: 'self', label: 'You', channel: 'mic', start: 3.4, end: 6.2, text: 'Understood — what would make that feel safer?' },
  { speaker: 0, label: 'Priya Raman', channel: 'call', start: 6.6, end: 8.9, text: 'Proof it works at our size, honestly.' },
  { speaker: 'self', label: 'You', channel: 'mic', start: 9.2, end: 11.4, text: 'We can start smaller than you think.' },
];

const INSIGHT = {
  kind: 'Objection',
  tag: 'rollout time',
  title: 'Offer 14-day pilot, intro to Northwind ops lead.',
  rationale: 'She’s anchored on six weeks. A pilot reframes it as reversible, and the ops lead is the reference that survives procurement. Pricing deck v4, p.9.',
  sources: 1,
};

const ANSWER = 'Offer the 14-day pilot with a named engineer and the Northwind ops lead as the reference. Keep the rollout reversible: one team, two weeks, a written exit.';

const STEALTH = {
  sessionName: 'Screening · live coding',
  participants: [
    { id: 'p1', name: 'Interviewer', role: '', speaker: 0 },
    { id: 'you', name: 'You', role: '', speaker: 'self' },
  ],
  eyebrow: 'On screen · two-sum',
  title: 'Track seen values in a map; return on complement hit.',
  code: 'for i, n in enumerate(nums):\n  if t - n in seen: return seen[t - n], i\n  seen[n] = i',
  note: 'Linear, single pass',
};

const BASE_TRANSCRIPT = TRANSCRIPT_ENTRIES.map((entry) => `${entry.label}: ${entry.text}`).join(' ');

/**
 * Build a full renderer payload for a specimen.
 * @param {string} specimen one of the ids in SPECIMENS below
 */
function buildMockState(specimen = 'answer', overrides = {}) {
  const hidden = specimen === 'minimized' || specimen === 'hidden';
  const state = specimen === 'idle' || specimen === 'off'
    ? STATES.IDLE
    : (hidden ? STATES.HIDDEN : STATES.LISTENING);

  const listening = specimen !== 'idle' && specimen !== 'off';
  const captureHidden = specimen === 'capture-hidden' || specimen === 'minimized';
  const pillOnly = specimen === 'idle' || specimen === 'listening'
    || specimen === 'capture-hidden' || specimen === 'minimized';

  const view = specimen === 'why' ? PANEL_VIEWS.WHY
    : specimen === 'more' ? PANEL_VIEWS.MORE
      : specimen === 'stealth' ? PANEL_VIEWS.STEALTH
        : specimen === 'transcript' ? PANEL_VIEWS.TRANSCRIPT
          : specimen === 'end-confirm' ? PANEL_VIEWS.END_CONFIRM
            : PANEL_VIEWS.ANSWER;

  const insights = detectInsights(BASE_TRANSCRIPT, { ageSeconds: 4, source: 'pricing deck v4' });

  const mode = typeof overrides.mode === 'string'
    ? modeById(overrides.mode)
    : (overrides.mode || (specimen === 'stealth'
      ? { id: 'code', label: 'Code', dot: 'green', stealth: true }
      : { id: 'sales', label: 'Sales', dot: 'green', stealth: false }));

  return {
    mock: true,
    specimen,
    surface: pillOnly ? 'pill' : 'panel',
    state,
    reason: 'mock',
    surfaces: visibleSurfaces(state),
    listening,
    visible: !hidden,
    captureHidden,
    hidden,
    pillExpanded: false,
    view,
    menuOpen: view === PANEL_VIEWS.MORE,
    endConfirm: view === PANEL_VIEWS.END_CONFIRM,
    session: {
      name: specimen === 'stealth' ? STEALTH.sessionName : SESSION_NAME,
      recording: listening,
      clock: SESSION_CLOCK,
    },
    participants: specimen === 'stealth' ? STEALTH.participants : PARTICIPANTS,
    mode,
    insight: INSIGHT,
    answer: ANSWER,
    question: '',
    transcript: { entries: TRANSCRIPT_ENTRIES, live: true },
    insights,
    stealth: STEALTH,
    elapsedSeconds: 724,
    provider: 'ollama',
  };
}

/** Every specimen the gallery can draw. */
const SPECIMENS = Object.freeze([
  { id: 'idle', group: 'pill', number: '01', label: 'Idle', note: 'mic off, no session' },
  { id: 'listening', group: 'pill', number: '02', label: 'Listening', note: 'timer is display only' },
  { id: 'capture-hidden', group: 'pill', number: '03', label: 'Hidden from capture', note: 'eye is a labeled switch' },
  { id: 'minimized', group: 'pill', number: '04', label: 'Minimized', note: 'dot carries status' },
  { id: 'answer', group: 'panel', number: '05', label: 'Answer surfaced', note: 'Copy is explicit, not “send”' },
  { id: 'why', group: 'panel', number: '06', label: 'Why expanded', note: 'action stays in place' },
  { id: 'more', group: 'panel', number: '07', label: 'More menu', note: 'opaque — no text bleed' },
  { id: 'stealth', group: 'panel', number: '08', label: 'Stealth answer', note: 'status is a badge, bolt matches system' },
  { id: 'transcript', group: 'panel', number: '09', label: 'Transcript', note: 'current speaker is labelled' },
  { id: 'end-confirm', group: 'panel', number: '10', label: 'End confirm', note: 'timer is safe to look at' },
]);

module.exports = {
  SESSION_NAME,
  SESSION_CLOCK,
  PARTICIPANTS,
  TRANSCRIPT_ENTRIES,
  INSIGHT,
  ANSWER,
  STEALTH,
  BASE_TRANSCRIPT,
  buildMockState,
  SPECIMENS,
  PILL_VARIANTS,
  PANEL_VIEWS,
};

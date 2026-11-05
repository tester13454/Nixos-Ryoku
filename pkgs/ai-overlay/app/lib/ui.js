'use strict';

/**
 * UI models.
 *
 * Every surface (pill, panel, gallery) renders from these pure models, so the
 * design states can be unit tested without a DOM and the renderer stays thin.
 */

const { formatDuration } = require('./format');
const { SELF } = require('./diarize');

/** The four pill specimens from the design sheet. */
const PILL_VARIANTS = Object.freeze({
  IDLE: 'idle',
  LISTENING: 'listening',
  CAPTURE_HIDDEN: 'capture-hidden',
  MINIMIZED: 'minimized',
});

/** The six panel specimens from the design sheet. */
const PANEL_VIEWS = Object.freeze({
  ANSWER: 'answer',
  WHY: 'why',
  MORE: 'more',
  STEALTH: 'stealth',
  TRANSCRIPT: 'transcript',
  END_CONFIRM: 'end-confirm',
  NOTES: 'notes',
  SETTINGS: 'settings',
  ACTION_ITEMS: 'action-items',
  HISTORY: 'history',
});

/**
 * Session modes. The chip in the panel header shows the current one; the
 * stealth mode is the "Code" session, which never takes focus.
 */
const MODES = Object.freeze([
  { id: 'sales', label: 'Sales', dot: 'green', stealth: false },
  { id: 'technical', label: 'Technical', dot: 'blue', stealth: false },
  { id: 'behavioral', label: 'Behavioral', dot: 'blue', stealth: false },
  { id: 'code', label: 'Code', dot: 'green', stealth: true },
]);

/** The mode with this id, falling back to the first one. */
function modeById(id) {
  const found = MODES.find((mode) => mode.id === id);
  return found || MODES[0];
}

/** The next mode in the list, wrapping around. */
function cycleMode(id) {
  const index = MODES.findIndex((mode) => mode.id === id);
  return MODES[(index + 1 + MODES.length) % MODES.length];
}

/**
 * Build the pill model.
 *
 * @param {object} input
 * @param {boolean} input.listening   a session is running
 * @param {boolean} input.captureHidden the overlay is excluded from screen capture
 * @param {boolean} input.hidden      the overlay itself is hidden (session runs)
 * @param {number}  input.elapsedSeconds
 */
function buildPillModel(input = {}) {
  const {
    listening = false,
    captureHidden = false,
    hidden = false,
    elapsedSeconds = 0,
  } = input;

  const timerText = formatDuration(elapsedSeconds);

  if (hidden) {
    return {
      variant: PILL_VARIANTS.MINIMIZED,
      grip: null,
      mark: null,
      mic: null,
      status: null,
      timer: { visible: true, text: timerText, tone: 'muted' },
      end: null,
      capture: { visible: true, labeled: true, on: captureHidden, label: 'hidden' },
      chevron: null,
      captions: {
        timer: listening ? 'listening' : 'idle',
        capture: captureHidden ? 'no capture' : 'capture on',
      },
    };
  }

  return {
    variant: listening
      ? (captureHidden ? PILL_VARIANTS.CAPTURE_HIDDEN : PILL_VARIANTS.LISTENING)
      : PILL_VARIANTS.IDLE,
    grip: { visible: true },
    mark: { visible: true },
    mic: { visible: true, active: listening },
    status: listening
      ? { visible: true, label: 'Live', tone: 'live' }
      : { visible: true, label: 'Off', tone: 'off' },
    timer: { visible: listening, text: timerText, tone: 'accent', interactive: false },
    end: { visible: listening },
    capture: captureHidden
      ? { visible: true, labeled: true, on: true, label: 'Hidden' }
      : { visible: true, labeled: false, on: false, label: 'Visible' },
    chevron: { visible: true },
    captions: null,
  };
}

/** The "⋯ 4 more" menu entries, in sheet order. */
function buildMenuItems() {
  return [
    { id: 'follow-ups', label: 'Follow-up questions', key: '1' },
    { id: 'fact-check', label: 'Fact check last claim', key: '2' },
    { id: 'who', label: 'Who am I talking to', key: '3' },
    { id: 'recap', label: 'Recap so far', key: '4' },
  ];
}

/**
 * Transcript rows for the transcript view.
 * The row of the speaker who talked last is the one that is highlighted.
 */
function buildTranscriptRows(entries = []) {
  const list = Array.isArray(entries) ? entries : [];
  const last = list.length ? list[list.length - 1] : null;
  return list.map((entry) => ({
    speaker: entry.label || entry.speaker || 'Unknown',
    text: entry.text || '',
    start: entry.start,
    end: entry.end,
    current: Boolean(last) && entry === last,
  }));
}

/** Copy for the end-session confirmation. */
function endConfirmCopy(elapsedSeconds = 0) {
  const duration = formatDuration(elapsedSeconds);
  return {
    title: 'End session?',
    body: `${duration} recorded. Notes and transcript are kept.`,
    confirm: 'End session',
    cancel: 'Cancel',
    duration,
  };
}

/**
 * Insight card model.
 *
 * @param {object} insight
 * @param {boolean} expanded whether the "Why" disclosure is open
 */
function buildInsightModel(insight = {}, expanded = false) {
  const sources = Number(insight.sources) || 0;
  return {
    kind: insight.kind || 'Insight',
    tag: insight.tag || '',
    title: insight.title || '',
    rationale: insight.rationale || '',
    sources,
    expanded: Boolean(expanded),
    whyLabel: sources > 0 ? `Why · ${sources} source${sources === 1 ? '' : 's'}` : 'Why',
    sourceLabel: sources > 0 ? `${sources} source${sources === 1 ? '' : 's'}` : 'no source',
  };
}

/** Participant tiles for the left column of the panel. */
function buildParticipantModel(participants = [], currentSpeaker = null) {
  const list = Array.isArray(participants) ? participants : [];
  return list.map((participant) => ({
    id: participant.id,
    name: participant.name || 'Unknown',
    role: participant.role || '',
    speaking: participant.speaker !== undefined
      ? participant.speaker === currentSpeaker
      : participant.id === 'you',
    self: participant.id === 'you' || participant.speaker === SELF,
  }));
}

/** Wall clock label used in the session header ("02:14 pm"). */
function formatClock(date = new Date()) {
  const value = date instanceof Date && !Number.isNaN(date.getTime()) ? date : new Date();
  let hours = value.getHours();
  const minutes = String(value.getMinutes()).padStart(2, '0');
  const suffix = hours >= 12 ? 'pm' : 'am';
  hours %= 12;
  if (hours === 0) hours = 12;
  return `${String(hours).padStart(2, '0')}:${minutes} ${suffix}`;
}

module.exports = {
  PILL_VARIANTS,
  PANEL_VIEWS,
  MODES,
  modeById,
  cycleMode,
  buildPillModel,
  buildMenuItems,
  buildTranscriptRows,
  endConfirmCopy,
  buildInsightModel,
  buildParticipantModel,
  formatClock,
};

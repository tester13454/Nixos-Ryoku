'use strict';

/**
 * Overlay surface states. Mirrors the design sheet's four specimens:
 *   idle            — no capture running, ask bar is the only live affordance
 *   listening       — system audio being transcribed, waveform animating
 *   stealth-answer  — the answer is only surfaced inside the pill (no panel)
 *   hidden          — every surface is off screen
 */
const STATES = Object.freeze({
  IDLE: 'idle',
  LISTENING: 'listening',
  STEALTH_ANSWER: 'stealth-answer',
  HIDDEN: 'hidden',
});

const STATE_LIST = Object.freeze(Object.values(STATES));

/**
 * Legal transitions. `hidden` is reachable from anywhere and always returns
 * to the state that was suspended before hiding, so unhiding restores context.
 */
const TRANSITIONS = Object.freeze({
  [STATES.IDLE]: [STATES.LISTENING, STATES.STEALTH_ANSWER, STATES.HIDDEN],
  [STATES.LISTENING]: [STATES.IDLE, STATES.STEALTH_ANSWER, STATES.HIDDEN],
  [STATES.STEALTH_ANSWER]: [STATES.IDLE, STATES.LISTENING, STATES.HIDDEN],
  [STATES.HIDDEN]: [STATES.IDLE, STATES.LISTENING, STATES.STEALTH_ANSWER],
});

class InvalidTransitionError extends Error {
  constructor(from, to) {
    super(`invalid state transition: ${from} -> ${to}`);
    this.name = 'InvalidTransitionError';
    this.from = from;
    this.to = to;
  }
}

function isState(value) {
  return STATE_LIST.includes(value);
}

/**
 * Pure transition helper. Throws on illegal transitions so that bugs in the
 * UI wiring surface loudly instead of silently corrupting the overlay.
 */
function transition(from, to) {
  if (!isState(from)) throw new TypeError(`unknown state: ${from}`);
  if (!isState(to)) throw new TypeError(`unknown state: ${to}`);
  if (!TRANSITIONS[from].includes(to)) throw new InvalidTransitionError(from, to);
  return to;
}

/**
 * Stateful store shared by every renderer surface. Listeners receive
 * (state, previousState, meta).
 */
class StateStore {
  constructor(initial = STATES.IDLE) {
    if (!isState(initial)) throw new TypeError(`unknown state: ${initial}`);
    this._state = initial;
    this._listeners = new Set();
  }

  get state() {
    return this._state;
  }

  subscribe(listener) {
    if (typeof listener !== 'function') throw new TypeError('listener must be a function');
    this._listeners.add(listener);
    listener(this._state, this._state, { initial: true });
    return () => this._listeners.delete(listener);
  }

  set(next, meta = {}) {
    const prev = this._state;
    if (!isState(next)) throw new TypeError(`unknown state: ${next}`);
    if (next === prev) return prev;
    const resolved = transition(prev, next);
    if (resolved === prev) return prev;
    this._state = resolved;
    for (const listener of this._listeners) listener(resolved, prev, meta);
    return resolved;
  }

  can(next) {
    return isState(next) && TRANSITIONS[this._state].includes(next);
  }
}

/**
 * Which surfaces are visible in a given state.
 * - the panel is visible in every state except `hidden`
 * - the pill is always visible: when hidden it collapses to the two-chip
 *   status indicator, because the session keeps running
 */
function visibleSurfaces(state) {
  const isHidden = state === STATES.HIDDEN;
  return {
    panel: !isHidden,
    pill: true,
    minimized: isHidden,
    panelBody: !isHidden,
    answerInPanel: !isHidden,
    answerInPill: false,
  };
}

module.exports = {
  STATES,
  STATE_LIST,
  TRANSITIONS,
  InvalidTransitionError,
  isState,
  transition,
  StateStore,
  visibleSurfaces,
};

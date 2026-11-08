'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');

const {
  STATES,
  StateStore,
  transition,
  visibleSurfaces,
  InvalidTransitionError,
} = require('../../app/lib/state');

test('surfaces: the panel is visible in every state except hidden', () => {
  assert.equal(visibleSurfaces(STATES.IDLE).panel, true);
  assert.equal(visibleSurfaces(STATES.LISTENING).panel, true);
  assert.equal(visibleSurfaces(STATES.STEALTH_ANSWER).panel, true);
  assert.equal(visibleSurfaces(STATES.HIDDEN).panel, false);
});

test('surfaces: the pill is always mounted, minimized when hidden', () => {
  for (const state of Object.values(STATES)) {
    assert.equal(visibleSurfaces(state).pill, true, `${state} should keep the pill`);
  }
  assert.equal(visibleSurfaces(STATES.HIDDEN).minimized, true);
  assert.equal(visibleSurfaces(STATES.LISTENING).minimized, false);
});

test('surfaces: stealth answers render in the panel, never in the pill', () => {
  const surfaces = visibleSurfaces(STATES.STEALTH_ANSWER);
  assert.equal(surfaces.answerInPanel, true);
  assert.equal(surfaces.answerInPill, false);
});

test('state: hidden returns to the state it suspended', () => {
  const store = new StateStore(STATES.LISTENING);
  store.set(STATES.HIDDEN);
  assert.equal(store.state, STATES.HIDDEN);
  store.set(STATES.LISTENING);
  assert.equal(store.state, STATES.LISTENING);
});

test('state: hidden is reachable from every state', () => {
  for (const state of Object.values(STATES)) {
    if (state === STATES.HIDDEN) continue;
    assert.equal(transition(state, STATES.HIDDEN), STATES.HIDDEN);
  }
});

test('state: an unknown state is rejected with context', () => {
  assert.throws(() => transition(STATES.IDLE, 'nope'), TypeError);
  assert.throws(() => transition(STATES.IDLE, STATES.IDLE), InvalidTransitionError);
});

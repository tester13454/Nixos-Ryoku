'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');

const mock = require('../../app/lib/mock');
const { STATES } = require('../../app/lib/state');
const { PILL_VARIANTS, PANEL_VIEWS } = require('../../app/lib/ui');

const PILL_IDS = ['idle', 'listening', 'capture-hidden', 'minimized'];
const PANEL_IDS = ['answer', 'why', 'more', 'stealth', 'transcript', 'end-confirm'];

test('mock: every specimen in the sheet is buildable', () => {
  for (const specimen of mock.SPECIMENS) {
    const payload = mock.buildMockState(specimen.id);
    assert.ok(payload, `${specimen.id} produced no payload`);
    assert.equal(payload.specimen, specimen.id);
    assert.equal(payload.mock, true);
  }
  assert.equal(mock.SPECIMENS.length, 10);
});

test('mock: pill specimens render the pill surface', () => {
  for (const id of PILL_IDS) {
    assert.equal(mock.buildMockState(id).surface, 'pill', `${id} should be a pill`);
  }
});

test('mock: panel specimens render the panel surface', () => {
  for (const id of PANEL_IDS) {
    assert.equal(mock.buildMockState(id).surface, 'panel', `${id} should be a panel`);
  }
});

test('mock: pill specimens cover the four pill variants', () => {
  const variants = PILL_IDS.map((id) => {
    const payload = mock.buildMockState(id);
    const { buildPillModel } = require('../../app/lib/ui');
    return buildPillModel({
      listening: payload.listening,
      captureHidden: payload.captureHidden,
      hidden: payload.hidden,
      elapsedSeconds: payload.elapsedSeconds,
    }).variant;
  });
  assert.deepEqual(variants, [
    PILL_VARIANTS.IDLE,
    PILL_VARIANTS.LISTENING,
    PILL_VARIANTS.CAPTURE_HIDDEN,
    PILL_VARIANTS.MINIMIZED,
  ]);
});

test('mock: the idle pill has no timer and no end button', () => {
  const payload = mock.buildMockState('idle');
  assert.equal(payload.listening, false);
  assert.equal(payload.elapsedSeconds, 724); // the sheet shows a timer only when live
  assert.equal(payload.captureHidden, false);
});

test('mock: the capture-hidden pill shows the labeled switch', () => {
  const payload = mock.buildMockState('capture-hidden');
  assert.equal(payload.captureHidden, true);
  assert.equal(payload.hidden, false);
  assert.equal(payload.listening, true);
});

test('mock: the minimized pill keeps the session running', () => {
  const payload = mock.buildMockState('minimized');
  assert.equal(payload.hidden, true);
  assert.equal(payload.listening, true);
  assert.equal(payload.surfaces.minimized, true);
});

test('mock: panel views map to the sheet specimens', () => {
  assert.equal(mock.buildMockState('answer').view, PANEL_VIEWS.ANSWER);
  assert.equal(mock.buildMockState('why').view, PANEL_VIEWS.WHY);
  assert.equal(mock.buildMockState('more').view, PANEL_VIEWS.MORE);
  assert.equal(mock.buildMockState('stealth').view, PANEL_VIEWS.STEALTH);
  assert.equal(mock.buildMockState('transcript').view, PANEL_VIEWS.TRANSCRIPT);
  assert.equal(mock.buildMockState('end-confirm').view, PANEL_VIEWS.END_CONFIRM);
});

test('mock: the more menu and the end confirm are open in their specimens', () => {
  assert.equal(mock.buildMockState('more').menuOpen, true);
  assert.equal(mock.buildMockState('answer').menuOpen, false);
  assert.equal(mock.buildMockState('end-confirm').endConfirm, true);
  assert.equal(mock.buildMockState('answer').endConfirm, false);
});

test('mock: the insight carries the sheet copy and one source', () => {
  const { insight } = mock.buildMockState('answer');
  assert.equal(insight.kind, 'Objection');
  assert.equal(insight.tag, 'rollout time');
  assert.match(insight.title, /14-day pilot/);
  assert.match(insight.rationale, /six weeks/);
  assert.equal(insight.sources, 1);
});

test('mock: the transcript is speaker labelled and ends with You', () => {
  const { transcript } = mock.buildMockState('transcript');
  assert.equal(transcript.entries.length, 4);
  assert.equal(transcript.entries[0].label, 'Priya Raman');
  assert.equal(transcript.entries[transcript.entries.length - 1].label, 'You');
});

test('mock: the stealth specimen is a coding session with code', () => {
  const payload = mock.buildMockState('stealth');
  assert.equal(payload.session.name, 'Screening · live coding');
  assert.equal(payload.mode.label, 'Code');
  assert.equal(payload.mode.stealth, true);
  assert.match(payload.stealth.code, /enumerate/);
});

test('mock: any mode can be forced onto a specimen', () => {
  const payload = mock.buildMockState('answer', { mode: 'technical' });
  assert.equal(payload.mode.id, 'technical');
  assert.equal(payload.mode.label, 'Technical');
  assert.equal(payload.mode.stealth, false);
});

test('mock: every payload has the shape the renderer reads', () => {
  for (const specimen of mock.SPECIMENS) {
    const payload = mock.buildMockState(specimen.id);
    for (const key of [
      'state', 'surfaces', 'listening', 'visible', 'captureHidden', 'hidden',
      'view', 'menuOpen', 'endConfirm', 'session', 'participants', 'mode',
      'insight', 'transcript', 'elapsedSeconds', 'provider',
    ]) {
      assert.ok(key in payload, `${specimen.id} missing ${key}`);
    }
    assert.ok(payload.session.name.length > 0);
    assert.ok(payload.session.clock.length > 0);
  }
});

test('mock: the listening specimens are the running ones', () => {
  assert.equal(mock.buildMockState('idle').state, STATES.IDLE);
  assert.equal(mock.buildMockState('listening').state, STATES.LISTENING);
  assert.equal(mock.buildMockState('minimized').state, STATES.HIDDEN);
});

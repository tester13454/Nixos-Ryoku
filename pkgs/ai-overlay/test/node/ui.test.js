'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');

const ui = require('../../app/lib/ui');

test('pill: idle shows the off chip, no timer and no end', () => {
  const model = ui.buildPillModel({ listening: false, captureHidden: false });
  assert.equal(model.variant, ui.PILL_VARIANTS.IDLE);
  assert.equal(model.mark.visible, true);
  assert.equal(model.mic.active, false);
  assert.equal(model.status.label, 'Off');
  assert.equal(model.timer.visible, false);
  assert.equal(model.end.visible, false);
  assert.equal(model.capture.labeled, false);
  assert.equal(model.chevron.visible, true);
});

test('pill: listening shows live, the timer and the end control', () => {
  const model = ui.buildPillModel({ listening: true, elapsedSeconds: 724 });
  assert.equal(model.variant, ui.PILL_VARIANTS.LISTENING);
  assert.equal(model.mic.active, true);
  assert.equal(model.status.label, 'Live');
  assert.equal(model.timer.visible, true);
  assert.equal(model.timer.text, '12:04');
  assert.equal(model.end.visible, true);
});

test('pill: the capture switch is labeled only when it is on', () => {
  const off = ui.buildPillModel({ listening: true, captureHidden: false });
  assert.equal(off.capture.labeled, false);
  assert.equal(off.capture.on, false);

  const on = ui.buildPillModel({ listening: true, captureHidden: true });
  assert.equal(on.variant, ui.PILL_VARIANTS.CAPTURE_HIDDEN);
  assert.equal(on.capture.labeled, true);
  assert.equal(on.capture.label, 'Hidden');
  assert.equal(on.capture.on, true);
});

test('pill: minimized keeps a timer and the capture state, nothing else', () => {
  const model = ui.buildPillModel({
    hidden: true,
    listening: true,
    captureHidden: true,
    elapsedSeconds: 724,
  });
  assert.equal(model.variant, ui.PILL_VARIANTS.MINIMIZED);
  assert.equal(model.mic, null);
  assert.equal(model.status, null);
  assert.equal(model.end, null);
  assert.equal(model.chevron, null);
  assert.equal(model.timer.text, '12:04');
  assert.equal(model.capture.label, 'hidden');
  assert.equal(model.captions.timer, 'listening');
  assert.equal(model.captions.capture, 'no capture');
});

test('pill: minimized captions tell the truth when capture is on', () => {
  const model = ui.buildPillModel({ hidden: true, listening: true, captureHidden: false });
  assert.equal(model.captions.capture, 'capture on');
});

test('pill: the timer is display only, the End chip is the one that acts', () => {
  const model = ui.buildPillModel({ listening: true });
  assert.equal(model.timer.interactive, false);
  assert.equal(model.end.visible, true);
});

test('pill: the timer is mm:ss and rolls into hours', () => {
  assert.equal(ui.buildPillModel({ listening: true, elapsedSeconds: 65 }).timer.text, '01:05');
  assert.equal(ui.buildPillModel({ listening: true, elapsedSeconds: 3725 }).timer.text, '1:02:05');
});

test('menu: the four actions match the sheet, in order, with number keys', () => {
  const items = ui.buildMenuItems();
  assert.deepEqual(items.map((item) => item.label), [
    'Follow-up questions',
    'Fact check last claim',
    'Who am I talking to',
    'Recap so far',
  ]);
  assert.deepEqual(items.map((item) => item.key), ['1', '2', '3', '4']);
});

test('transcript rows: only the last row is current', () => {
  const entries = [
    { label: 'Priya', text: 'One.' },
    { label: 'You', text: 'Two.' },
  ];
  const rows = ui.buildTranscriptRows(entries);
  assert.equal(rows[0].current, false);
  assert.equal(rows[1].current, true);
  assert.equal(rows[1].speaker, 'You');
  assert.deepEqual(ui.buildTranscriptRows([]), []);
});

test('end confirm: the copy carries the recorded duration', () => {
  const copy = ui.endConfirmCopy(724);
  assert.equal(copy.title, 'End session?');
  assert.equal(copy.body, '12:04 recorded. Notes and transcript are kept.');
  assert.equal(copy.confirm, 'End session');
  assert.equal(copy.cancel, 'Cancel');
});

test('insight: the why label pluralizes sources', () => {
  assert.equal(ui.buildInsightModel({ sources: 1 }).whyLabel, 'Why · 1 source');
  assert.equal(ui.buildInsightModel({ sources: 3 }).whyLabel, 'Why · 3 sources');
  assert.equal(ui.buildInsightModel({ sources: 0 }).whyLabel, 'Why');
});

test('insight: expansion is explicit, not inferred from content', () => {
  const insight = { kind: 'Objection', tag: 'rollout time', title: 'T', rationale: 'R', sources: 1 };
  assert.equal(ui.buildInsightModel(insight, false).expanded, false);
  assert.equal(ui.buildInsightModel(insight, true).expanded, true);
});

test('participants: the self tile is marked and speaking follows the transcript', () => {
  const model = ui.buildParticipantModel(
    [
      { id: 'p1', name: 'Priya Raman', role: 'VP Ops', speaker: 0 },
      { id: 'you', name: 'You', speaker: 'self' },
    ],
    'self',
  );
  assert.equal(model[0].speaking, false);
  assert.equal(model[1].speaking, true);
  assert.equal(model[1].self, true);
  assert.equal(model[0].self, false);
});

test('clock: the session header is 12-hour with a suffix', () => {
  assert.equal(ui.formatClock(new Date(2026, 9, 28, 14, 14)), '02:14 pm');
  assert.equal(ui.formatClock(new Date(2026, 9, 28, 0, 5)), '12:05 am');
  assert.equal(ui.formatClock(new Date(2026, 9, 28, 12, 0)), '12:00 pm');
});

test('modes: the sheet modes are sales, technical, behavioral and code', () => {
  assert.deepEqual(ui.MODES.map((mode) => mode.id), [
    'sales', 'technical', 'behavioral', 'code',
  ]);
  assert.equal(ui.modeById('code').stealth, true);
  assert.equal(ui.modeById('sales').stealth, false);
  assert.equal(ui.modeById('nope').id, 'sales');
});

test('modes: cycling moves through the list and wraps around', () => {
  assert.equal(ui.cycleMode('sales').id, 'technical');
  assert.equal(ui.cycleMode('code').id, 'sales');
});

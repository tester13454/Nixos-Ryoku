'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const ctx = require('../../app/lib/context');

test('context: addTranscript stores entries and bounds them', () => {
  const c = ctx.createContext({ config: { maxTranscriptEntries: 3 } });
  c.addTranscript([
    { speaker: 0, label: 'A', text: 'one', start: 0, end: 1 },
    { speaker: 0, label: 'A', text: 'two', start: 1, end: 2 },
    { speaker: 0, label: 'A', text: 'three', start: 2, end: 3 },
    { speaker: 0, label: 'A', text: 'four', start: 3, end: 4 },
  ]);
  assert.equal(c.transcript.length, 3);
  assert.equal(c.transcript[0].text, 'two');
  assert.ok(c.summary.includes('one'));
  assert.equal(c.bounded(), true);
});

test('context: skips empty text entries', () => {
  const c = ctx.createContext();
  c.addTranscript([{ label: 'A', text: '   ' }]);
  assert.equal(c.transcript.length, 0);
});

test('context: observations bounded', () => {
  const c = ctx.createContext({ config: { screenObservations: 2 } });
  c.addObservation({ text: 'screen1' });
  c.addObservation({ text: 'screen2' });
  c.addObservation({ text: 'screen3' });
  assert.equal(c.observations.length, 2);
  assert.equal(c.observations[1].text, 'screen3');
});

test('context: recentTranscriptText uses tail window', () => {
  const c = ctx.createContext();
  c.addTranscript([{ label: 'A', text: 'hello world foo bar' }]);
  assert.ok(c.recentTranscriptText().includes('hello'));
});

test('context: hasPending and markInference', () => {
  const c = ctx.createContext();
  assert.equal(c.hasPending(), false);
  c.addTranscript([{ label: 'A', text: 'hi' }]);
  assert.equal(c.hasPending(), true);
  c.markInference();
  assert.equal(c.hasPending(), false);
});

test('context: source defaults to said', () => {
  const c = ctx.createContext();
  c.addTranscript([{ label: 'A', text: 'hi' }]);
  assert.equal(c.transcript[0].source, 'said');
  const o = ctx.makeObservation({ text: 'x' });
  assert.equal(o.source, 'seen');
});

test('context: reset clears state', () => {
  const c = ctx.createContext();
  c.addTranscript([{ label: 'A', text: 'hi' }]);
  c.reset();
  assert.equal(c.transcript.length, 0);
  assert.equal(c.summary, '');
});

test('context: correctTranscript updates entry by id', () => {
  const c = ctx.createContext();
  c.addTranscript([{ id: 'a1', label: 'A', text: 'helo' }]);
  assert.equal(c.correctTranscript({ id: 'a1', text: 'hello' }), true);
  assert.equal(c.transcript[0].text, 'hello');
  assert.equal(c.transcript[0].corrected, true);
});

test('context: correctTranscript returns false when no match', () => {
  const c = ctx.createContext();
  assert.equal(c.correctTranscript({ id: 'nope', text: 'x' }), false);
});

test('context: on() receives transcript events', () => {
  const c = ctx.createContext();
  const events = [];
  c.on('transcript', (e) => events.push(e));
  c.addTranscript([{ label: 'A', text: 'hi' }]);
  assert.equal(events.length, 1);
  assert.equal(events[0].added, 1);
});

test('context: significant screen change updates summary', () => {
  const c = ctx.createContext();
  c.addObservation({ text: 'a'.repeat(80) });
  const s1 = c.summary;
  c.addObservation({ text: 'b'.repeat(80) });
  assert.notEqual(c.summary, s1);
  assert.ok(c.summary.includes('[screen]'));
});

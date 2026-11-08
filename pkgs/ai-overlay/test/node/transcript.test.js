'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');

const transcript = require('../../app/lib/transcript');

test('mergeChunk joins fresh chunks with a single space', () => {
  assert.equal(transcript.mergeChunk('hello there', 'general kenobi'), 'hello there general kenobi');
});

test('mergeChunk handles empty inputs', () => {
  assert.equal(transcript.mergeChunk('', 'first'), 'first');
  assert.equal(transcript.mergeChunk('existing', ''), 'existing');
  assert.equal(transcript.mergeChunk('', ''), '');
  assert.equal(transcript.mergeChunk(null, null), '');
});

test('mergeChunk removes overlap repeated across chunk boundaries', () => {
  const merged = transcript.mergeChunk('we should talk about the pricing deck', 'pricing deck for northwind');
  assert.equal(merged, 'we should talk about the pricing deck for northwind');
});

test('mergeChunk does not duplicate when the overlap is partial', () => {
  const merged = transcript.mergeChunk('alpha beta gamma delta', 'gamma delta epsilon');
  assert.equal(merged, 'alpha beta gamma delta epsilon');
});

test('wordCount counts whitespace separated tokens', () => {
  assert.equal(transcript.wordCount('one two three'), 3);
  assert.equal(transcript.wordCount('  spaced   out  '), 2);
  assert.equal(transcript.wordCount(''), 0);
  assert.equal(transcript.wordCount(null), 0);
});

test('isQuestionForMe detects explicit questions', () => {
  assert.ok(transcript.isQuestionForMe('Could you explain the pricing?'));
  assert.ok(transcript.isQuestionForMe('what do you think about this'));
  assert.ok(transcript.isQuestionForMe('How would you scale this?'));
  assert.ok(!transcript.isQuestionForMe('we deployed it last quarter'));
  assert.ok(!transcript.isQuestionForMe(''));
});

test('isObjection detects buyer concerns', () => {
  assert.ok(transcript.isObjection('I am worried about the rollout timeline'));
  assert.ok(transcript.isObjection('that seems too expensive for our budget'));
  assert.ok(transcript.isObjection('we are switching platforms next year'));
  assert.ok(!transcript.isObjection('the pilot worked great'));
});

test('tailWindow keeps the most recent words and marks truncation', () => {
  const text = Array.from({ length: 50 }, (_, i) => `w${i}`).join(' ');
  const windowed = transcript.tailWindow(text, 10);
  assert.ok(windowed.startsWith('...'));
  assert.equal(windowed.split(' ').length, 11);
  assert.ok(windowed.endsWith('w49'));
});

test('tailWindow leaves short text untouched', () => {
  assert.equal(transcript.tailWindow('short text', 10), 'short text');
  assert.equal(transcript.tailWindow('', 10), '');
});

test('normalize collapses whitespace and lowercases', () => {
  assert.equal(transcript.normalize('  Hello   WORLD \n'), 'hello world');
});

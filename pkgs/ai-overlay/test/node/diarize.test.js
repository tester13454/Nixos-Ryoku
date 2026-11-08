'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');

const d = require('../../app/lib/diarize');

const WORDS = [
  { text: 'Six', start: 0.2, end: 0.5 },
  { text: 'weeks', start: 0.5, end: 0.9 },
  { text: 'is', start: 0.9, end: 1.0 },
  { text: 'long.', start: 1.0, end: 1.4 },
];

const TURNS = [
  { speaker: 0, start: 0.0, end: 1.5 },
  { speaker: 1, start: 1.5, end: 4.0 },
];

test('diarize: overlap is the intersection of two ranges', () => {
  assert.equal(d.overlapSeconds(0, 2, 1, 3), 1);
  assert.equal(d.overlapSeconds(0, 1, 2, 3), 0);
  assert.equal(d.overlapSeconds(0, 1, 0, 1), 1);
});

test('diarize: a word joins the turn it overlaps the most', () => {
  const assigned = d.assignWords(WORDS, TURNS);
  assert.deepEqual(assigned.map((w) => w.speaker), [0, 0, 0, 0]);
});

test('diarize: a word with no overlapping turn keeps a null speaker', () => {
  const assigned = d.assignWords([{ text: 'hmm', start: 9, end: 9.2 }], TURNS);
  assert.equal(assigned[0].speaker, null);
  assert.equal(assigned[0].overlap, 0);
});

test('diarize: words are grouped into one entry per speaker run', () => {
  const assigned = d.assignWords(
    [...WORDS, { text: 'Understood.', start: 2.0, end: 2.4 }],
    TURNS,
  );
  const entries = d.groupWords(assigned);
  assert.equal(entries.length, 2);
  assert.equal(entries[0].speaker, 0);
  assert.equal(entries[0].text, 'Six weeks is long.');
  assert.equal(entries[1].speaker, 1);
  assert.equal(entries[1].start, 2.0);
});

test('diarize: joining words does not leave a space before punctuation', () => {
  assert.equal(d.joinWords(['Hello', ',', 'world', '!']), 'Hello, world!');
  assert.equal(d.joinWords(['a', 'b']), 'a b');
});

test('diarize: speaker labels name the self channel and number the rest', () => {
  assert.equal(d.speakerLabel(d.SELF), 'You');
  assert.equal(d.speakerLabel(0), 'Speaker 1');
  assert.equal(d.speakerLabel(2), 'Speaker 3');
  assert.equal(d.speakerLabel(0, { 0: 'Priya Raman' }), 'Priya Raman');
  assert.equal(d.speakerLabel(null), 'Unknown');
  assert.equal(d.speakerLabel('call'), 'Call');
});

test('diarize: the merge labels the call channel by speaker and the mic as You', () => {
  const { entries, text } = d.mergeTranscript({
    words: WORDS,
    turns: TURNS,
    micWords: [{ text: 'Understood.', start: 1.6, end: 2.2 }],
    names: { 0: 'Priya Raman' },
  });

  assert.equal(entries.length, 2);
  assert.equal(entries[0].label, 'Priya Raman');
  assert.equal(entries[0].channel, 'call');
  assert.equal(entries[1].label, 'You');
  assert.equal(entries[1].channel, 'mic');
  assert.equal(text, 'Priya Raman: Six weeks is long. You: Understood.');
});

test('diarize: entries are ordered by time across both channels', () => {
  const { entries } = d.mergeTranscript({
    words: [{ text: 'late', start: 3, end: 3.4 }],
    turns: [{ speaker: 0, start: 0, end: 4 }],
    micWords: [{ text: 'early', start: 0.4, end: 0.8 }],
  });
  assert.deepEqual(entries.map((e) => e.text), ['early', 'late']);
});

test('diarize: mic-only audio becomes a You entry without diarization', () => {
  const { entries } = d.mergeTranscript({ micWords: [{ text: 'Hello.', start: 0, end: 0.5 }] });
  assert.equal(entries.length, 1);
  assert.equal(entries[0].label, 'You');
  assert.equal(entries[0].speaker, d.SELF);
});

test('diarize: empty words never produce empty entries', () => {
  const { entries, text } = d.mergeTranscript({ words: [], turns: [], micWords: [] });
  assert.deepEqual(entries, []);
  assert.equal(text, '');
});

test('diarize: currentSpeaker is the last entry, speakerList keeps first-seen order', () => {
  const { entries } = d.mergeTranscript({
    words: [
      { text: 'a', start: 0, end: 0.2 },
      { text: 'b', start: 1, end: 1.2 },
      { text: 'c', start: 2, end: 2.2 },
    ],
    turns: [
      { speaker: 1, start: 0, end: 0.5 },
      { speaker: 0, start: 0.5, end: 1.5 },
      { speaker: 1, start: 1.5, end: 3 },
    ],
  });
  assert.equal(d.currentSpeaker(entries), 1);
  assert.deepEqual(d.speakerList(entries), [1, 0]);
  assert.equal(d.currentSpeaker([]), null);
});

test('diarize: unknown speakers are still labelled, never dropped', () => {
  const { entries } = d.mergeTranscript({
    words: [{ text: 'who said this', start: 0, end: 1 }],
    turns: [],
  });
  assert.equal(entries.length, 1);
  assert.equal(entries[0].label, 'Unknown');
  assert.equal(entries[0].text, 'who said this');
});

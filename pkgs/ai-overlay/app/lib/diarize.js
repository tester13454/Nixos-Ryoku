'use strict';

/**
 * Diarization merge.
 *
 * Two models run side by side inside the engine sidecar:
 *   * Voz — speech to text, with a start and an end on every word
 *   * Who — speaker diarization, one turn per stretch of one speaker
 *
 * This module is the pure part of the pipeline: it turns the two streams into
 * speaker labelled transcript entries. It is unit tested on its own so the
 * merge rules can be reasoned about without loading a 350 MB model.
 */

const SELF = 'self';

/** Seconds of overlap between two time ranges (0 when they do not touch). */
function overlapSeconds(aStart, aEnd, bStart, bEnd) {
  return Math.max(0, Math.min(aEnd, bEnd) - Math.max(aStart, bStart));
}

/**
 * Attach every word to the diarization turn it overlaps the most.
 * Words with no overlap keep `speaker: null` rather than being dropped.
 */
function assignWords(words, turns) {
  const wordList = Array.isArray(words) ? words : [];
  const turnList = Array.isArray(turns) ? turns : [];
  return wordList.map((word) => {
    const start = Number(word && word.start) || 0;
    const end = Number(word && word.end !== undefined ? word.end : word.start) || start;
    let speaker = null;
    let bestOverlap = 0;
    for (const turn of turnList) {
      if (!turn) continue;
      const overlap = overlapSeconds(
        start,
        end,
        Number(turn.start) || 0,
        Number(turn.end !== undefined ? turn.end : turn.start) || 0,
      );
      if (overlap > bestOverlap) {
        bestOverlap = overlap;
        speaker = turn.speaker === undefined ? null : turn.speaker;
      }
    }
    return {
      text: String((word && word.text) || ''),
      start,
      end,
      speaker,
      overlap: bestOverlap,
    };
  });
}

/** Join words into a readable line without gluing punctuation to the word. */
function joinWords(words) {
  return words
    .join(' ')
    .replace(/\s+([,.!?;:])/g, '$1')
    .replace(/\s{2,}/g, ' ')
    .trim();
}

/**
 * Group consecutive words that share a speaker into one entry.
 * Consecutive entries with the same speaker are merged as well, because
 * diarization often splits one sentence into several short turns.
 */
function groupWords(assigned) {
  const list = Array.isArray(assigned) ? assigned : [];
  const entries = [];
  let current = null;
  for (const word of list) {
    if (!current || current.speaker !== word.speaker) {
      current = { speaker: word.speaker, start: word.start, end: word.end, words: [word.text] };
      entries.push(current);
      continue;
    }
    current.end = Math.max(current.end, word.end);
    current.words.push(word.text);
  }
  return entries.map((entry) => ({
    speaker: entry.speaker,
    start: entry.start,
    end: entry.end,
    text: joinWords(entry.words),
  }));
}

/** Display name for a speaker id. `self` is always the local user. */
function speakerLabel(speaker, names = {}, selfLabel = 'You') {
  if (speaker === SELF) return selfLabel;
  if (speaker === null || speaker === undefined) return 'Unknown';
  if (names[speaker] !== undefined) return names[speaker];
  if (typeof speaker === 'number') return `Speaker ${speaker + 1}`;
  const text = String(speaker);
  return text.charAt(0).toUpperCase() + text.slice(1);
}

/**
 * Merge the diarized call audio with the local microphone channel.
 *
 * The call channel (system audio) is diarized by Who, so its words get a
 * speaker number. The microphone channel is the local user, so it becomes
 * "You" without any diarization at all — which is both cheaper and exact.
 */
function mergeTranscript(options = {}) {
  const {
    words = [],
    turns = [],
    micWords = [],
    names = {},
    selfLabel = 'You',
  } = options;

  const remote = groupWords(assignWords(words, turns)).map((entry) => ({
    ...entry,
    channel: 'call',
  }));
  const local = groupWords(
    micWords.map((word) => ({
      text: String((word && word.text) || ''),
      start: Number(word && word.start) || 0,
      end: Number(word && word.end !== undefined ? word.end : word.start) || 0,
      speaker: SELF,
    })),
  ).map((entry) => ({ ...entry, channel: 'mic' }));

  const entries = [...remote, ...local]
    .filter((entry) => entry.text.length > 0)
    .sort((a, b) => (a.start === b.start ? a.channel === b.channel ? 0 : (a.channel === 'mic' ? 1 : -1) : a.start - b.start))
    .map((entry) => ({ ...entry, label: speakerLabel(entry.speaker, names, selfLabel) }));

  return {
    entries,
    text: entries.map((entry) => `${entry.label}: ${entry.text}`).join(' '),
  };
}

/** The speaker of the most recent entry, used for the "speaking" badge. */
function currentSpeaker(entries) {
  const list = Array.isArray(entries) ? entries : [];
  if (list.length === 0) return null;
  return list[list.length - 1].speaker;
}

/** Distinct speakers in order of first appearance. */
function speakerList(entries) {
  const list = Array.isArray(entries) ? entries : [];
  const seen = [];
  for (const entry of list) {
    if (entry.speaker !== null && !seen.includes(entry.speaker)) seen.push(entry.speaker);
  }
  return seen;
}

module.exports = {
  SELF,
  overlapSeconds,
  assignWords,
  groupWords,
  joinWords,
  speakerLabel,
  mergeTranscript,
  currentSpeaker,
  speakerList,
};

'use strict';

/**
 * Transcript utilities: chunk merging, word counting, and the "is this a
 * question directed at me" heuristics that drive auto-answer suggestions.
 */

const QUESTION_MARKERS = [
  'what do you think',
  'how would you',
  'why did you',
  'can you explain',
  'could you explain',
  'tell me about',
  'walk me through',
  'give me an example',
  'have you considered',
  'what if',
  'do you agree',
  'how do you',
  'what are your thoughts',
];

const OBJECTION_MARKERS = [
  'too expensive',
  'too costly',
  'budget',
  'not sure',
  'concern',
  'worried',
  'rollout',
  'roll out',
  'timeline',
  'switching',
  'competitor',
  'alternative',
  'discount',
  'roi',
  'lead time',
];

function normalize(text) {
  return String(text || '')
    .replace(/\s+/g, ' ')
    .trim()
    .toLowerCase();
}

/**
 * Merge a freshly transcribed chunk into the running transcript.
 * Overlap is de-duplicated so the same phrase repeated across chunk
 * boundaries is not counted twice: the longest suffix of the existing text
 * that is also a prefix of the new chunk is removed from the new chunk.
 */
function mergeChunk(existing, chunk, overlapWords = 6) {
  const prev = String(existing || '').trim();
  const next = String(chunk || '').trim();
  if (!next) return prev;
  if (!prev) return next;

  const prevWords = prev.split(' ');
  const nextWords = next.split(' ');
  const maxOverlap = Math.min(overlapWords, prevWords.length, nextWords.length);

  for (let size = maxOverlap; size > 0; size -= 1) {
    const tail = prevWords.slice(prevWords.length - size).join(' ');
    if (nextWords.slice(0, size).join(' ') === tail) {
      return `${prev} ${nextWords.slice(size).join(' ')}`.trim();
    }
  }
  return `${prev} ${next}`.trim();
}

function wordCount(text) {
  const trimmed = String(text || '').trim();
  if (!trimmed) return 0;
  return trimmed.split(/\s+/).length;
}

/** True when the utterance looks like a question aimed at the candidate. */
function isQuestionForMe(text) {
  const t = normalize(text);
  if (!t) return false;
  if (t.includes('?')) return true;
  return QUESTION_MARKERS.some((marker) => t.includes(marker));
}

/** True when the utterance sounds like a buyer raising a concern. */
function isObjection(text) {
  const t = normalize(text);
  if (!t) return false;
  return OBJECTION_MARKERS.some((marker) => t.includes(marker));
}

/**
 * Split a long transcript into the tail used for prompting.
 * Keeps the most recent `maxWords` words, prefixed with an ellipsis when
 * content was dropped.
 */
function tailWindow(text, maxWords = 400) {
  const words = String(text || '').trim().split(/\s+/).filter(Boolean);
  if (words.length <= maxWords) return words.join(' ');
  return `... ${words.slice(words.length - maxWords).join(' ')}`;
}

module.exports = {
  QUESTION_MARKERS,
  OBJECTION_MARKERS,
  normalize,
  mergeChunk,
  wordCount,
  isQuestionForMe,
  isObjection,
  tailWindow,
};

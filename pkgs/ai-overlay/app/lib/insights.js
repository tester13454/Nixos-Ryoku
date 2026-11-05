'use strict';

/**
 * Live insight detection.
 *
 * The overlay's "LIVE INSIGHTS" column turns a running transcript into
 * short, actionable cards: what to say next, follow-ups, objections, recap.
 * Heuristics are deterministic and unit-tested; an LLM can be plugged in
 * later through the same card shape.
 */

const { normalize, isObjection, isQuestionForMe } = require('./transcript');
const { truncate } = require('./format');

const INSIGHT_KINDS = Object.freeze({
  SUGGESTION: 'suggestion',
  FOLLOW_UP: 'follow-up',
  OBJECTION: 'objection',
  RECAP: 'recap',
  FACT_CHECK: 'fact-check',
});

const FOLLOW_UP_TEMPLATES = [
  'Ask about their rollout timeline',
  'Clarify the decision criteria',
  'Offer a concrete next step',
  'Confirm the budget owner',
  'Ask what success looks like for them',
];

function makeCard({ kind, title, body, source = null, ageSeconds = 0, hotkey = null }) {
  return {
    kind,
    title,
    body,
    source,
    ageSeconds,
    hotkey,
    id: `${kind}:${title}:${body.slice(0, 24)}`,
  };
}

/**
 * Detect actionable cards in a transcript window.
 * @param {string} transcript
 * @param {object} opts
 * @param {number} opts.ageSeconds seconds since the trigger phrase
 * @param {string} opts.source grounding label, e.g. "pricing deck v4"
 * @returns {Array<object>} cards, newest first
 */
function detectInsights(transcript, opts = {}) {
  const { ageSeconds = 4, source = null } = opts;
  const text = String(transcript || '').trim();
  if (!text) return [];

  const cards = [];
  const sentences = text
    .split(/(?<=[.!?])\s+/)
    .map((s) => s.trim())
    .filter(Boolean);

  for (const sentence of sentences) {
    if (isObjection(sentence)) {
      cards.push(makeCard({
        kind: INSIGHT_KINDS.OBJECTION,
        title: 'Objection detected',
        body: sentence,
        source,
        ageSeconds,
      }));
    } else if (isQuestionForMe(sentence)) {
      cards.push(makeCard({
        kind: INSIGHT_KINDS.SUGGESTION,
        title: 'Question directed at you',
        body: sentence,
        source,
        ageSeconds,
        hotkey: '⌘0',
      }));
    }
  }

  if (cards.length === 0 && sentences.length) {
    const last = sentences[sentences.length - 1];
    cards.push(makeCard({
      kind: INSIGHT_KINDS.SUGGESTION,
      title: 'Suggested reply',
      body: `Respond to: ${last}`,
      source,
      ageSeconds,
      hotkey: '⌘0',
    }));
  }

  if (sentences.length >= 3) {
    cards.push(makeCard({
      kind: INSIGHT_KINDS.RECAP,
      title: 'Recap so far',
      body: `${sentences.length} statements captured — ask for a summary or export it.`,
      source,
      ageSeconds,
    }));
  }

  cards.push(makeCard({
    kind: INSIGHT_KINDS.FOLLOW_UP,
    title: 'Follow-up questions',
    body: FOLLOW_UP_TEMPLATES.join(' · '),
    source,
    ageSeconds,
  }));

  return cards;
}

/**
 * The quick-action chips shown above the insight list.
 */
function quickActions() {
  return [
    { id: 'say-next', label: 'What should I say next?', tab: true, hotkey: '⌘0' },
    { id: 'follow-ups', label: 'Follow-up questions', tab: false },
    { id: 'fact-check', label: 'Fact check', tab: false },
    { id: 'who', label: 'Who am I talking to', tab: false },
    { id: 'recap', label: 'Recap', tab: false },
  ];
}

/**
 * Highlight spans inside an insight body that should be visually accented
 * (numbers, durations, account names). Returns [{text, accent}].
 */
function accentSpans(body) {
  const pattern = /(\b\d+[\w%+-]*\b|\b[a-z]+-day\b|\b[A-Z][a-zA-Z]*(?:-[a-zA-Z]+)+\b)/g;
  const out = [];
  const text = String(body || '');
  let last = 0;
  let match;
  while ((match = pattern.exec(text)) !== null) {
    if (match.index > last) out.push({ text: text.slice(last, match.index), accent: false });
    out.push({ text: match[0], accent: true });
    last = match.index + match[0].length;
  }
  if (last < text.length) out.push({ text: text.slice(last), accent: false });
  return out;
}

/**
 * Turn the heuristic cards into the single card the panel shows.
 * The LLM path (parseInsightResponse) supersedes this when it is available.
 */
function heuristicInsight(cards = []) {
  const list = Array.isArray(cards) ? cards : [];
  const objection = list.find((card) => card.kind === INSIGHT_KINDS.OBJECTION);
  const card = objection || list.find((c) => c.kind === INSIGHT_KINDS.SUGGESTION) || list[0];
  if (!card) return null;
  return {
    kind: objection ? 'Objection' : 'Insight',
    tag: tagFrom(card.body),
    title: truncate(card.body, 92),
    rationale: card.body,
    sources: card.source ? 1 : 0,
  };
}

/** A short label for the insight header, taken from the transcript text. */
function tagFrom(text) {
  const value = String(text || '');
  const duration = value.match(/\b(\d+[\s-]*(?:day|week|month|quarter|year)s?)\b/i);
  if (duration) return duration[1].toLowerCase();
  if (/\b(budget|pricing|cost|price)\b/i.test(value)) return 'pricing';
  if (/\b(security|compliance|soc ?2|gdpr)\b/i.test(value)) return 'security';
  if (/\b(rollout|timeline|deadline|weeks?)\b/i.test(value)) return 'rollout time';
  return 'signal';
}

/**
 * Parse the JSON insight card returned by the LLM.
 * Tolerates code fences and surrounding prose; returns null on anything else.
 */
function parseInsightResponse(text) {
  const raw = String(text || '').trim();
  if (!raw) return null;
  const start = raw.indexOf('{');
  const end = raw.lastIndexOf('}');
  if (start < 0 || end <= start) return null;
  let parsed;
  try {
    parsed = JSON.parse(raw.slice(start, end + 1));
  } catch {
    return null;
  }
  if (!parsed || typeof parsed !== 'object') return null;
  const title = typeof parsed.title === 'string' ? parsed.title.trim() : '';
  if (!title) return null;
  const sources = Number(parsed.sources);
  return {
    kind: typeof parsed.kind === 'string' && parsed.kind.trim() ? parsed.kind.trim() : 'Insight',
    tag: typeof parsed.tag === 'string' ? parsed.tag.trim() : '',
    title,
    rationale: typeof parsed.rationale === 'string' ? parsed.rationale.trim() : '',
    sources: Number.isFinite(sources) && sources >= 0 ? Math.floor(sources) : 0,
  };
}


/**
 * Heuristic action-item extraction from transcript text.
 * Returns [{ owner, action, due }] (due may be null).
 */
function extractActionItems(text = '') {
  const items = [];
  const t = String(text || '');
  // "X will do Y", "X to do Y", "action: Y"
  const patterns = [
    /(?:^|[.!?]\s+)([A-Z][a-z]+(?:\s+[A-Z][a-z]+)?)\s+(?:will|to|should|needs to|has to)\s+([^.!?]{5,80})/g,
    /action item[:\s]+([^.!?]{5,80})/gi,
  ];
  const seen = new Set();
  for (const re of patterns) {
    let m;
    while ((m = re.exec(t)) !== null) {
      const owner = (m[1] && m[1].length < 40 && /[A-Z]/.test(m[1][0])) ? m[1].trim() : 'Unassigned';
      const action = (m[2] || m[1]).trim();
      const key = `${owner}|${action}`;
      if (seen.has(key)) continue;
      seen.add(key);
      items.push({ owner, action, due: null });
      if (items.length >= 8) break;
    }
  }
  return items;
}

/**
 * Parse an LLM JSON response into action items. Tolerates markdown fences.
 */
function parseActionItemsResponse(raw = '') {
  const text = String(raw || '').trim();
  const fenced = text.match(/```(?:json)?\s*([\s\S]*?)```/i);
  const candidate = fenced ? fenced[1] : text;
  try {
    const parsed = JSON.parse(candidate);
    const list = Array.isArray(parsed) ? parsed : (parsed && Array.isArray(parsed.items) ? parsed.items : []);
    return list.map((it) => ({
      owner: String((it && it.owner) || 'Unassigned').trim(),
      action: String((it && (it.action || it.task || it.description)) || '').trim(),
      due: (it && it.due) ? String(it.due).trim() : null,
    })).filter((it) => it.action.length > 0);
  } catch {
    return [];
  }
}

/**
 * Lightweight tone detection.
 */
function detectTone(text = '') {
  const t = String(text || '').toLowerCase();
  const neg = ['concern', 'worried', 'risk', 'problem', 'issue', 'blocker', 'delay', 'no ', "can't", 'difficult'];
  const pos = ['great', 'good', 'agree', 'excited', 'love', 'perfect', 'yes', 'absolutely', 'thanks'];
  let n = 0, p = 0;
  for (const w of neg) if (t.includes(w)) n += 1;
  for (const w of pos) if (t.includes(w)) p += 1;
  if (n > p + 1) return 'concerned';
  if (p > n + 1) return 'positive';
  return 'neutral';
}

module.exports = {
  INSIGHT_KINDS,
  FOLLOW_UP_TEMPLATES,
  makeCard,
  detectInsights,
  quickActions,
  accentSpans,
  heuristicInsight,
  tagFrom,
  parseInsightResponse,
  normalize,
  extractActionItems,
  parseActionItemsResponse,
  detectTone,
};

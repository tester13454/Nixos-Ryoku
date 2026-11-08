'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');

const insights = require('../../app/lib/insights');
const { INSIGHT_KINDS } = insights;

test('quick actions match the design sheet chips', () => {
  const actions = insights.quickActions();
  assert.deepEqual(actions.map((a) => a.label), [
    'What should I say next?',
    'Follow-up questions',
    'Fact check',
    'Who am I talking to',
    'Recap',
  ]);
  assert.equal(actions[0].tab, true);
  assert.equal(actions[0].hotkey, '⌘0');
});

test('objections produce an objection card', () => {
  const cards = insights.detectInsights(
    "Priya: I'm worried about the rollout timeline for a Northwind-sized customer.",
    { ageSeconds: 4, source: 'pricing deck v4' },
  );
  const objection = cards.find((c) => c.kind === INSIGHT_KINDS.OBJECTION);
  assert.ok(objection);
  assert.equal(objection.title, 'Objection detected');
  assert.equal(objection.source, 'pricing deck v4');
  assert.equal(objection.ageSeconds, 4);
});

test('questions directed at the candidate produce a suggestion card with a hotkey', () => {
  const cards = insights.detectInsights('Priya: Could you explain how the pilot works?', {});
  const suggestion = cards.find((c) => c.kind === INSIGHT_KINDS.SUGGESTION);
  assert.ok(suggestion);
  assert.equal(suggestion.hotkey, '⌘0');
});

test('empty transcript yields no cards', () => {
  assert.deepEqual(insights.detectInsights('', {}), []);
  assert.deepEqual(insights.detectInsights(null, {}), []);
});

test('a calm transcript still yields a fallback reply and follow-ups', () => {
  const cards = insights.detectInsights('Priya: The onboarding looked smooth last time.', {});
  const suggestion = cards.find((c) => c.kind === INSIGHT_KINDS.SUGGESTION);
  const followUp = cards.find((c) => c.kind === INSIGHT_KINDS.FOLLOW_UP);
  assert.ok(suggestion);
  assert.ok(suggestion.body.startsWith('Respond to:'));
  assert.ok(followUp);
});

test('three or more statements add a recap card', () => {
  const cards = insights.detectInsights('One thing. Two thing. Three thing.', {});
  assert.ok(cards.some((c) => c.kind === INSIGHT_KINDS.RECAP));
});

test('cards carry stable ids for de-duplication', () => {
  const a = insights.detectInsights('Same sentence here.', {});
  const b = insights.detectInsights('Same sentence here.', {});
  assert.equal(a[0].id, b[0].id);
});

test('accentSpans highlights durations, numbers and account names', () => {
  const spans = insights.accentSpans('Offer the 14-day pilot to the Northwind-sized customer now.');
  const accented = spans.filter((s) => s.accent).map((s) => s.text);
  assert.ok(accented.includes('14-day'));
  assert.ok(accented.includes('Northwind-sized'));
  const joined = spans.map((s) => s.text).join('');
  assert.equal(joined, 'Offer the 14-day pilot to the Northwind-sized customer now.');
});

test('accentSpans handles empty input', () => {
  assert.deepEqual(insights.accentSpans(''), []);
});

test('tagFrom names the theme of a sentence', () => {
  assert.equal(insights.tagFrom('They want a 14-day pilot before signing.'), '14-day');
  assert.equal(insights.tagFrom('The budget is not approved yet.'), 'pricing');
  assert.equal(insights.tagFrom('Security review is a blocker.'), 'security');
  assert.equal(insights.tagFrom('Rollout would take weeks.'), 'rollout time');
  assert.equal(insights.tagFrom(''), 'signal');
});

test('heuristicInsight prefers an objection and truncates the title', () => {
  const cards = insights.detectInsights(
    'I am worried the rollout will take six weeks and the budget is tight.',
    { source: 'pricing deck v4' },
  );
  const card = insights.heuristicInsight(cards);
  assert.ok(card);
  assert.equal(card.kind, 'Objection');
  assert.ok(card.title.length <= 93);
  assert.equal(card.sources, 1);
});

test('heuristicInsight returns null with nothing to say', () => {
  assert.equal(insights.heuristicInsight([]), null);
  assert.equal(insights.heuristicInsight(null), null);
});

test('parseInsightResponse reads the JSON card and normalises fields', () => {
  const parsed = insights.parseInsightResponse(
    'Sure! {"kind":"Objection","tag":"rollout time","title":"Offer a 14-day pilot","rationale":"They fear a six week rollout.","sources":1.9}',
  );
  assert.equal(parsed.kind, 'Objection');
  assert.equal(parsed.tag, 'rollout time');
  assert.equal(parsed.title, 'Offer a 14-day pilot');
  assert.equal(parsed.sources, 1);
});

test('parseInsightResponse fills defaults and rejects junk', () => {
  const parsed = insights.parseInsightResponse('{"title":"Ask about budget"}');
  assert.equal(parsed.kind, 'Insight');
  assert.equal(parsed.tag, '');
  assert.equal(parsed.rationale, '');
  assert.equal(parsed.sources, 0);

  assert.equal(insights.parseInsightResponse(''), null);
  assert.equal(insights.parseInsightResponse('no json here'), null);
  assert.equal(insights.parseInsightResponse('{"kind":"x"}'), null);
  assert.equal(insights.parseInsightResponse('{"title": '), null);
});

test('insights: extractActionItems finds actions', () => {
  const items = insights.extractActionItems('Alice will send the report by Friday. Bob to review the PR.');
  assert.ok(items.length >= 1);
});
test('insights: parseActionItemsResponse parses JSON', () => {
  const items = insights.parseActionItemsResponse('[{"owner":"Alice","action":"send report","due":"Friday"}]');
  assert.equal(items.length, 1);
  assert.equal(items[0].owner, 'Alice');
  assert.equal(items[0].due, 'Friday');
});
test('insights: detectTone', () => {
  assert.equal(insights.detectTone('great, thanks, perfect'), 'positive');
  assert.equal(insights.detectTone('concerned about risk and delay'), 'concerned');
  assert.equal(insights.detectTone('meeting notes'), 'neutral');
});

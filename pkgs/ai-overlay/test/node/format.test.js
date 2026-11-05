'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');

const format = require('../../app/lib/format');

test('formatDuration renders mm:ss and h:mm:ss', () => {
  assert.equal(format.formatDuration(0), '00:00');
  assert.equal(format.formatDuration(9), '00:09');
  assert.equal(format.formatDuration(754), '12:34');
  assert.equal(format.formatDuration(3600), '1:00:00');
  assert.equal(format.formatDuration(3725), '1:02:05');
});

test('formatDuration clamps negatives and junk', () => {
  assert.equal(format.formatDuration(-10), '00:00');
  assert.equal(format.formatDuration('abc'), '00:00');
  assert.equal(format.formatDuration(null), '00:00');
  assert.equal(format.formatDuration(59.9), '00:59');
});

test('formatAge renders seconds, minutes and hours', () => {
  assert.equal(format.formatAge(4), '4s ago');
  assert.equal(format.formatAge(59), '59s ago');
  assert.equal(format.formatAge(60), '1m ago');
  assert.equal(format.formatAge(3600), '1h ago');
});

test('formatBytes renders human sizes', () => {
  assert.equal(format.formatBytes(512), '512 B');
  assert.equal(format.formatBytes(2048), '2.0 KB');
  assert.equal(format.formatBytes(5 * 1024 * 1024), '5.0 MB');
});

test('waveformBars produces a deterministic bar array', () => {
  const bars = format.waveformBars([0.1, 0.9, 0.5], 5);
  assert.equal(bars.length, 5);
  assert.deepEqual(format.waveformBars([0.1, 0.9, 0.5], 5), bars);
  for (const bar of bars) {
    assert.ok(bar >= 0.12 && bar <= 1);
  }
});

test('waveformBars falls back to idle bars with no samples', () => {
  const bars = format.waveformBars([], 4);
  assert.equal(bars.length, 4);
  assert.deepEqual(bars, [0.15, 0.15, 0.15, 0.15]);
});

test('clamp constrains values', () => {
  assert.equal(format.clamp(5, 0, 10), 5);
  assert.equal(format.clamp(-5, 0, 10), 0);
  assert.equal(format.clamp(50, 0, 10), 10);
  assert.equal(format.clamp('x', 2, 10), 2);
});

test('escapeHtml neutralises markup', () => {
  const escaped = format.escapeHtml('<script>alert("x")</script> & co');
  assert.ok(!escaped.includes('<'));
  assert.ok(!escaped.includes('>'));
  assert.ok(!escaped.includes('"'));
  assert.ok(escaped.includes('&'));
});

test('truncate shortens long text with an ellipsis', () => {
  assert.equal(format.truncate('short', 10), 'short');
  const long = format.truncate('abcdefghijkl', 5);
  assert.equal(long.length, 5);
  assert.ok(long.endsWith('…'));
});

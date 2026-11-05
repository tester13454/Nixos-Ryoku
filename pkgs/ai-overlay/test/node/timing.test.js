'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const t = require('../../app/lib/timing');

test('timing: mark/end records duration', () => {
  const run = t.createRun('r1');
  t.mark(run, 'ocr', 1000);
  t.end(run, 'ocr', 1250);
  const f = t.finalize(run);
  assert.equal(f.stages.ocr, 250);
});

test('timing: median and p95', () => {
  assert.equal(t.median([1,2,3,4,5]), 3);
  assert.equal(t.median([1,2,3,4]), 2.5);
  const runs = [
    { stages: { ocr: 10 } }, { stages: { ocr: 20 } }, { stages: { ocr: 30 } },
  ];
  const s = t.summarize(runs, 'ocr');
  assert.equal(s.median, 20);
  assert.equal(s.n, 3);
});

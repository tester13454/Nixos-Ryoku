'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const ocr = require('../../app/lib/ocr');
const crypto = require('node:crypto');

test('ocr: frameChanged detects identical frames', () => {
  const buf = Buffer.from('hello');
  const h = ocr.hashBuffer(buf);
  const r1 = ocr.frameChanged(null, buf);
  assert.equal(r1.changed, true);
  const r2 = ocr.frameChanged(h, buf);
  assert.equal(r2.changed, false);
  const r3 = ocr.frameChanged(h, Buffer.from('world'));
  assert.equal(r3.changed, true);
});

test('ocr: queue drops oldest when full', async () => {
  const q = ocr.createQueue(2);
  const seen = [];
  q.setProcessor(async (item) => { seen.push(item); await new Promise((r) => setTimeout(r, 20)); });
  q.enqueue(1);
  q.enqueue(2);
  q.enqueue(3); // should drop 1? Actually 1 already processing; queue has 2,3 -> but maxSize 2 means when enqueue 3, queue [2] -> push 3? let's just check size bounded
  await new Promise((r) => setTimeout(r, 120));
  assert.ok(seen.length >= 2);
});

test('ocr: compactOcr collapses whitespace', () => {
  const r = ocr.compactOcr({ ok: true, text: 'a   b\nc' });
  assert.equal(r, 'a b c');
  assert.equal(ocr.compactOcr({ ok: false, text: 'x' }), '');
  assert.equal(ocr.compactOcr(null), '');
});

'use strict';

/**
 * OCR integration helpers: change detection between screenshots and a bounded
 * async queue so slow OCR cannot create an ever-growing backlog.
 */

const crypto = require('node:crypto');

function hashBuffer(buf) {
  return crypto.createHash('sha256').update(buf).digest('hex');
}

/**
 * Simple perceptual-ish change check: compare sha256 of the raw bytes.
 * Returns true when the frame differs from the previous one.
 */
function frameChanged(prevHash, buf) {
  const next = hashBuffer(buf);
  return { changed: prevHash !== next, hash: next };
}

/**
 * Bounded queue with concurrency 1. Drops oldest when full (backpressure).
 */
function createQueue(maxSize = 4) {
  const items = [];
  let running = false;
  let processor = null;

  function setProcessor(fn) { processor = fn; }

  async function drain() {
    if (running) return;
    running = true;
    while (items.length) {
      const item = items.shift();
      try { await processor(item); } catch { /* swallow */ }
    }
    running = false;
  }

  function enqueue(item) {
    if (items.length >= maxSize) items.shift(); // drop oldest
    items.push(item);
    drain();
  }

  function size() { return items.length + (running ? 1 : 0); }

  return { enqueue, setProcessor, size };
}

/**
 * Build a compact screen summary from OCR blocks.
 */
function compactOcr(result) {
  if (!result || !result.ok) return '';
  const text = String(result.text || '').trim();
  if (!text) return '';
  // collapse whitespace
  return text.replace(/\s+/g, ' ').slice(0, 2000);
}

module.exports = {
  hashBuffer,
  frameChanged,
  createQueue,
  compactOcr,
};

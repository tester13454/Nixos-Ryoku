'use strict';

/**
 * The state sheet lists four tokens as law. This test reads the real
 * stylesheet, so a later tweak that breaks them fails the build instead of
 * quietly shipping.
 *
 *   type floor   — 11px minimum, nothing below
 *   text alpha   — body .78 / label .72, never below .55
 *   menu surface — #16181d, solid
 *   accent       — blue only for session + live
 */

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const CSS = fs.readFileSync(
  path.join(__dirname, '..', '..', 'app', 'renderer', 'styles.css'),
  'utf8',
);

test('design: no font-size is below the 11px floor', () => {
  const sizes = [...CSS.matchAll(/font-size:\s*([\d.]+)px/g)].map((m) => Number(m[1]));
  assert.ok(sizes.length > 20, 'expected the sheet to set many font sizes');
  const tooSmall = sizes.filter((size) => size < 11);
  assert.deepEqual(tooSmall, [], `font sizes below 11px: ${tooSmall.join(', ')}`);
});

test('design: text alpha tokens are the sheet values, never below .55', () => {
  assert.match(CSS, /--text-body:\s*rgba\([^)]*0\.78\)/);
  assert.match(CSS, /--text-label:\s*rgba\([^)]*0\.72\)/);
  assert.match(CSS, /--text-faint:\s*rgba\([^)]*0\.55\)/);

  // Every text colour must stay at or above .55. Two exemptions, both
  // intentional: avatar icon fills are illustration, and the primary button's
  // inline kbd is inverse text on solid white (its contrast is 1:1 with the
  // button, not with the glass).
  const exempt = /avatar|btn-primary|kbd-inline/;
  const rules = CSS.matchAll(/([^{}]+)\{([^}]*)\}/g);
  for (const [, selector, body] of rules) {
    if (exempt.test(selector)) continue;
    for (const rule of body.match(/(?<![-\w])color:\s*rgba\([^)]*\)/g) || []) {
      const alpha = Number(rule.match(/,\s*([\d.]+)\)/)[1]);
      assert.ok(alpha >= 0.55, `${selector.trim()} sets ${rule}, below the text floor`);
    }
  }
});

test('design: the menu surface is solid #16181d', () => {
  assert.match(CSS, /--menu:\s*#16181d/);
  const menuRule = CSS.match(/\.menu\s*\{[^}]*\}/)[0];
  assert.match(menuRule, /background:\s*var\(--menu\)/);
  assert.ok(!/rgba\(/.test(menuRule), 'the menu must not be translucent');
});

test('design: one blue accent drives session and live states', () => {
  assert.match(CSS, /--accent:\s*#3b82f6/);
  assert.match(CSS, /--live:\s*#4f8cff/);
  // No warm accent anywhere: orange/amber/yellow are banned.
  assert.ok(!/#f59e0b|#f97316|#fbbf24|#eab308/i.test(CSS), 'warm accent found');
});

test('design: the panel splits into a session column and a glass column', () => {
  assert.match(CSS, /\.panel-shell\s*\{[^}]*grid-template-columns:\s*348px minmax\(0,\s*1fr\)/);
  assert.match(CSS, /\.glass-panel\s*\{/);
  assert.match(CSS, /backdrop-filter:\s*blur/);
});

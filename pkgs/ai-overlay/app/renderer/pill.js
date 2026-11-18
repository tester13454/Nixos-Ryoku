'use strict';

/* global AIOverlayCore */

const core = window.AIOverlayCore;

const isMock = new URLSearchParams(window.location.search).has('mock');
const ovl = isMock
  ? new Proxy({}, { get: () => () => Promise.resolve() })
  : window.overlay;
const { ui: uiLib } = core;

const host = document.getElementById('pill-host');

let current = null;

function h(tag, props = {}, ...children) {
  const node = document.createElement(tag);
  for (const [key, value] of Object.entries(props)) {
    if (value === null || value === undefined || value === false) continue;
    if (key === 'class') node.className = value;
    else if (key === 'text') node.textContent = value;
    else if (key === 'html') node.innerHTML = value;
    else if (key.startsWith('on') && typeof value === 'function') {
      node.addEventListener(key.slice(2).toLowerCase(), value);
    } else node.setAttribute(key, value === true ? '' : String(value));
  }
  for (const child of children.flat()) {
    if (child === null || child === undefined || child === false) continue;
    node.appendChild(typeof child === 'string' ? document.createTextNode(child) : child);
  }
  return node;
}

function svg(paths, size = 14) {
  return h('span', { html: `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" width="${size}" height="${size}">${paths}</svg>` });
}

const ICONS = {
  plus: '<path d="M12 5v14M5 12h14" />',
  eye: '<path d="M2.5 12S6 6.5 12 6.5 21.5 12 21.5 12 18 17.5 12 17.5 2.5 12 2.5 12Z" /><circle cx="12" cy="12" r="2.6" />',
  eyeOff: '<path d="M4 4l16 16" /><path d="M9.9 5.2A10.6 10.6 0 0 1 12 5c6 0 9.5 7 9.5 7a17 17 0 0 1-3 3.7" /><path d="M6.3 7.4A16.7 16.7 0 0 0 2.5 12s3.5 7 9.5 7a9.9 9.9 0 0 0 4.2-.9" />',
  chevronDown: '<path d="m5 9 7 7 7-7" />',
  close: '<path d="M6 6l12 12M18 6 6 18" />',
};

function grip() {
  return h('span', { class: 'grip', 'aria-hidden': 'true', title: 'Drag' },
    h('i'), h('i'), h('i'), h('i'), h('i'), h('i'));
}

/**
 * The mark: the app tile with plus glyph. It opens the dashboard.
 */
function markTile() {
  return h('button', {
    class: 'pill-mark',
    type: 'button',
    title: 'Dashboard — every state of the ovl',
    'aria-label': 'Open the dashboard of every ovl state',
    onclick: () => ovl.openGallery(),
  }, svg(ICONS.plus, 13));
}

function statusChip(model) {
  if (model.status.tone === 'live') {
    return h('button', {
      class: 'pill-chip live',
      type: 'button',
      title: 'Live — transcribing the call. Click to stop.',
      onclick: () => ovl.toggleListening('system'),
    },
    h('span', { class: 'wave' }, h('i'), h('i'), h('i'), h('i')),
    h('span', { text: 'Live' }));
  }
  return h('button', {
    class: 'pill-chip',
    type: 'button',
    title: 'Microphone off — click to listen',
    onclick: () => ovl.toggleListening('system'),
  },
  h('span', { class: 'dots' }, h('i'), h('i'), h('i'), h('i')),
  h('span', { text: 'Off' }));
}

function timerChip(model) {
  return h('span', {
    class: 'pill-chip timer',
    title: 'Session timer — display only',
    'aria-hidden': 'true',
  },
  h('span', { class: 'dot-timer' }),
  h('span', { text: model.timer.text }));
}

function endChip() {
  return h('button', {
    class: 'pill-chip end',
    type: 'button',
    title: 'End session',
    onclick: () => ovl.requestEnd(),
  }, h('span', { class: 'sq' }), h('span', { text: 'End' }));
}

function captureControl(model) {
  if (model.capture.labeled) {
    return h('button', {
      class: 'switch-chip',
      type: 'button',
      title: 'Hidden from capture — click to show in shares',
      'aria-label': 'Hidden from capture',
      onclick: () => ovl.toggleCapture(),
    }, svg(ICONS.eye, 13), h('span', { text: model.capture.label }));
  }
  return h('button', {
    class: 'pill-eye',
    type: 'button',
    title: 'Hidden from capture',
    onclick: () => ovl.toggleCapture(),
  }, svg(model.capture.on ? ICONS.eyeOff : ICONS.eye, 14));
}

function chevron() {
  return h('button', {
    class: 'chevron',
    type: 'button',
    title: 'Hide — the session keeps running',
    onclick: () => ovl.hideOverlay(),
  }, svg(ICONS.chevronDown, 13));
}

function closeButton() {
  return h('button', {
    class: 'pill-close',
    type: 'button',
    title: 'Hide the overlay',
    'aria-label': 'Hide the overlay',
    onclick: () => ovl.hideOverlay(),
  }, svg(ICONS.close, 12));
}

/** Move the pill window by the pointer's delta while dragging. */
function attachDrag(node) {
  let dragging = false;
  let lastX = 0;
  let lastY = 0;
  node.addEventListener('pointerdown', (event) => {
    if (event.button !== 0 || event.target.closest('button')) return;
    dragging = true;
    lastX = event.clientX;
    lastY = event.clientY;
    node.setPointerCapture(event.pointerId);
  });
  node.addEventListener('pointermove', (event) => {
    if (!dragging) return;
    const dx = event.clientX - lastX;
    const dy = event.clientY - lastY;
    if (dx === 0 && dy === 0) return;
    lastX = event.clientX;
    lastY = event.clientY;
    ovl.windowDrag?.(dx, dy);
  });
  const end = (event) => {
    if (!dragging) return;
    dragging = false;
    if (node.hasPointerCapture && node.hasPointerCapture(event.pointerId)) {
      node.releasePointerCapture(event.pointerId);
    }
  };
  node.addEventListener('pointerup', end);
  node.addEventListener('pointercancel', end);
}

function renderMinimized(model) {
  const timer = h('div', { class: 'mini-group' },
    h('button', {
      class: 'mini-chip',
      type: 'button',
      title: 'Restore the ovl',
      onclick: () => ovl.showOverlay(),
    },
    h('span', { class: 'dot-mini live' }),
    h('span', { text: model.timer.text })),
    h('span', { class: 'mini-caption', text: model.captions.timer }));

  const capture = h('div', { class: 'mini-group' },
    h('button', {
      class: 'mini-chip dim',
      type: 'button',
      title: 'Hidden from capture',
      onclick: () => ovl.toggleCapture(),
    },
    h('span', { class: 'dot-mini' }),
    h('span', { text: model.capture.label })),
    h('span', { class: 'mini-caption', text: model.captions.capture }));

  host.replaceChildren(h('div', {
    class: `mini-row${current && current.captureHidden ? ' capture-hidden' : ''}`,
  }, timer, capture));
}

function render(payload) {
  current = payload;
  const model = uiLib.buildPillModel({
    listening: Boolean(payload.listening),
    captureHidden: Boolean(payload.captureHidden),
    hidden: Boolean(payload.hidden) || payload.state === core.state.STATES.HIDDEN,
    elapsedSeconds: payload.elapsedSeconds || 0,
  });

  if (model.variant === uiLib.PILL_VARIANTS.MINIMIZED) {
    renderMinimized(model);
    return;
  }

  const children = [grip(), markTile(), statusChip(model)];
  if (model.timer.visible) children.push(timerChip(model));
  if (model.end && model.end.visible) children.push(endChip());
  if (model.capture.visible) children.push(captureControl(model));
  if (model.chevron && model.chevron.visible) children.push(chevron());
  children.push(closeButton());

  const root = h('div', {
    class: `pill${payload.captureHidden ? ' capture-hidden' : ''}`,
  }, ...children);
  attachDrag(root);
  host.replaceChildren(root);
}

/* ----------------------------- boot ----------------------------- */

const mockParam = new URLSearchParams(window.location.search).get('mock');

if (mockParam) {
  document.body.classList.add('mock');
  const payload = window.AIMock ? window.AIMock.buildMockState(mockParam) : null;
  if (payload) render(payload);
} else {
  ovl.onState(render);
  ovl.onTick((payload) => {
    if (!current) return;
    render({ ...current, elapsedSeconds: payload.elapsedSeconds });
  });
  ovl.getState().then(render);
}

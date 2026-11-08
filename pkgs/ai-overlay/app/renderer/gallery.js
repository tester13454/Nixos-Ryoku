'use strict';

/* global AIOverlayCore */

const core = window.AIOverlayCore;
const { SPECIMENS } = core.mock;

const pillGrid = document.getElementById('pill-grid');
const col1 = document.getElementById('panel-col-1');
const col2 = document.getElementById('panel-col-2');
const col3 = document.getElementById('panel-col-3');
const callouts = document.getElementById('callouts');
const tokens = document.getElementById('tokens');

function h(tag, props = {}, ...children) {
  const node = document.createElement(tag);
  for (const [key, value] of Object.entries(props)) {
    if (value === null || value === undefined || value === false) continue;
    if (key === 'class') node.className = value;
    else if (key === 'text') node.textContent = value;
    else if (key === 'html') node.innerHTML = value;
    else node.setAttribute(key, value === true ? '' : String(value));
  }
  for (const child of children.flat()) {
    if (child === null || child === undefined || child === false) continue;
    node.appendChild(typeof child === 'string' ? document.createTextNode(child) : child);
  }
  return node;
}

function specimenCard(specimen) {
  const page = specimen.group === 'pill' ? 'pill' : 'panel';
  const iframe = h('iframe', {
    src: `${page}.html?mock=${encodeURIComponent(specimen.id)}`,
    title: specimen.label,
    scrolling: 'no',
  });

  const frameClass = specimen.group === 'pill'
    ? `frame-pill frame-pill-${specimen.id}`
    : 'frame-panel';

  return h('section', { class: 'specimen' },
    h('header', { class: 'specimen-head' },
      h('span', {},
        h('span', { class: 'num', text: specimen.number }),
        h('span', { text: specimen.label })),
      h('span', { class: 'note', text: specimen.note })),
    h('div', { class: `frame ${frameClass}` }, iframe));
}

function endConfirmSpecimenCard() {
  const modal = h('div', { class: 'end-modal-card' },
    h('h3', { text: 'End session?' }),
    h('p', { text: '12:04 recorded. Notes and transcript are kept.' }),
    h('div', { class: 'end-actions' },
      h('button', { class: 'btn-primary', type: 'button', text: 'End session' }),
      h('button', { class: 'btn-ghost', type: 'button', text: 'Cancel' })));

  const menuBtn = h('button', { class: 'btn-menu-float', type: 'button' },
    h('span', { html: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="13" height="13"><path d="M4 7h16M4 12h16M4 17h16"/></svg>' }),
    h('span', { text: 'Menu' }));

  return h('section', { class: 'specimen end-confirm-specimen' },
    h('div', { class: 'frame frame-panel frame-end-confirm' }, modal, menuBtn));
}

// 1. Populate Pills: 01, 02, 03, 04 in single row
for (const specimen of SPECIMENS) {
  if (specimen.group === 'pill') {
    pillGrid.appendChild(specimenCard(specimen));
  }
}

// 2. Populate Panels into 3 columns matching image 1
const specMap = new Map(SPECIMENS.map((s) => [s.id, s]));

if (specMap.has('answer')) col1.appendChild(specimenCard(specMap.get('answer')));
if (specMap.has('more')) col1.appendChild(specimenCard(specMap.get('more')));

if (specMap.has('why')) col2.appendChild(specimenCard(specMap.get('why')));
col2.appendChild(endConfirmSpecimenCard());

if (specMap.has('stealth')) col3.appendChild(specimenCard(specMap.get('stealth')));
if (specMap.has('transcript')) col3.appendChild(specimenCard(specMap.get('transcript')));

// 3. Callouts for pill anatomy
const CALLOUTS = [
  ['1', 'grip — drag, any monitor'],
  ['2', 'mark — dashboard'],
  ['3', 'mic — labeled on/off'],
  ['4', 'timer — display only, no click'],
  ['5', 'End — confirms first'],
  ['6', 'eye — hidden from capture'],
  ['7', 'chevron — hide, session runs'],
];

for (const [number, text] of CALLOUTS) {
  callouts.appendChild(h('div', { class: 'callout' },
    h('span', { class: 'n', text: number }),
    h('span', { text })));
}

// 4. Tokens
const TOKENS = [
  ['TYPE FLOOR', '11px minimum\nnothing below'],
  ['TEXT ALPHA', 'body .78 , label .72\nnever below .55'],
  ['MENU SURFACE', '#16181d solid\nno translucency'],
  ['ACCENT', 'blue only, session + live\nno warm colour'],
];

for (const [title, body] of TOKENS) {
  tokens.appendChild(h('div', { class: 'token' },
    h('div', { class: 't-title', text: title }),
    h('div', { class: 't-body', text: body })));
}

// Responsive scale for iframes to fit container width exactly
function fitFrames() {
  const panelFrames = document.querySelectorAll('.frame-panel');
  for (const frame of panelFrames) {
    const iframe = frame.querySelector('iframe');
    const width = frame.clientWidth;
    if (width > 0) {
      const scale = width / 720;
      if (iframe) {
        iframe.style.transform = `scale(${scale})`;
      }
      frame.style.height = `${Math.round(470 * scale)}px`;
    }
  }
}

window.addEventListener('load', fitFrames);
window.addEventListener('resize', fitFrames);
setTimeout(fitFrames, 80);
setTimeout(fitFrames, 300);
setTimeout(fitFrames, 800);

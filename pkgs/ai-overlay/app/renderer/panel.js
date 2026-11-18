'use strict';

/* global AIOverlayCore */

const core = window.AIOverlayCore;

const isMock = new URLSearchParams(window.location.search).has('mock');
const ovl = isMock
  ? new Proxy({}, { get: () => () => Promise.resolve() })
  : window.overlay;
const { ui: uiLib } = core;

const els = {
  sessionName: document.getElementById('session-name'),
  sessionClock: document.getElementById('session-clock'),
  recDot: document.getElementById('rec-dot'),
  transcribingBadge: document.getElementById('transcribing-badge'),
  tiles: document.getElementById('tiles'),
  ctrlMic: document.getElementById('ctrl-mic'),
  ctrlCam: document.getElementById('ctrl-cam'),
  ctrlEnd: document.getElementById('ctrl-end'),
  glass: document.getElementById('glass'),
  modeChip: document.getElementById('mode-chip'),
  modeDot: document.getElementById('mode-dot'),
  modeLabel: document.getElementById('mode-label'),
  modeBadge: document.getElementById('mode-badge'),
  transcriptChip: document.getElementById('transcript-chip'),
  transcriptLabel: document.getElementById('transcript-label'),
  eyeBtn: document.getElementById('eye-btn'),
  settingsBtn: document.getElementById('settings-btn'),
  viewLabel: document.getElementById('view-label'),
  viewStatus: document.getElementById('view-status'),
  body: document.getElementById('panel-body'),
  askbar: document.getElementById('askbar'),
  askInput: document.getElementById('ask-input'),
  askSend: document.getElementById('ask-send'),
  askSpark: document.getElementById('ask-spark'),
  foot: document.getElementById('glass-foot'),
  copyChip: document.getElementById('copy-chip'),
  copyLabel: document.getElementById('copy-label'),
  footHint: document.getElementById('foot-hint'),
  menu: document.getElementById('menu'),
  scrim: document.getElementById('scrim'),
  endModal: document.getElementById('end-modal'),
  endTitle: document.getElementById('end-title'),
  endBody: document.getElementById('end-body'),
  endConfirm: document.getElementById('end-confirm'),
  endCancel: document.getElementById('end-cancel'),
  toast: document.getElementById('toast'),
};

let current = null;
let toastTimer = null;

/* ----------------------------- DOM helpers ----------------------------- */

function h(tag, props = {}, ...children) {
  const node = document.createElement(tag);
  for (const [key, value] of Object.entries(props)) {
    if (value === null || value === undefined || value === false) continue;
    if (key === 'class') node.className = value;
    else if (key === 'text') node.textContent = value;
    else if (key === 'html') node.innerHTML = value;
    else if (key === 'dataset') Object.assign(node.dataset, value);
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

function icon(paths, size = 12) {
  const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  svg.setAttribute('viewBox', '0 0 24 24');
  svg.setAttribute('fill', 'none');
  svg.setAttribute('stroke', 'currentColor');
  svg.setAttribute('stroke-width', '1.8');
  svg.setAttribute('stroke-linecap', 'round');
  svg.setAttribute('stroke-linejoin', 'round');
  svg.setAttribute('width', String(size));
  svg.setAttribute('height', String(size));
  svg.innerHTML = paths;
  return svg;
}

const ICONS = {
  chevronRight: '<path d="m9 5 7 7-7 7" />',
  chevronDown: '<path d="m5 9 7 7 7-7" />',
  eye: '<path d="M2.5 12S6 6.5 12 6.5 21.5 12 21.5 12 18 17.5 12 17.5 2.5 12 2.5 12Z" /><circle cx="12" cy="12" r="2.6" />',
  eyeOff: '<path d="M4 4l16 16" /><path d="M9.9 5.2A10.6 10.6 0 0 1 12 5c6 0 9.5 7 9.5 7a17 17 0 0 1-3 3.7" /><path d="M6.3 7.4A16.7 16.7 0 0 0 2.5 12s3.5 7 9.5 7a9.9 9.9 0 0 0 4.2-.9" />',
};

const LANG = {
  TRANSCRIPTION: [
    ['auto', 'Auto-detect'], ['en', 'English'], ['es', 'Español'], ['fr', 'Français'],
    ['de', 'Deutsch'], ['pt', 'Português'], ['it', 'Italiano'], ['ja', '日本語'],
    ['ko', '한국어'], ['zh', '中文'],
  ],
  OUTPUT: [
    ['en', 'English'], ['es', 'Español'], ['fr', 'Français'], ['de', 'Deutsch'],
    ['pt', 'Português'], ['it', 'Italiano'], ['ja', '日本語'], ['ko', '한국어'], ['zh', '中文'],
  ],
};

function avatarSvg(self) {
  return h('div', { class: 'avatar', html: `
    <svg viewBox="0 0 120 100" fill="currentColor" aria-hidden="true">
      <circle cx="60" cy="34" r="21" />
      <path d="M18 100c0-22 18.8-36 42-36s42 14 42 36z" />
    </svg>` });
}

/**
 * The full action menu. The first four items keep the sheet's labels, order
 * and number keys; the rest add Cluely-parity actions and view navigation.
 */
function menuItems() {
  const base = uiLib.buildMenuItems().map((item) => ({
    ...item,
    run: (o) => o.menuAction(item.id),
  }));
  return base.concat([
    { id: 'say-next', label: 'What to say next', key: '5', run: (o) => (o.sayNext ? o.sayNext() : o.menuAction('follow-ups')) },
    { id: 'summary', label: 'Summary', key: '6', run: (o) => o.menuAction('summary') },
    { id: 'action-items', label: 'Generate action items', key: '7', run: (o) => o.menuAction('action-items') },
    { id: 'search', label: 'Search web', key: '8', run: (o) => o.menuAction('search') },
    { id: 'settings', label: 'Settings', key: '9', run: (o) => o.setView(uiLib.PANEL_VIEWS.SETTINGS) },
    { id: 'history', label: 'History', key: '', run: (o) => o.setView(uiLib.PANEL_VIEWS.HISTORY) },
    { id: 'notes', label: 'Notes', key: '', run: (o) => o.setView(uiLib.PANEL_VIEWS.NOTES) },
    { id: 'action-items-view', label: 'View action items', key: '', run: (o) => o.setView(uiLib.PANEL_VIEWS.ACTION_ITEMS) },
  ]);
}

function backButton() {
  return h('button', {
    class: 'btn-ghost back-btn',
    type: 'button',
    onclick: () => ovl.setView(uiLib.PANEL_VIEWS.ANSWER),
  }, h('span', { text: '← Back' }));
}

/* ----------------------------- rendering ----------------------------- */

function renderSession(payload) {
  const session = payload.session || {};
  els.sessionName.textContent = session.name || 'Session';
  els.sessionClock.textContent = session.clock || uiLib.formatClock(new Date());
  els.recDot.classList.toggle('off', !session.recording);
  if (els.transcribingBadge) {
    els.transcribingBadge.hidden = !payload.transcribingNotice;
    els.transcribingBadge.classList.toggle('on', Boolean(payload.transcribingNotice));
  }
}

function renderParticipants(payload) {
  const currentSpeaker = payload.transcript && payload.transcript.entries
    ? core.diarize.currentSpeaker(payload.transcript.entries)
    : null;
  const model = uiLib.buildParticipantModel(payload.participants || [], currentSpeaker);
  els.tiles.replaceChildren();
  for (const participant of model) {
    const name = h('span', { class: 'tile-name' }, participant.name);
    if (participant.role) name.appendChild(h('span', { class: 'role', text: ` · ${participant.role}` }));
    const tile = h('article', {
      class: `tile${participant.self ? ' self' : ''}${participant.speaking ? ' speaking' : ''}`,
      title: participant.name,
    }, name, avatarSvg(participant.self));
    els.tiles.appendChild(tile);
  }
}

function renderHeader(payload) {
  const mode = payload.mode || { id: 'sales', label: 'Sales', dot: 'green' };
  els.modeLabel.textContent = mode.label;
  els.modeDot.className = `dot ${mode.dot || 'green'}`;

  const isTranscript = payload.view === uiLib.PANEL_VIEWS.TRANSCRIPT;
  els.transcriptChip.setAttribute('aria-label', isTranscript ? 'Showing transcript — click for insight' : 'Show transcript');
  els.transcriptChip.classList.toggle('active', isTranscript);
  els.transcriptLabel.textContent = 'Transcript';

  const stealth = Boolean(mode.stealth);
  els.modeBadge.hidden = !stealth;
  els.transcriptChip.hidden = stealth;

  els.eyeBtn.setAttribute('aria-label', payload.captureHidden
    ? 'Hidden from capture — click to show in shares'
    : 'Visible in captures — click to hide');
  els.eyeBtn.classList.toggle('on', Boolean(payload.captureHidden));
  els.eyeBtn.innerHTML = '';
  els.eyeBtn.appendChild(icon(payload.captureHidden ? ICONS.eyeOff : ICONS.eye, 13));

  if (els.settingsBtn) {
    els.settingsBtn.setAttribute('aria-label', 'Open settings');
    els.settingsBtn.classList.toggle('on', payload.view === uiLib.PANEL_VIEWS.SETTINGS);
  }

  els.modeChip.classList.toggle('stealth', stealth);
}

function sourcesBlock(payload) {
  const sources = Array.isArray(payload.sources) ? payload.sources : [];
  if (!sources.length) return null;
  return h('div', { class: 'sources' },
    h('span', { class: 'sources-title', text: 'Sources' }),
    ...sources.map((source) => h('a', {
      class: 'source-link',
      href: source.url || '#',
      target: '_blank',
      rel: 'noopener noreferrer',
      title: source.snippet || source.title || '',
      onclick: (event) => { if (!source.url) event.preventDefault(); },
    }, h('span', { text: source.title || source.url || 'Source' }))));
}

function insightCard(payload) {
  const insight = payload.insight || {};
  // The reasoning is collapsed by default: it expands only in the `why` view.
  const expanded = payload.view === uiLib.PANEL_VIEWS.WHY;
  const model = uiLib.buildInsightModel(insight, expanded);

  const head = h('div', { class: 'insight-head' },
    h('span', { class: 'kind', text: model.kind }),
    model.tag ? h('span', { text: ` · ${model.tag}` }) : null,
    payload.tone ? h('span', { class: `tone-badge tone-${payload.tone}`, text: payload.tone }) : null);

  const whyToggle = h('button', {
    class: `why-toggle${model.expanded ? ' open' : ''}`,
    type: 'button',
    title: model.expanded ? 'Hide the reasoning' : 'Show the reasoning',
    onclick: () => ovl.setView(model.expanded ? uiLib.PANEL_VIEWS.ANSWER : uiLib.PANEL_VIEWS.WHY),
  }, icon(ICONS.chevronRight, 10), h('span', { text: model.expanded ? 'Hide' : model.whyLabel }));

  const parts = [head, h('div', { class: 'insight-title', text: model.title })];
  if (model.expanded && model.rationale) {
    parts.push(h('div', { class: 'why-body' },
      h('span', { text: model.rationale }),
      model.sources ? h('span', { class: 'source', text: insight.source || 'Live transcript' }) : null));
  }
  parts.push(whyToggle);

  const card = h('article', { class: 'insight-card' }, ...parts);

  const copyAnswer = h('button', {
    class: 'btn-primary',
    type: 'button',
    onclick: () => copyText(payload.answer || ''),
  }, h('span', { text: 'Copy answer' }), h('span', { class: 'kbd-inline', text: 'Ctrl+↵' }));

  const more = h('button', {
    class: 'btn-ghost',
    type: 'button',
    id: 'more-btn',
    onclick: () => ovl.setMenuOpen(!payload.menuOpen),
  }, h('span', { text: '⋯' }), h('span', { text: `${menuItems().length} more` }));

  const actions = h('div', { class: 'action-row' }, copyAnswer, more);

  const showSources = payload.view === uiLib.PANEL_VIEWS.ANSWER
    || payload.view === uiLib.PANEL_VIEWS.WHY
    || payload.view === uiLib.PANEL_VIEWS.MORE;
  const result = [card];
  if (showSources) result.push(sourcesBlock(payload));
  result.push(actions);
  return result;
}

function stealthBody(payload) {
  const stealth = payload.stealth || {};

  const card = h('article', { class: 'stealth-card' },
    h('div', { class: 'insight-head' }, h('span', { class: 'kind', text: stealth.eyebrow || 'On screen · two-sum' })),
    h('div', { class: 'insight-title', text: stealth.title || '' }),
    stealth.code ? h('pre', { class: 'code', text: stealth.code }) : null);

  const copy = h('button', {
    class: 'btn-primary',
    type: 'button',
    onclick: () => copyText(stealth.code || ''),
  }, h('span', { text: 'Copy code' }), h('span', { class: 'kbd-inline', text: 'Ctrl+↵' }));

  return [
    card,
    h('div', { class: 'action-row' }, copy, h('span', { class: 'inline-note', text: stealth.note || 'Linear, single pass' })),
  ];
}

function transcriptBody(payload) {
  const entries = (payload.transcript && payload.transcript.entries) || [];
  const rows = uiLib.buildTranscriptRows(entries);
  const copy = h('div', { class: 'tr-actions' },
    h('button', {
      class: 'btn-ghost',
      type: 'button',
      onclick: () => copyText(entries
        .map((entry) => `${entry.label || entry.speaker || 'Unknown'}: ${entry.text || ''}`)
        .join('\n')),
    }, h('span', { text: 'Copy transcript' })));
  if (rows.length === 0) {
    return [copy, h('div', { class: 'tr-empty', text: 'Listening for the call…' })];
  }
  return [copy, h('div', { class: 'tr-list', id: 'tr-list' }, ...rows.map((row) => h('div', {
    class: `tr-row${row.current ? ' current' : ''}`,
  },
  h('span', { class: 'tr-speaker', text: row.speaker }),
  h('span', { class: 'tr-text', text: row.text }))))];
}

function notesBody(payload) {
  const ta = h('textarea', { class: 'notes-area', id: 'notes-area', placeholder: 'Notes…' });
  ta.value = payload.notes || '';
  ta.addEventListener('input', () => ovl.setNotes(ta.value));
  return [backButton(), h('div', { class: 'notes-wrap' }, ta)];
}

function toggleRow(label, value, fn) {
  return h('div', { class: 'settings-row' },
    h('span', { text: label }),
    h('button', {
      class: `switch-chip${value ? ' on' : ' off'}`,
      type: 'button',
      onclick: fn,
    }, h('span', { text: value ? 'On' : 'Off' })));
}

function textField(label, value, key, multiline) {
  const input = h(multiline ? 'textarea' : 'input', {
    class: `settings-input${multiline ? ' settings-textarea' : ''}`,
    type: multiline ? null : 'text',
    placeholder: label,
    onchange: (event) => {
      const profile = { ...(current && current.profile) };
      profile[key] = event.target.value;
      ovl.setProfile?.(profile);
    },
  });
  input.value = value || '';
  return h('div', { class: 'settings-field' }, h('label', { text: label }), input);
}

function selectField(label, value, key, options) {
  const select = h('select', {
    class: 'settings-select',
    onchange: (event) => {
      const languages = { ...(current && current.languages) };
      languages[key] = event.target.value;
      ovl.setLanguages?.(languages);
    },
  }, ...options.map(([code, name]) => h('option', { value: code, text: name })));
  select.value = value || (key === 'transcription' ? 'auto' : 'en');
  return h('div', { class: 'settings-field' }, h('label', { text: label }), select);
}

function shortcutsBox(payload) {
  const box = h('div', { class: 'shortcuts-box' },
    h('div', { class: 'settings-section-title', text: 'Shortcuts (Hyprland)' }));
  for (const [key, value] of Object.entries(payload.shortcuts || {})) {
    const input = h('input', {
      class: 'settings-input sc-input',
      type: 'text',
      value: value,
      'aria-label': key,
      onchange: (event) => {
        const shortcuts = { ...(current && current.shortcuts) };
        shortcuts[key] = event.target.value;
        ovl.setShortcuts?.(shortcuts);
      },
    });
    box.appendChild(h('div', { class: 'settings-row' }, h('span', { text: key }), input));
  }
  box.appendChild(h('button', {
    class: 'btn-ghost',
    type: 'button',
    onclick: async () => {
      const lines = await ovl.shortcutsHyprland?.();
      if (lines) ovl.copy?.(lines);
    },
  }, h('span', { text: 'Copy Hyprland binds' })));
  return box;
}

function settingsBody(payload) {
  const profile = payload.profile || {};
  const languages = payload.languages || {};
  const list = h('div', { class: 'settings-list' });

  list.appendChild(h('div', { class: 'settings-section-title', text: 'Your profile' }));
  list.appendChild(h('div', { class: 'settings-hint', text: 'Tell the assistant who you are for sharper, tailored help.' }));
  list.appendChild(textField('Role', profile.role, 'role'));
  list.appendChild(textField('Company', profile.company, 'company'));
  list.appendChild(textField('Job description', profile.jobDescription, 'jobDescription', true));
  list.appendChild(textField('Resume', profile.resume, 'resume', true));

  list.appendChild(h('div', { class: 'settings-section-title', text: 'Behavior' }));
  list.appendChild(toggleRow('Auto-answer on questions', payload.autoAnswer, () => ovl.toggleAutoAnswer()));
  list.appendChild(toggleRow('Transcribing notice', payload.transcribingNotice, () => ovl.toggleTranscribing()));
  list.appendChild(toggleRow('Hidden from capture', payload.captureHidden, () => ovl.toggleCapture()));
  list.appendChild(toggleRow('Smart Mode', payload.smartMode, () => ovl.toggleSmart?.()));
  list.appendChild(toggleRow('Ambient Chat', payload.ambientMode, () => ovl.toggleAmbient?.()));

  list.appendChild(h('div', { class: 'settings-section-title', text: 'Languages' }));
  list.appendChild(selectField('Transcription', languages.transcription, 'transcription', LANG.TRANSCRIPTION));
  list.appendChild(selectField('Output', languages.output, 'output', LANG.OUTPUT));

  list.appendChild(shortcutsBox(payload));

  list.appendChild(h('div', { class: 'settings-section-title', text: 'Data' }));
  list.appendChild(h('div', { class: 'action-toolbar' },
    h('button', { class: 'btn-ghost', type: 'button', onclick: () => ovl.sessionExport?.() }, h('span', { text: 'Export notes' })),
    h('button', { class: 'btn-ghost', type: 'button', onclick: () => ovl.clearContext?.() }, h('span', { text: 'Clear context' })),
    h('button', { class: 'btn-ghost', type: 'button', onclick: () => ovl.openDashboard?.() }, h('span', { text: 'Open dashboard' }))));

  return [backButton(), list];
}

function actionItemsBody(payload) {
  const generate = h('button', {
    class: 'btn-ghost',
    type: 'button',
    onclick: async () => {
      const result = await ovl.generateActionItems?.();
      if (result && result.ok === false) showToast(result.error || 'Could not generate action items', 'error');
    },
  }, h('span', { text: 'Generate' }));
  const items = payload.actionItems || [];
  if (!items.length) {
    return [backButton(), generate, h('div', { class: 'empty', text: 'No action items yet. Generate them here or from the menu.' })];
  }
  const list = h('div', { class: 'action-list' });
  for (const item of items) {
    list.appendChild(h('div', { class: 'action-item' },
      h('div', { class: 'action-owner', text: item.owner || 'Unassigned' }),
      h('div', { class: 'action-text', text: item.action }),
      item.due ? h('div', { class: 'action-due', text: `due: ${item.due}` }) : null));
  }
  return [backButton(), generate, list];
}

function historyBody(payload) {
  const sessions = payload.sessions || [];
  if (!sessions.length) return [backButton(), h('div', { class: 'empty', text: 'No saved sessions yet.' })];
  const list = h('div', { class: 'history-list' });
  for (const sess of sessions) {
    const btn = h('button', { class: 'history-item', type: 'button', onclick: () => ovl.loadSession(sess.id) }, h('span', { text: sess.name || sess.id }), h('span', { class: 'history-date', text: new Date(sess.savedAt || 0).toLocaleString() }));
    list.appendChild(btn);
  }
  return [backButton(), list];
}

function renderBody(payload) {
  els.body.replaceChildren();
  let nodes;
  switch (payload.view) {
    case uiLib.PANEL_VIEWS.TRANSCRIPT:
      nodes = transcriptBody(payload);
      break;
    case uiLib.PANEL_VIEWS.STEALTH:
      nodes = stealthBody(payload);
      break;
    case uiLib.PANEL_VIEWS.ANSWER:
    case uiLib.PANEL_VIEWS.WHY:
    case uiLib.PANEL_VIEWS.MORE:
    case uiLib.PANEL_VIEWS.END_CONFIRM:
      nodes = insightCard(payload);
      break;
    case uiLib.PANEL_VIEWS.NOTES:
      nodes = notesBody(payload);
      break;
    case uiLib.PANEL_VIEWS.SETTINGS:
      nodes = settingsBody(payload);
      break;
    case uiLib.PANEL_VIEWS.ACTION_ITEMS:
      nodes = actionItemsBody(payload);
      break;
    case uiLib.PANEL_VIEWS.HISTORY:
      nodes = historyBody(payload);
      break;
    default:
      nodes = insightCard(payload);
      break;
  }
  for (const node of nodes) if (node) els.body.appendChild(node);
}

function renderViewRow(payload) {
  const view = payload.view;
  if (view === uiLib.PANEL_VIEWS.TRANSCRIPT) {
    els.viewLabel.textContent = 'Transcript';
    els.viewStatus.textContent = 'live';
  } else if (view === uiLib.PANEL_VIEWS.SETTINGS) {
    els.viewLabel.textContent = 'Settings';
    els.viewStatus.textContent = 'profile & preferences';
  } else if (view === uiLib.PANEL_VIEWS.STEALTH) {
    els.viewLabel.textContent = 'Live insight';
    els.viewStatus.textContent = 'no focus taken';
  } else {
    els.viewLabel.textContent = 'Live insight';
    els.viewStatus.textContent = payload.listening ? 'listening' : 'idle';
  }
}

function renderFooter(payload) {
  const isTranscript = payload.view === uiLib.PANEL_VIEWS.TRANSCRIPT;
  const entries = (payload.transcript && payload.transcript.entries) || [];
  const currentSpeaker = core.diarize.currentSpeaker(entries);
  const label = currentSpeaker === null
    ? 'listening'
    : `${core.diarize.speakerLabel(currentSpeaker)} · speaking`;

  els.copyChip.hidden = isTranscript;
  if (isTranscript) {
    els.foot.replaceChildren(
      h('span', { class: 'foot-chip' },
        h('span', { class: 'dot' }),
        h('span', { text: label })),
      h('span', { class: 'foot-hint', text: 'Ctrl+⇧+Space hide' }),
    );
    return;
  }

  els.copyLabel.textContent = 'Ctrl+↵ copies';
  els.foot.replaceChildren(els.copyChip, els.footHint);
}

function renderMenu(payload) {
  const open = Boolean(payload.menuOpen);
  els.menu.hidden = !open;
  if (!open) return;

  const items = menuItems();
  els.menu.replaceChildren(...items.map((item) => h('button', {
    class: 'menu-item',
    type: 'button',
    onclick: () => item.run(ovl),
  },
  h('span', { text: item.label }),
  item.key ? h('span', { class: 'menu-key', text: item.key }) : null)));

  const more = document.getElementById('more-btn');
  if (more) {
    const panelRect = els.glass.getBoundingClientRect();
    const buttonRect = more.getBoundingClientRect();
    els.menu.style.right = `${Math.max(6, panelRect.right - buttonRect.right)}px`;
    els.menu.style.bottom = `${Math.max(6, panelRect.bottom - buttonRect.top + 6)}px`;
    els.menu.style.left = 'auto';
    els.menu.style.top = 'auto';
  } else {
    els.menu.style.right = '12px';
    els.menu.style.bottom = '12px';
    els.menu.style.left = 'auto';
    els.menu.style.top = 'auto';
  }
}

function renderEndConfirm(payload) {
  const open = Boolean(payload.endConfirm);
  els.scrim.hidden = !open;
  els.endModal.hidden = !open;
  if (!open) return;
  const copy = uiLib.endConfirmCopy(payload.elapsedSeconds || 0);
  els.endTitle.textContent = copy.title;
  els.endBody.textContent = copy.body;
  els.endConfirm.textContent = copy.confirm;
  els.endCancel.textContent = copy.cancel;
}

function applyState(payload) {
  current = payload;
  renderSession(payload);
  renderParticipants(payload);
  renderHeader(payload);
  renderViewRow(payload);
  renderBody(payload);
  renderFooter(payload);
  renderMenu(payload);
  renderEndConfirm(payload);
  const list = document.getElementById('tr-list');
  if (list) list.scrollTop = list.scrollHeight;
}

/* ----------------------------- actions ----------------------------- */

function showToast(message, kind = 'info') {
  els.toast.textContent = message;
  els.toast.className = `toast show${kind === 'error' ? ' error' : ''}`;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { els.toast.className = 'toast'; }, 3200);
}

async function copyText(text) {
  if (!text) {
    showToast('Nothing to copy yet');
    return;
  }
  await ovl.copy(text);
  showToast('Copied');
}

async function requestAnswer(question) {
  const text = (question ?? els.askInput.value).trim();
  if (!text) return;
  els.askInput.value = '';
  const result = await ovl.ask(text);
  if (!result || !result.ok) showToast(`LLM error: ${result ? result.error : 'unknown'}`, 'error');
}

async function requestVision() {
  const result = await ovl.askVision(els.askInput.value.trim());
  if (!result || !result.ok) showToast(`Vision error: ${result ? result.error : 'unknown'}`, 'error');
}

function wire() {
  els.askbar.addEventListener('submit', (event) => {
    event.preventDefault();
    requestAnswer();
  });

  els.askSpark.addEventListener('click', (event) => {
    event.preventDefault();
    requestVision();
  });

  els.askInput.addEventListener('keydown', (event) => {
    if (event.key === 'Enter' && !event.shiftKey) {
      event.preventDefault();
      requestAnswer();
    }
  });

  els.modeChip.addEventListener('click', () => {
    ovl.cycleMode();
  });

  els.transcriptChip.addEventListener('click', () => {
    const isTranscript = current && current.view === uiLib.PANEL_VIEWS.TRANSCRIPT;
    ovl.setView(isTranscript ? uiLib.PANEL_VIEWS.ANSWER : uiLib.PANEL_VIEWS.TRANSCRIPT);
  });

  els.eyeBtn.addEventListener('click', () => ovl.toggleCapture());
  if (els.settingsBtn) {
    els.settingsBtn.addEventListener('click', () => ovl.setView(uiLib.PANEL_VIEWS.SETTINGS));
  }
  if (els.transcribingBadge) {
    els.transcribingBadge.addEventListener('click', () => ovl.toggleTranscribing());
  }

  els.copyChip.addEventListener('click', () => {
    if (!current) return;
    const text = current.view === uiLib.PANEL_VIEWS.STEALTH
      ? (current.stealth && current.stealth.code) || ''
      : current.answer || '';
    copyText(text);
  });

  els.ctrlMic.addEventListener('click', () => ovl.toggleListening('system'));
  els.ctrlCam.addEventListener('click', () => ovl.toggleCapture());
  els.ctrlEnd.addEventListener('click', () => ovl.requestEnd());
  els.endConfirm.addEventListener('click', () => ovl.confirmEnd());
  els.endCancel.addEventListener('click', () => ovl.cancelEnd());
  els.scrim.addEventListener('click', () => ovl.cancelEnd());

  document.addEventListener('keydown', (event) => {
    const mod = event.ctrlKey || event.metaKey;
    if (event.key === 'Escape') {
      if (current && current.endConfirm) ovl.cancelEnd();
      else if (current && current.menuOpen) ovl.setMenuOpen(false);
      return;
    }
    if (mod && event.key === 'Enter') {
      event.preventDefault();
      els.copyChip.click();
    }
    if (mod && event.shiftKey && event.code === 'Space') {
      event.preventDefault();
      ovl.hideOverlay();
    }
    if (mod && !event.shiftKey && event.key === '\\') {
      event.preventDefault();
      const hidden = current && (current.hidden
        || (core.state && current.state === core.state.STATES.HIDDEN));
      if (hidden) ovl.showOverlay();
      else ovl.hideOverlay();
    }
    if (mod && event.shiftKey && event.key.toLowerCase() === 's') {
      event.preventDefault();
      ovl.toggleListening('shortcut');
    }
    if (current && current.view === uiLib.PANEL_VIEWS.MORE && event.key === 'Tab') {
      event.preventDefault();
      if (typeof ovl.sayNext === 'function') ovl.sayNext();
      else ovl.menuAction('follow-ups');
    }
    if (current && current.view === uiLib.PANEL_VIEWS.MORE && /^[1-9]$/.test(event.key)) {
      const item = menuItems()[Number(event.key) - 1];
      if (item) item.run(ovl);
    }
  });
}

/* ----------------------------- boot ----------------------------- */

const mockParam = new URLSearchParams(window.location.search).get('mock');

if (mockParam) {
  document.body.classList.add('mock');
  const modeParam = new URLSearchParams(window.location.search).get('mode');
  const payload = window.AIMock
    ? window.AIMock.buildMockState(mockParam, modeParam ? { mode: modeParam } : {})
    : null;
  if (payload) applyState(payload);
} else {
  wire();
  ovl.onState(applyState);
  ovl.onToast((payload) => showToast(payload.message, payload.kind));
  ovl.getState().then(applyState);
}

'use strict';

/**
 * External command channel.
 *
 * Electron's globalShortcut API does not work on Wayland, so hotkeys are
 * bound in Hyprland and dispatched to the app through a tiny command file in
 * $XDG_RUNTIME_DIR. This module owns the wire format and is fully testable.
 *
 * Accepted payloads (one JSON object per line):
 *   {"cmd":"toggle-listening"}
 *   {"cmd":"capture","region":"0,0,100,100"}
 *   {"cmd":"ask","text":"what should I say?"}
 */

const COMMANDS = Object.freeze({
  TOGGLE_LISTENING: 'toggle-listening',
  TOGGLE_VISIBILITY: 'toggle-visibility',
  TOGGLE_STEALTH: 'toggle-stealth',
  TOGGLE_PILL: 'toggle-pill',
  HIDE: 'hide',
  SHOW: 'show',
  CAPTURE: 'capture',
  ASK: 'ask',
  TRANSCRIPT: 'transcript',
  STATE: 'state',
  GALLERY: 'gallery',
  QUIT: 'quit',
  CLEAR_CONTEXT: 'clear-context',
});

const COMMAND_LIST = Object.freeze(Object.values(COMMANDS));

const ALIASES = Object.freeze({
  listen: COMMANDS.TOGGLE_LISTENING,
  listening: COMMANDS.TOGGLE_LISTENING,
  mic: COMMANDS.TOGGLE_LISTENING,
  visible: COMMANDS.TOGGLE_VISIBILITY,
  visibility: COMMANDS.TOGGLE_VISIBILITY,
  stealth: COMMANDS.TOGGLE_STEALTH,
  answer: COMMANDS.ASK,
  pill: COMMANDS.TOGGLE_PILL,
  collapse: COMMANDS.TOGGLE_PILL,
  screenshot: COMMANDS.CAPTURE,
  region: COMMANDS.CAPTURE,
  prompt: COMMANDS.ASK,
});

function isCommand(value) {
  return COMMAND_LIST.includes(value);
}

/**
 * Parse a single command line into a normalized command object.
 * Accepts JSON lines and a plain "cmd arg" shorthand.
 * @returns {{cmd:string, text?:string, region?:string}|null}
 */
function parseCommandLine(line) {
  const raw = String(line || '').trim();
  if (!raw) return null;

  if (raw.startsWith('{')) {
    try {
      const parsed = JSON.parse(raw);
      const cmd = normalizeCommand(parsed.cmd);
      if (!cmd) return null;
      const out = { cmd };
      if (typeof parsed.text === 'string') out.text = parsed.text;
      if (typeof parsed.region === 'string') out.region = parsed.region;
      return out;
    } catch {
      return null;
    }
  }

  const [head, ...rest] = raw.split(/\s+/);
  const cmd = normalizeCommand(head);
  if (!cmd) return null;
  const out = { cmd };
  const tail = rest.join(' ').trim();
  if (tail) {
    if (cmd === COMMANDS.ASK) out.text = tail;
    else out.text = tail;
  }
  return out;
}

function normalizeCommand(value) {
  if (typeof value !== 'string') return null;
  const lower = value.trim().toLowerCase();
  if (isCommand(lower)) return lower;
  if (ALIASES[lower]) return ALIASES[lower];
  return null;
}

/**
 * Parse a whole command buffer (may contain several lines).
 */
function parseCommands(buffer) {
  return String(buffer || '')
    .split('\n')
    .map(parseCommandLine)
    .filter(Boolean);
}

/**
 * Build the line payload written by the `ai-overlay-cmd` CLI.
 */
function encodeCommand(cmd, extra = {}) {
  const normalized = normalizeCommand(cmd);
  if (!normalized) throw new TypeError(`unknown command: ${cmd}`);
  return `${JSON.stringify({ cmd: normalized, ...extra })}\n`;
}

module.exports = {
  COMMANDS,
  COMMAND_LIST,
  ALIASES,
  isCommand,
  normalizeCommand,
  parseCommandLine,
  parseCommands,
  encodeCommand,
};

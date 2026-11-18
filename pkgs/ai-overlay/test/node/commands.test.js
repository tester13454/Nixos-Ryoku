'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');

const commands = require('../../app/lib/commands');
const { COMMANDS } = commands;

test('commands: JSON lines parse into normalized commands', () => {
  const parsed = commands.parseCommandLine('{"cmd":"toggle-listening"}');
  assert.deepEqual(parsed, { cmd: COMMANDS.TOGGLE_LISTENING });
});

test('commands: JSON lines carry extra fields', () => {
  const parsed = commands.parseCommandLine('{"cmd":"ask","text":"what next?"}');
  assert.equal(parsed.cmd, COMMANDS.ASK);
  assert.equal(parsed.text, 'what next?');
});

test('commands: malformed JSON is rejected', () => {
  assert.equal(commands.parseCommandLine('{"cmd":'), null);
  assert.equal(commands.parseCommandLine('{not json}'), null);
});

test('commands: plain shorthand is supported', () => {
  assert.equal(commands.parseCommandLine('toggle-listening').cmd, COMMANDS.TOGGLE_LISTENING);
  assert.equal(commands.parseCommandLine('capture').cmd, COMMANDS.CAPTURE);
});

test('commands: aliases resolve', () => {
  assert.equal(commands.parseCommandLine('listen').cmd, COMMANDS.TOGGLE_LISTENING);
  assert.equal(commands.parseCommandLine('screenshot').cmd, COMMANDS.CAPTURE);
  assert.equal(commands.parseCommandLine('collapse').cmd, COMMANDS.TOGGLE_PILL);
  assert.equal(commands.parseCommandLine('answer').cmd, COMMANDS.ASK);
  assert.equal(commands.parseCommandLine('quit').cmd, COMMANDS.QUIT);
  assert.equal(commands.parseCommandLine('clear-context').cmd, COMMANDS.CLEAR_CONTEXT);
});

test('commands: unknown commands are rejected', () => {
  assert.equal(commands.parseCommandLine('rm -rf'), null);
  assert.equal(commands.parseCommandLine('{"cmd":"rm -rf"}'), null);
  assert.equal(commands.parseCommandLine(''), null);
  assert.equal(commands.parseCommandLine(null), null);
});

test('commands: ask shorthand keeps the trailing text', () => {
  const parsed = commands.parseCommandLine('ask what should I say next');
  assert.equal(parsed.cmd, COMMANDS.ASK);
  assert.equal(parsed.text, 'what should I say next');
});

test('commands: a buffer yields every valid command', () => {
  const parsed = commands.parseCommands('{"cmd":"hide"}\ngarbage\n{"cmd":"show"}\n');
  assert.equal(parsed.length, 2);
  assert.equal(parsed[0].cmd, COMMANDS.HIDE);
  assert.equal(parsed[1].cmd, COMMANDS.SHOW);
});

test('commands: encodeCommand produces a parseable line', () => {
  const line = commands.encodeCommand('ask', { text: 'hi' });
  assert.ok(line.endsWith('\n'));
  const parsed = commands.parseCommandLine(line.trim());
  assert.equal(parsed.cmd, COMMANDS.ASK);
  assert.equal(parsed.text, 'hi');
});

test('commands: encodeCommand rejects unknown commands', () => {
  assert.throws(() => commands.encodeCommand('nope'), TypeError);
});

test('commands: normalizeCommand lowercases and trims', () => {
  assert.equal(commands.normalizeCommand('  HIDE '), COMMANDS.HIDE);
  assert.equal(commands.normalizeCommand('  '), null);
  assert.equal(commands.normalizeCommand(42), null);
});

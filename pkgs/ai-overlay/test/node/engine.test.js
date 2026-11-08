'use strict';

/**
 * The engine sidecar protocol, tested without the models.
 *
 * worker.js exposes its command handler and model slots, so the test injects
 * fakes: this checks the wire format, the empty-audio guard and the error
 * path, not the neural networks.
 */

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');

const worker = require('../../app/engine/worker');

function tempWav(bytes = 200) {
  const file = path.join(os.tmpdir(), `ai-overlay-engine-test-${process.pid}.wav`);
  fs.writeFileSync(file, Buffer.alloc(bytes, 1));
  return file;
}

function fakeModels() {
  worker.models.voz = {
    transcribe: async (input) => ({
      text: 'hello there',
      words: [
        { text: 'hello', start: 0.1, end: 0.4 },
        { text: 'there', start: 0.4, end: 0.8 },
      ],
      bytes: input.length,
    }),
  };
  worker.models.who = {
    diarize: async () => ({
      speakerCount: 2,
      turns: [
        { speaker: 0, start: 0, end: 0.5 },
        { speaker: 1, start: 0.5, end: 1 },
      ],
    }),
    dispose() {},
  };
}

test('engine: ping answers without loading a model', async () => {
  const result = await worker.handle({ cmd: 'ping' });
  assert.equal(result.pong, true);
  assert.equal(result.pid, process.pid);
});

test('engine: transcribe returns words, mic words and diarization turns', async () => {
  fakeModels();
  const file = tempWav();
  const result = await worker.handle({ cmd: 'transcribe', system: file, mic: file });
  assert.equal(result.words.length, 2);
  assert.equal(result.micWords.length, 2);
  assert.equal(result.turns.length, 2);
  assert.equal(result.speakerCount, 2);
  assert.equal(result.text, 'hello there');
});

test('engine: transcribe tolerates a missing mic channel', async () => {
  fakeModels();
  const file = tempWav();
  const result = await worker.handle({ cmd: 'transcribe', system: file, mic: null });
  assert.equal(result.words.length, 2);
  assert.deepEqual(result.micWords, []);
});

test('engine: a file too short to be audio is treated as empty', () => {
  const file = tempWav(10);
  assert.equal(worker.readBytes(file), null);
  assert.equal(worker.readBytes('/definitely/not/here.wav'), null);
});

test('engine: a failing model surfaces as a rejected command, not a crash', async () => {
  worker.models.voz = { transcribe: async () => { throw new Error('boom'); } };
  worker.models.who = { diarize: async () => ({ turns: [] }), dispose() {} };
  const file = tempWav();
  await assert.rejects(
    () => worker.handle({ cmd: 'transcribe', system: file, mic: null }),
    /boom/,
  );
});

test('engine: an unknown command rejects with the command name', async () => {
  await assert.rejects(() => worker.handle({ cmd: 'nope' }), /unknown command: nope/);
});

test('engine: a failing diarizer degrades to unlabelled words', async () => {
  worker.models.voz = { transcribe: async () => ({ text: 'x', words: [{ text: 'x', start: 0, end: 0.2 }] }) };
  worker.models.who = { diarize: async () => { throw new Error('no model'); }, dispose() {} };
  const file = tempWav();
  const result = await worker.handle({ cmd: 'transcribe', system: file, mic: null });
  assert.equal(result.words.length, 1);
  assert.deepEqual(result.turns, []);
});

test('engine: enqueue serializes commands so native inference never overlaps', async () => {
  let running = 0;
  let maxRunning = 0;
  const order = [];
  worker.models.voz = {
    transcribe: async () => {
      running += 1;
      maxRunning = Math.max(maxRunning, running);
      await new Promise((resolve) => setTimeout(resolve, 25));
      running -= 1;
      return { text: 'x', words: [{ text: 'x', start: 0, end: 0.2 }] };
    },
  };
  worker.models.who = { diarize: async () => { order.push('diarize'); return { turns: [] }; }, dispose() {} };
  const file = tempWav();
  const results = await Promise.all([
    worker.enqueue({ id: 1, cmd: 'transcribe', system: file, mic: null }),
    worker.enqueue({ id: 2, cmd: 'transcribe', system: file, mic: null }),
    worker.enqueue({ id: 3, cmd: 'transcribe', system: file, mic: null }),
  ]);
  assert.equal(results.length, 3);
  assert.ok(results.every((r) => r.words.length === 1));
  assert.equal(maxRunning, 1, 'transcribe calls must never run concurrently');
  assert.equal(order.length, 3);
});

test('engine: a rejecting command does not break the queue for later commands', async () => {
  worker.models.voz = { transcribe: async () => { throw new Error('boom'); } };
  worker.models.who = { diarize: async () => ({ turns: [] }), dispose() {} };
  const file = tempWav();
  await assert.rejects(() => worker.enqueue({ id: 1, cmd: 'transcribe', system: file, mic: null }), /boom/);
  const pong = await worker.enqueue({ id: 2, cmd: 'ping' });
  assert.equal(pong.pong, true);
});

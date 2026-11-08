'use strict';

/**
 * ai-overlay engine sidecar.
 *
 * Runs outside Electron so the native addons (onnxruntime-node, the LiteRT
 * core Who loads through koffi) never have to match Electron's ABI, and so a
 * model crash cannot take the overlay down with it.
 *
 * Protocol: one JSON object per line on stdin, one per line on stdout.
 *
 *   {"id":1,"cmd":"load"}
 *   {"id":2,"cmd":"transcribe","system":"/tmp/system.wav","mic":"/tmp/mic.wav"}
 *   {"id":3,"cmd":"ping"}
 *
 * Replies:
 *   {"id":2,"ok":true,"result":{"words":[...],"micWords":[...],"turns":[...],"speakerCount":2}}
 *   {"id":2,"ok":false,"error":"..."}
 *   {"event":"progress","model":"voz","fraction":0.42}
 *
 * Words and turns are returned raw; the main process merges them with
 * app/lib/diarize.js so the merge rules stay unit tested.
 */

const fs = require('node:fs');

const models = {
  voz: null,
  who: null,
  loading: null,
};

function emit(message) {
  process.stdout.write(`${JSON.stringify(message)}\n`);
}

async function loadModels() {
  if (models.voz && models.who) return models;
  if (models.loading) return models.loading;

  models.loading = (async () => {
    const vozModule = await import('@desert-ant-labs/voz');
    const ort = await import('onnxruntime-node');
    models.voz = await vozModule.Voz.load({
      ort,
      onProgress: (fraction) => emit({ event: 'progress', model: 'voz', fraction }),
    });
    emit({ event: 'loaded', model: 'voz' });

    const whoModule = await import('@desert-ant-labs/who/native');
    models.who = await whoModule.Who.load();
    emit({ event: 'loaded', model: 'who' });
    return models;
  })();

  return models.loading;
}

function readBytes(file) {
  if (!file) return null;
  try {
    const bytes = fs.readFileSync(file);
    return bytes.length > 44 ? new Uint8Array(bytes) : null;
  } catch {
    return null;
  }
}

async function transcribe({ system, mic }) {
  await loadModels();

  const systemBytes = readBytes(system);
  const micBytes = readBytes(mic);

  const systemResult = systemBytes
    ? await models.voz.transcribe(systemBytes)
    : { words: [] };
  const micResult = micBytes
    ? await models.voz.transcribe(micBytes)
    : { words: [] };

  let diarization = { turns: [], speakerCount: 0 };
  if (systemBytes) {
    try {
      diarization = await models.who.diarize(systemBytes);
    } catch (error) {
      emit({ event: 'warning', message: `diarization failed: ${error.message}` });
    }
  }

  return {
    words: systemResult.words || [],
    micWords: micResult.words || [],
    turns: diarization.turns || [],
    speakerCount: diarization.speakerCount || 0,
    text: systemResult.text || '',
    micText: micResult.text || '',
  };
}

async function handle(message) {
  switch (message.cmd) {
    case 'ping':
      return { pong: true, pid: process.pid };
    case 'load':
      await loadModels();
      return { loaded: true };
    case 'transcribe':
      return transcribe(message);
    default:
      throw new Error(`unknown command: ${message.cmd}`);
  }
}

/**
 * Serial command queue.
 *
 * The native addons (onnxruntime / LiteRT) are NOT safe to call concurrently:
 * parallel `transcribe` calls on the same model instance spawn extra native
 * threads per call and can wedge inference entirely (observed as a worker
 * with 27 leaked threads and ~9 GB of repeated model reads from disk). Every
 * command therefore runs strictly one at a time, in arrival order.
 */
let queue = Promise.resolve();

function enqueue(message) {
  const run = queue.then(() => handle(message));
  // Keep the chain alive even when a command rejects.
  queue = run.catch(() => {});
  return run;
}

let buffer = '';

function startStdin() {
  process.stdin.setEncoding('utf8');
  process.stdin.on('data', (chunk) => {
    buffer += chunk;
    let index;
    while ((index = buffer.indexOf('\n')) >= 0) {
      const line = buffer.slice(0, index).trim();
      buffer = buffer.slice(index + 1);
      if (!line) continue;
      let message;
      try {
        message = JSON.parse(line);
      } catch {
        emit({ ok: false, error: 'bad json' });
        continue;
      }
      enqueue(message)
        .then((result) => emit({ id: message.id, ok: true, result }))
        .catch((error) => emit({ id: message.id, ok: false, error: error.message }));
    }
  });

  process.stdin.on('end', () => {
    try { if (models.who) models.who.dispose(); } catch { /* ignore */ }
    process.exit(0);
  });

  emit({ event: 'ready', pid: process.pid, node: process.version });
}

if (require.main === module) {
  startStdin();
}

module.exports = { models, loadModels, transcribe, handle, enqueue, readBytes, emit };


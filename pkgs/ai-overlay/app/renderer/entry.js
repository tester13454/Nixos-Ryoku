'use strict';

/**
 * Renderer entry bundle. esbuild turns this into renderer/bundle.js so the
 * exact same pure modules used by the unit tests also drive the UI.
 */
const state = require('../lib/state');
const providers = require('../lib/providers');
const transcript = require('../lib/transcript');
const insights = require('../lib/insights');
const format = require('../lib/format');
const prompt = require('../lib/prompt');
const commands = require('../lib/commands');
const diarize = require('../lib/diarize');
const ui = require('../lib/ui');
const mock = require('../lib/mock');

window.AIOverlayCore = {
  state, providers, transcript, insights, format, prompt, commands, diarize, ui, mock,
};
window.AIMock = { buildMockState: mock.buildMockState, SPECIMENS: mock.SPECIMENS };

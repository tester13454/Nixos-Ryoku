'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');

const providers = require('../../app/lib/providers');

test('provider selection prefers Gemini when a key is present', () => {
  const provider = providers.selectProvider({ GEMINI_API_KEY: 'abc' });
  assert.equal(provider.name, 'gemini');
  assert.equal(provider.model, 'gemini-2.0-flash');
  assert.equal(provider.baseUrl, 'https://generativelanguage.googleapis.com/v1beta');
  assert.equal(provider.key, 'abc');
});

test('provider selection falls back to local llama.cpp', () => {
  const provider = providers.selectProvider({});
  assert.equal(provider.name, 'llamacpp');
  assert.equal(provider.model, 'gemma4-e2b');
  assert.equal(provider.baseUrl, 'http://127.0.0.1:8080');
  assert.equal(provider.key, null);
});

test('provider selection treats an empty key as absent', () => {
  const provider = providers.selectProvider({ GEMINI_API_KEY: '', OLLAMA_URL: 'http://box:11434/' });
  assert.equal(provider.name, 'ollama');
  assert.equal(provider.baseUrl, 'http://box:11434');
});

test('provider selection honours model overrides', () => {
  const provider = providers.selectProvider({ GEMINI_API_KEY: 'k', GEMINI_MODEL: 'gemini-2.5-pro' });
  assert.equal(provider.model, 'gemini-2.5-pro');
  const ollama = providers.selectProvider({ OLLAMA_URL: 'http://127.0.0.1:11434', OLLAMA_MODEL: 'qwen2.5' });
  assert.equal(ollama.model, 'qwen2.5');
});

test('gemini request carries the prompt and images as parts', () => {
  const provider = providers.selectProvider({ GEMINI_API_KEY: 'k' });
  const request = providers.buildRequest(provider, 'hello', ['BASE64PNG']);
  assert.equal(request.provider, 'gemini');
  assert.equal(request.method, 'POST');
  assert.equal(request.headers['x-goog-api-key'], 'k');
  assert.equal(request.headers['Content-Type'], 'application/json');
  assert.ok(request.url.endsWith('/models/gemini-2.0-flash:generateContent'));
  assert.equal(request.body.contents[0].role, 'user');
  assert.deepEqual(request.body.contents[0].parts[0], { text: 'hello' });
  assert.deepEqual(request.body.contents[0].parts[1], {
    inline_data: { mime_type: 'image/png', data: 'BASE64PNG' },
  });
});

test('gemini request without images has exactly one part', () => {
  const provider = providers.selectProvider({ GEMINI_API_KEY: 'k' });
  const request = providers.buildRequest(provider, 'hello');
  assert.equal(request.body.contents[0].parts.length, 1);
});

test('ollama request targets /api/chat and uses the configured model', () => {
  const provider = providers.selectProvider({ OLLAMA_URL: 'http://127.0.0.1:11434', OLLAMA_MODEL: 'llama3.2' });
  const request = providers.buildRequest(provider, 'hello');
  assert.equal(request.provider, 'ollama');
  assert.equal(request.url, 'http://127.0.0.1:11434/api/chat');
  assert.equal(request.body.model, 'llama3.2');
  assert.equal(request.body.stream, false);
  assert.deepEqual(request.body.messages, [{ role: 'user', content: 'hello' }]);
  assert.equal(request.body.messages[0].images, undefined);
});

test('ollama vision request attaches images', () => {
  const provider = providers.selectProvider({ OLLAMA_URL: 'http://127.0.0.1:11434' });
  const request = providers.buildRequest(provider, 'describe', ['IMG']);
  assert.deepEqual(request.body.messages[0].images, ['IMG']);
});

test('ollama request strips trailing slashes from the base url', () => {
  const provider = providers.selectProvider({ OLLAMA_URL: 'http://host:1234///' });
  assert.equal(provider.baseUrl, 'http://host:1234');
  const request = providers.buildRequest(provider, 'x');
  assert.equal(request.url, 'http://host:1234/api/chat');
});

test('extractText reads gemini candidates', () => {
  const payload = {
    candidates: [{ content: { parts: [{ text: 'Hello ' }, { text: 'world' }] } }],
  };
  assert.equal(providers.extractText(payload), 'Hello world');
});

test('extractText reads ollama message content', () => {
  assert.equal(providers.extractText({ message: { content: ' hi ' } }), 'hi');
  assert.equal(providers.extractText({ response: 'legacy' }), 'legacy');
});

test('extractText returns empty string for unusable payloads', () => {
  assert.equal(providers.extractText(null), '');
  assert.equal(providers.extractText({}), '');
  assert.equal(providers.extractText({ candidates: [] }), '');
  assert.equal(providers.extractText({ candidates: [{ content: {} }] }), '');
});

test('extractError surfaces provider errors and odd finish reasons', () => {
  assert.equal(providers.extractError({ error: { message: 'quota' } }), 'quota');
  assert.equal(providers.extractError({ error: 'flat' }), 'flat');
  assert.equal(providers.extractError({ detail: 'nope' }), 'nope');
  assert.equal(providers.extractError({ candidates: [{ finishReason: 'SAFETY' }] }), 'provider stopped: SAFETY');
  assert.equal(providers.extractError({ candidates: [{ finishReason: 'STOP' }] }), null);
  assert.equal(providers.extractError({}), null);
});

test('unknown providers are rejected', () => {
  assert.throws(() => providers.buildRequest({ name: 'wat' }, 'x'), TypeError);
});

test('trimTrailingSlash handles junk input', () => {
  assert.equal(providers.trimTrailingSlash(undefined), '');
  assert.equal(providers.trimTrailingSlash('http://a///'), 'http://a');
});

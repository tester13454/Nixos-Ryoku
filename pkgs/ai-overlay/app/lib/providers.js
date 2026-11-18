'use strict';

/**
 * Provider layer: BYOK-first with a fully local Ollama fallback.
 *
 * Priority:
 *   1. Gemini  (GEMINI_API_KEY)      — free tier, vision capable
 *   2. Ollama  (OLLAMA_URL)          — local, $0, optional vision
 *
 * Everything here is pure: request builders return plain objects so tests can
 * assert exact wire formats without touching the network.
 */

const DEFAULTS = Object.freeze({
  geminiModel: 'gemini-2.0-flash',
  llamaCppUrl: 'http://127.0.0.1:8080',
  llamaCppModel: 'gemma4-e2b',
  ollamaUrl: 'http://127.0.0.1:11434',
  ollamaModel: 'llama3.2',
  ollamaVisionModel: 'llava',
  timeoutMs: 120000,
});

function trimTrailingSlash(url) {
  return String(url || '').replace(/\/+$/, '');
}

function envOrDefault(env, key, fallback) {
  const value = env && env[key];
  return value === undefined || value === null || value === '' ? fallback : value;
}

/**
 * Decide which provider to use.
 * @returns {{name:'gemini'|'ollama', model:string, baseUrl:string|null, key:string|null}}
 */
function selectProvider(env = {}) {
  const key = env.GEMINI_API_KEY;
  if (key) {
    return {
      name: 'gemini',
      model: envOrDefault(env, 'GEMINI_MODEL', DEFAULTS.geminiModel),
      baseUrl: 'https://generativelanguage.googleapis.com/v1beta',
      key,
    };
  }
  // llama.cpp is the primary local runtime (OpenAI-compatible endpoint).
  const llamaUrl = env.LLAMA_CPP_URL || env.LLAMA_URL;
  const ollamaUrl = env.OLLAMA_URL;
  if (llamaUrl || !ollamaUrl) {
    return {
      name: 'llamacpp',
      model: envOrDefault(env, 'LLAMA_CPP_MODEL', envOrDefault(env, 'LLAMA_MODEL', DEFAULTS.llamaCppModel)),
      baseUrl: trimTrailingSlash(envOrDefault(env, 'LLAMA_CPP_URL', envOrDefault(env, 'LLAMA_URL', DEFAULTS.llamaCppUrl))),
      key: null,
    };
  }
  return {
    name: 'ollama',
    model: envOrDefault(env, 'OLLAMA_MODEL', DEFAULTS.ollamaModel),
    visionModel: envOrDefault(env, 'OLLAMA_VISION_MODEL', DEFAULTS.ollamaVisionModel),
    baseUrl: trimTrailingSlash(envOrDefault(env, 'OLLAMA_URL', DEFAULTS.ollamaUrl)),
    key: null,
  };
}

/**
 * Build the Gemini generateContent request body.
 * @param {string} prompt
 * @param {string[]|null} images base64 png payloads
 */
function buildGeminiBody(prompt, images = null) {
  const parts = [{ text: String(prompt) }];
  for (const image of images || []) {
    parts.push({ inline_data: { mime_type: 'image/png', data: image } });
  }
  return { contents: [{ role: 'user', parts }] };
}

function buildGeminiRequest(provider, prompt, images = null) {
  const body = buildGeminiBody(prompt, images);
  return {
    provider: 'gemini',
    url: `${provider.baseUrl}/models/${provider.model}:generateContent`,
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      'x-goog-api-key': provider.key,
    },
    body,
  };
}

/**
 * Build the Ollama chat request body.
 */
function buildOllamaBody(prompt, images = null, model = DEFAULTS.ollamaModel) {
  const message = { role: 'user', content: String(prompt) };
  if (images && images.length) message.images = [...images];
  return { model, messages: [message], stream: false };
}

function buildOllamaRequest(provider, prompt, images = null) {
  const model = images && images.length
    ? (provider.visionModel || DEFAULTS.ollamaVisionModel)
    : provider.model;
  return {
    provider: 'ollama',
    url: `${provider.baseUrl}/api/chat`,
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: buildOllamaBody(prompt, images, model),
  };
}

function buildLlamaCppBody(prompt, images = null, model = DEFAULTS.llamaCppModel) {
  const content = images && images.length
    ? [{ type: 'text', text: String(prompt) }].concat((images || []).map((image) => ({
        type: 'image_url',
        image_url: { url: image.startsWith('data:') ? image : `data:image/png;base64,${image}` },
      })))
    : String(prompt);
  // A 2B model rambles and ignores multi-part instructions when decoding is
  // left unconstrained; short deterministic generation keeps answers scannable.
  return {
    model,
    messages: [{ role: 'user', content }],
    stream: false,
    temperature: 0.2,
    max_tokens: 256,
    // Gemma 4 E2B is a thinking model: without this it can spend the whole
    // token budget on reasoning and return an empty answer.
    chat_template_kwargs: { enable_thinking: false },
  };
}

function buildLlamaCppRequest(provider, prompt, images = null) {
  const model = provider.model;
  return {
    provider: 'llamacpp',
    url: `${provider.baseUrl}/v1/chat/completions`,
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: buildLlamaCppBody(prompt, images, model),
  };
}

function buildRequest(provider, prompt, images = null) {
  if (provider.name === 'gemini') return buildGeminiRequest(provider, prompt, images);
  if (provider.name === 'llamacpp') return buildLlamaCppRequest(provider, prompt, images);
  if (provider.name === 'ollama') return buildOllamaRequest(provider, prompt, images);
  throw new TypeError(`unknown provider: ${provider.name}`);
}

/**
 * Extract the assistant text from a provider response body.
 * Handles Gemini's `candidates[].content.parts[].text` and Ollama's
 * `message.content` shapes, plus the `response` field older Ollama builds use.
 */
function extractText(payload) {
  if (!payload || typeof payload !== 'object') return '';
  const text = [];
  if (Array.isArray(payload.candidates) && payload.candidates.length) {
    const parts = payload.candidates[0]?.content?.parts;
    if (Array.isArray(parts)) {
      text.push(parts.map((part) => (part && typeof part.text === 'string' ? part.text : '')).join(''));
    }
  }
  if (Array.isArray(payload.choices) && payload.choices.length) {
    const msg = payload.choices[0]?.message;
    if (msg && typeof msg.content === 'string') text.push(msg.content);
    if (typeof payload.choices[0]?.text === 'string') text.push(payload.choices[0].text);
  }
  if (payload.message && typeof payload.message.content === 'string') text.push(payload.message.content);
  if (typeof payload.response === 'string') text.push(payload.response);
  const answer = text.join('').trim();
  if (answer) return answer;
  // Thinking models may put their answer in reasoning_content when the token
  // budget runs out mid-thought; use it rather than returning a silent empty answer.
  const msg = payload.choices && payload.choices[0] && payload.choices[0].message;
  if (msg && typeof msg.reasoning_content === 'string') return msg.reasoning_content.trim();
  return '';
}

/**
 * Detect a provider-side error payload even when HTTP status was 200.
 */
function extractError(payload) {
  if (!payload || typeof payload !== 'object') return null;
  if (payload.error) {
    const err = payload.error;
    if (typeof err === 'string') return err;
    if (typeof err.message === 'string') return err.message;
  }
  if (typeof payload.detail === 'string') return payload.detail;
  if (Array.isArray(payload.candidates) && payload.candidates.length) {
    const finish = payload.candidates[0]?.finishReason;
    if (finish && finish !== 'STOP') return `provider stopped: ${finish}`;
  }
  return null;
}

module.exports = {
  DEFAULTS,
  trimTrailingSlash,
  selectProvider,
  buildGeminiBody,
  buildGeminiRequest,
  buildLlamaCppBody,
  buildLlamaCppRequest,
  buildOllamaBody,
  buildOllamaRequest,
  buildRequest,
  extractText,
  extractError,
};

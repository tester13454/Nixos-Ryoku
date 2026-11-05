'use strict';

/**
 * Formatting helpers shared by the overlay, pill and gallery surfaces.
 */

/** mm:ss / h:mm:ss formatting for the call timer. */
function formatDuration(totalSeconds) {
  const seconds = Math.max(0, Math.floor(Number(totalSeconds) || 0));
  const h = Math.floor(seconds / 3600);
  const m = Math.floor((seconds % 3600) / 60);
  const s = seconds % 60;
  const pad = (n) => String(n).padStart(2, '0');
  return h > 0 ? `${h}:${pad(m)}:${pad(s)}` : `${pad(m)}:${pad(s)}`;
}

/** "4s ago" style age labels used on insight cards. */
function formatAge(seconds) {
  const value = Math.max(0, Math.floor(Number(seconds) || 0));
  if (value < 60) return `${value}s ago`;
  const m = Math.floor(value / 60);
  if (m < 60) return `${m}m ago`;
  return `${Math.floor(m / 60)}h ago`;
}

/** Human byte size for the capture/status line. */
function formatBytes(bytes) {
  const value = Number(bytes) || 0;
  if (value < 1024) return `${value} B`;
  if (value < 1024 * 1024) return `${(value / 1024).toFixed(1)} KB`;
  return `${(value / (1024 * 1024)).toFixed(1)} MB`;
}

/**
 * Render a waveform sample array into fixed-width bars.
 * Deterministic so snapshots are stable in tests.
 */
function waveformBars(samples, count = 20) {
  const list = Array.isArray(samples) ? samples : [];
  if (list.length === 0) return new Array(count).fill(0.15);
  const bars = [];
  for (let i = 0; i < count; i += 1) {
    const idx = Math.floor((i / count) * list.length);
    const value = Math.abs(Number(list[idx]) || 0);
    bars.push(Math.min(1, Math.max(0.12, value)));
  }
  return bars;
}

/** Clamp a value into [min, max]. */
function clamp(value, min, max) {
  const n = Number(value);
  if (Number.isNaN(n)) return min;
  return Math.min(max, Math.max(min, n));
}

/** Escape a string for safe HTML interpolation. */
function escapeHtml(text) {
  return String(text || '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, "&quot;")
    .replace(/'/g, '&#39;');
}

/** Shorten a string with a trailing ellipsis. */
function truncate(text, max = 120) {
  const value = String(text || '');
  if (value.length <= max) return value;
  return `${value.slice(0, Math.max(0, max - 1)).trimEnd()}…`;
}

module.exports = {
  formatDuration,
  formatAge,
  formatBytes,
  waveformBars,
  clamp,
  escapeHtml,
  truncate,
};

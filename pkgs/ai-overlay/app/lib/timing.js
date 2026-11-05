'use strict';

/**
 * Stage timing instrumentation.
 *
 * Records named stage timings (ms) for a pipeline run and produces a summary
 * with median and p95. Pure, no I/O.
 */

function createRun(id) {
  return { id: id || `run-${Date.now()}`, stages: {}, startedAt: Date.now() };
}

function mark(run, stage, at) {
  if (!run || !stage) return;
  const t = (at === undefined) ? Date.now() : at;
  if (!run.stages[stage]) run.stages[stage] = { start: t, end: null, durationMs: null };
  else run.stages[stage].start = t;
}

function end(run, stage, at) {
  if (!run || !run.stages[stage]) return;
  const t = (at === undefined) ? Date.now() : at;
  run.stages[stage].end = t;
  run.stages[stage].durationMs = t - run.stages[stage].start;
}

function finalize(run) {
  if (!run) return null;
  run.finishedAt = Date.now();
  run.totalMs = run.finishedAt - run.startedAt;
  return {
    id: run.id,
    totalMs: run.totalMs,
    stages: Object.fromEntries(Object.entries(run.stages).map(([k, v]) => [k, v.durationMs])),
  };
}

function median(values) {
  if (!values.length) return null;
  const sorted = [...values].sort((a, b) => a - b);
  const mid = Math.floor(sorted.length / 2);
  if (sorted.length % 2) return sorted[mid];
  return (sorted[mid - 1] + sorted[mid]) / 2;
}

function percentile(values, p) {
  if (!values.length) return null;
  const sorted = [...values].sort((a, b) => a - b);
  const idx = Math.min(sorted.length - 1, Math.ceil((p / 100) * sorted.length) - 1);
  return sorted[Math.max(0, idx)];
}

function summarize(runs, stage) {
  const vals = runs.map((r) => (r.stages && r.stages[stage])).filter((v) => Number.isFinite(v));
  return {
    stage,
    n: vals.length,
    median: median(vals),
    p95: percentile(vals, 95),
    min: vals.length ? Math.min(...vals) : null,
    max: vals.length ? Math.max(...vals) : null,
  };
}

module.exports = { createRun, mark, end, finalize, median, percentile, summarize };

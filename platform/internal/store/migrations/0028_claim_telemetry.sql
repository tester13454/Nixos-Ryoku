-- Claim telemetry for macro-pattern anomaly detection.
--
-- The coin_ledger records successes only, daily_earn_caps carries no event
-- times, and Linkvertise failures/burns previously went to stdout alone --
-- so a rigid 90-day farming cadence was invisible to SQL. This table is the
-- queryable attempt log: every claim decision point (started, landed,
-- challenged, completed, rejected, burned, expired) writes one row with the
-- outcome and the hashed network identifier, never a raw IP.
--
-- Retention: 90 days. Unlike every table before it, this one ships its
-- sweep with it: SweepClaimTelemetry deletes rows older than the TTL and
-- is called by the background jobs, so the table cannot grow unbounded.
CREATE TABLE IF NOT EXISTS user_claim_telemetry (
    id          BIGSERIAL PRIMARY KEY,
    user_id     UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    flow        TEXT NOT NULL,
    outcome     TEXT NOT NULL,
    reason      TEXT NOT NULL DEFAULT '',
    ip_hash     VARCHAR(64) NOT NULL DEFAULT '',
    session_ref TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Per-user 24h/14d/90d cadence scans: interval stddev and timestamp
-- entropy over one index range.
CREATE INDEX IF NOT EXISTS user_claim_telemetry_user_time_idx
    ON user_claim_telemetry (user_id, created_at DESC);

-- Nightly cross-user sweep: farm-wide correlation over the window.
CREATE INDEX IF NOT EXISTS user_claim_telemetry_flow_outcome_time_idx
    ON user_claim_telemetry (flow, outcome, created_at DESC);

-- Success-cadence joins that previously seq-scanned.
CREATE INDEX IF NOT EXISTS coin_ledger_created_idx
    ON coin_ledger (created_at DESC);

CREATE INDEX IF NOT EXISTS linkvertise_sessions_user_created_idx
    ON linkvertise_sessions (user_id, created_at DESC);

CREATE INDEX IF NOT EXISTS checkpoint_attempts_user_created_idx
    ON checkpoint_attempts (user_id, created_at DESC);

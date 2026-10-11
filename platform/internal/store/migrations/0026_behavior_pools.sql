-- Behavior pools (v2026.4): K-anonymity aggregates for analytics.
--
-- Invariant enforced by what is ABSENT, not by access control: there is no
-- user_id column, no contribution mapping, and no path from a pool row back
-- to the accounts that contributed to it. Pooling is irreversible by
-- construction; the Privacy Policy's aggregate-pool sections describe this
-- table. Clusters below the K threshold (10) are dropped in Go before any
-- write, so the database can only ever hold pools that met it.
CREATE TABLE IF NOT EXISTS behavior_pools (
    cluster_key  VARCHAR(64) NOT NULL,
    bucket       TEXT NOT NULL,
    window_start DATE NOT NULL,
    k            INT NOT NULL CHECK (k >= 10),
    ghosts       INT NOT NULL DEFAULT 0,
    metrics      JSONB NOT NULL DEFAULT '{}',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (cluster_key, window_start)
);

CREATE INDEX IF NOT EXISTS idx_behavior_pools_window
    ON behavior_pools(window_start);

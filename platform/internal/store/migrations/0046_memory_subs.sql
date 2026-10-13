-- Monthly memory subscription state (50MB free, 6 coins / 50MB / 30d).
--
-- One row per over-quota account; free accounts have no row at all.
-- active_until: paid-through instant (rolling 30d from first charge).
-- grace_since: when the current unpaid stretch started (NULL = paid).
-- prompt_earn: billing prompt owed (balance < price at last sweep).
-- The sweeper owns these transitions; the write gate only reads.
CREATE TABLE IF NOT EXISTS memory_overage_subs (
    user_id      UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    active_until TIMESTAMPTZ NOT NULL,
    grace_since  TIMESTAMPTZ,
    prompt_earn  BOOLEAN NOT NULL DEFAULT FALSE,
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

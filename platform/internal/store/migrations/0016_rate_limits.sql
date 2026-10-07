-- Per-user, per-day allowances for rate-limited actions.
--
-- Import and provider fetches were authenticated but unthrottled, so one
-- account could pull an unbounded number of cards: a cost to us, a way to fill
-- the catalog with copies, and a lever for pulling provider APIs hard enough to
-- get the whole deployment blocked.
--
-- The counter and its cap live in one statement so concurrent requests cannot
-- both observe used < limit.
CREATE TABLE IF NOT EXISTS rate_limits (
    user_id   UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    day       DATE NOT NULL,
    bucket    TEXT NOT NULL,
    used      INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (user_id, day, bucket)
);

CREATE INDEX IF NOT EXISTS rate_limits_day_idx ON rate_limits (day);

-- Proof-of-work challenge for Linkvertise sessions (anti-bypass done by us).
-- The challenge nonce is issued when the browser lands on the callback; the
-- completion POST must present a counter that satisfies the difficulty.
-- Nullable so pre-existing rows need no backfill.

ALTER TABLE linkvertise_sessions
    ADD COLUMN IF NOT EXISTS pow_nonce TEXT,
    ADD COLUMN IF NOT EXISTS pow_issued_at TIMESTAMPTZ;

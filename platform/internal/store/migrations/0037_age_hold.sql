-- Escalated underage hold (18+ enforcement).
--
-- age_hold is harsher than coin_earning_blocked and milder than
-- suspended: earning AND bot creation freeze, sessions/chat/appeals
-- stay open so the monitor has behavior to judge. A hold always pairs
-- with an age_watchlist row (the heavy monitor's roster) and an
-- age_hold review copy (the reviewer's starting context).
ALTER TABLE users
    ADD COLUMN IF NOT EXISTS age_hold BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS age_hold_since TIMESTAMPTZ;
CREATE INDEX IF NOT EXISTS idx_users_age_hold ON users (age_hold, age_hold_since)
    WHERE age_hold;

-- age_watchlist is the heavy monitor's roster: accounts under escalated
-- observation get larger samples, every-pass scoring, and session /
-- device / IP change alerts. Removed on release or ban -- it is a
-- roster, not a sentence.
CREATE TABLE IF NOT EXISTS age_watchlist (
    user_id     UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    reason      TEXT NOT NULL,
    level       INT NOT NULL DEFAULT 1,
    since       TIMESTAMPTZ NOT NULL DEFAULT now()
);

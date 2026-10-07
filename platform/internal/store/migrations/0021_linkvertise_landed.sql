-- First-return + attempt budget for Linkvertise sessions (adblock/dwell exploit fix).
--
-- lv_landed_at records the first callback hit carrying a live session token:
-- completion requires both session age AND landing age, so re-clicking
-- "get access" restarts both clocks instead of shortcutting the wait.
-- pow_attempts bounds counter-grinding against the completion endpoint.
-- Nullable / defaulted so pre-existing rows need no backfill.

ALTER TABLE linkvertise_sessions
    ADD COLUMN IF NOT EXISTS lv_landed_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS pow_attempts INT NOT NULL DEFAULT 0;

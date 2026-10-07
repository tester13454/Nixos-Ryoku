-- Phase 1: close the coin-minting holes, and add the ownership/character
-- scaffolding the import pipeline needs.
--
-- Note on access control: conversations and messages are deliberately *not*
-- protected by row-level security here. The Python memory worker connects as
-- the same role and reads them without any per-request session setting, so RLS
-- would silently hide every conversation from it. Ownership is enforced in the
-- store methods (ConversationForUser / MessagesForUser), where a missed filter
-- is a visible test failure rather than invisible data loss.

-- --- Coin earn caps ---------------------------------------------------------
-- daily_streaks already existed but was never read, so `source: streak` was a
-- request-repeating mint button. Claims are made atomic against `claimed`
-- rather than check-then-write, which would race under concurrency.
CREATE TABLE IF NOT EXISTS daily_earn_caps (
    user_id     UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    day         DATE NOT NULL,
    source      TEXT NOT NULL,
    claims      INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (user_id, day, source)
);

-- daily_streaks shipped in 0001 with `day DATE PRIMARY KEY` -- a primary key on
-- the day alone, which allows exactly one streak row per day for the whole
-- installation. Two users claiming on the same day collided on that key and
-- every later claim 500'd. The intended scope is (user_id, day).
--
-- There can be at most one row per day already, so no duplicate (user_id, day)
-- pairs can exist and this is a safe drop-then-add.
ALTER TABLE daily_streaks DROP CONSTRAINT IF EXISTS daily_streaks_pkey;
ALTER TABLE daily_streaks ADD PRIMARY KEY (user_id, day);

-- --- Characters: ownership and import provenance ----------------------------
-- The table predated any Go code and was empty. Per-user ownership is what
-- makes `character_id` safe to accept from a client: without it one user can
-- address another user's character, and their conversations with it.
ALTER TABLE characters
    ADD COLUMN IF NOT EXISTS user_id      UUID REFERENCES users(id) ON DELETE CASCADE,
    ADD COLUMN IF NOT EXISTS owner_source TEXT NOT NULL DEFAULT 'third_party',
    ADD COLUMN IF NOT EXISTS lorebook     TEXT NOT NULL DEFAULT '',
    -- Stable digest of the source card, so re-importing the same card is a
    -- no-op rather than a duplicate. Seeded cards have no hash.
    ADD COLUMN IF NOT EXISTS content_hash TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS updated_at   TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS imported_at  TIMESTAMPTZ;

CREATE UNIQUE INDEX IF NOT EXISTS characters_user_hash
    ON characters (user_id, content_hash)
    WHERE content_hash <> '';

CREATE INDEX IF NOT EXISTS characters_user_idx ON characters (user_id);

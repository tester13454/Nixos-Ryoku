-- Alternate AI responses ("variants") for one turn.
--
-- Re-rolling a reply must not overwrite it. Chat assistants keep every take and
-- let the reader step between them, so the transcript keeps exactly one
-- *visible* row per turn and the rest sit beside it:
--
--   * `variant_group` ties the takes of one turn together. NULL means the row
--     was never re-rolled and is a plain, unique message.
--   * `superseded_at` marks a take that has been replaced. Superseded rows stay
--     in the table -- they are real spent generations and remain billable
--     history -- but every transcript read filters them out, so the reply the
--     reader sees is the only one that counts.
--
-- Filtering rather than deleting is what makes switching back possible, and it
-- also keeps generation history honest: `ChannelMessages` excludes superseded
-- rows, so a re-roll is generated against the conversation as it stood before
-- the turn instead of being primed by the take it is replacing.
--
-- No constraint forces one active row per group. That is enforced in the
-- transaction that swaps them, because a partial unique index would also have
-- to forbid superseded rows being re-activated one at a time.
ALTER TABLE messages
    ADD COLUMN IF NOT EXISTS variant_group TEXT,
    ADD COLUMN IF NOT EXISTS superseded_at TIMESTAMPTZ;

CREATE INDEX IF NOT EXISTS messages_variant_group_idx
    ON messages (conversation_id, variant_group, created_at)
    WHERE variant_group IS NOT NULL AND deleted_at IS NULL;
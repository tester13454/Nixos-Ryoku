-- Storyline lineage and the engagement signals behind recommendations.
--
-- Two related additions, landed together because the "for you" feed and the
-- chat list both need to treat a character as something you can have several
-- relationships with at once.
--
-- LINEAGE
--
-- A character can carry many independent storylines. A soft reset starts a
-- fresh one at first_mes; a branch replays history up to a chosen message and
-- then diverges. Both are ordinary conversations that point back at where they
-- came from, so the chat list can group them without a second table.
--
-- ON DELETE SET NULL rather than CASCADE: deleting one storyline must not take
-- its siblings down with it. The children simply become roots, which is
-- exactly what they already were in effect.
ALTER TABLE conversations
    ADD COLUMN IF NOT EXISTS parent_conversation_id UUID REFERENCES conversations(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS branch_root_id UUID REFERENCES conversations(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS branched_at_message_id UUID,
    ADD COLUMN IF NOT EXISTS branch_label TEXT NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS conversations_parent_idx ON conversations(parent_conversation_id);
CREATE INDEX IF NOT EXISTS conversations_root_idx ON conversations(branch_root_id);
-- Grouping the chat list by character is the common read now that a character
-- can own several conversations.
CREATE INDEX IF NOT EXISTS conversations_character_idx
    ON conversations(user_id, character_id, updated_at DESC);

-- ENGAGEMENT
--
-- Raw events, kept rather than folded straight into a score. Ranking that
-- cannot be re-tuned from history is a guess dressed as a feature, and the
-- interesting part of this data is the distribution of dwell times, which only
-- exists if the raw rows are still around.
--
-- active_ms is sessionized active time, not wall time: the client stops
-- counting when the tab is hidden and when the user goes idle. Time spent
-- leaving a tab open on a chat nobody is reading is not interest.
--
-- conversation_id and character_id are deliberately plain text with no foreign
-- key. A telemetry row is not worth failing over: the client speaks in protocol
-- channel ids, so a referential mismatch would reject an entire batch and lose
-- every other signal in it. Losing one dwell measurement is cheap; losing the
-- whole batch is not. The affinity table below is what actually needs integrity.
CREATE TABLE IF NOT EXISTS engagement_events (
    id              BIGSERIAL PRIMARY KEY,
    user_id         UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind            TEXT NOT NULL,
    character_id    TEXT,
    conversation_id TEXT,
    card_id         TEXT NOT NULL DEFAULT '',
    creator         TEXT NOT NULL DEFAULT '',
    tags            TEXT[] NOT NULL DEFAULT '{}',
    active_ms       INTEGER NOT NULL DEFAULT 0,
    meta            JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS engagement_user_time_idx ON engagement_events(user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS engagement_user_kind_idx ON engagement_events(user_id, kind, created_at DESC);
CREATE INDEX IF NOT EXISTS engagement_character_idx
    ON engagement_events(user_id, character_id) WHERE character_id IS NOT NULL;

-- Materialized affinity, keyed by what was liked rather than by the item, so a
-- card nobody has seen can still surface through its tags and creator.
CREATE TABLE IF NOT EXISTS affinity_scores (
    user_id     UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    key         TEXT NOT NULL,
    affinity    DOUBLE PRECISION NOT NULL DEFAULT 0,
    impressions INTEGER NOT NULL DEFAULT 0,
    skips       INTEGER NOT NULL DEFAULT 0,
    engaged_ms  BIGINT NOT NULL DEFAULT 0,
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, key)
);

CREATE INDEX IF NOT EXISTS affinity_rank_idx ON affinity_scores(user_id, affinity DESC);

-- How much of the feed this user has already been served, which is what lets
-- exploration back off once someone has seen plenty.
CREATE TABLE IF NOT EXISTS recommendation_state (
    user_id        UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    served_count   INTEGER NOT NULL DEFAULT 0,
    last_served_at TIMESTAMPTZ,
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
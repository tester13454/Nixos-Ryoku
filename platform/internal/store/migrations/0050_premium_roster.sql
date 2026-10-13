-- Premium roster: priority queue, Discover boosts, group capacity.
--
-- priority_turns: metered fast-lane turns (buy 10, consumed one per
-- busy-hour turn). The monthly priority_queue entitlement bypasses
-- the meter entirely.
CREATE TABLE IF NOT EXISTS priority_turns (
    user_id UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    turns   INT NOT NULL DEFAULT 0 CHECK (turns >= 0),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Discover featured placement: boosted characters order first in the
-- public catalog while the boost is live. One boost window per
-- character (renewing extends). Purchased by the character's owner.
-- (No partial index on now(): it is STABLE, not IMMUTABLE, and index
-- predicates demand IMMUTABLE. The catalog query filters boost_until
-- directly; the index just keeps the small boosted set findable.)
ALTER TABLE characters ADD COLUMN IF NOT EXISTS boost_until TIMESTAMPTZ;
CREATE INDEX IF NOT EXISTS idx_characters_boost
    ON characters (boost_until) WHERE boost_until IS NOT NULL;

CREATE TABLE IF NOT EXISTS character_boosts (
    character_id TEXT PRIMARY KEY REFERENCES characters(id) ON DELETE CASCADE,
    until_ts     TIMESTAMPTZ NOT NULL,
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Group member capacity beyond the free cap (4). Stackable purchases
-- add +2 members each, hard-capped at +6 (10 members total) so a
-- group cannot grow unbounded.
ALTER TABLE users ADD COLUMN IF NOT EXISTS group_capacity_bonus INT NOT NULL DEFAULT 0;

-- Consume one metered priority turn. Returns TRUE when a turn was
-- available and consumed; FALSE when the user has none (the caller
-- then applies the non-priority path).
CREATE OR REPLACE FUNCTION consume_priority_turn(p_user UUID)
RETURNS BOOLEAN LANGUAGE sql AS $$
    UPDATE priority_turns SET turns = turns - 1, updated_at = now()
     WHERE user_id = p_user AND turns > 0
    RETURNING TRUE
$$;

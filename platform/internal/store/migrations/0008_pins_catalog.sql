-- Pinned messages, pinned memories, message provenance, and public catalog
-- visibility.
--
-- Pins are kept separate by layer because a chat message and a memory card are
-- different objects with different lifecycles:
--
-- * A chat pin preserves one transcript row in place. It is never promoted to a
--   memory automatically, and it does not participate in slot supersession.
-- * A memory pin marks an L2/L3 card as intentionally retained. Superseded
--   inactive rows are historical audit trail, never pinned surfaces.
-- * A memory card can carry the message it was saved from, so pinned memory
--   can jump back to its source without stuffing transcript text into the card.
--
-- Catalog visibility is explicit and closed by default. `characters` rows are
-- private user data unless `visibility = 'public'` and `discoverable` is true.
-- The public route must enforce both conditions; a single-column shortcut is
-- how a filtering bug silently publishes private cards.
ALTER TABLE memory_cards
    ADD COLUMN IF NOT EXISTS pinned BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS pinned_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS source_message_id UUID REFERENCES messages(id) ON DELETE SET NULL;

CREATE INDEX IF NOT EXISTS memory_cards_pinned_idx
    ON memory_cards (user_id, pinned, updated_at DESC)
    WHERE is_active AND pinned;

ALTER TABLE characters
    ADD COLUMN IF NOT EXISTS visibility TEXT NOT NULL DEFAULT 'private'
        CHECK (visibility IN ('private', 'unlisted', 'public')),
    ADD COLUMN IF NOT EXISTS discoverable BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS discovery_state TEXT NOT NULL DEFAULT 'draft'
        CHECK (discovery_state IN ('draft', 'approved', 'rejected')),
    ADD COLUMN IF NOT EXISTS sample_prompts TEXT[] NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS use_count BIGINT NOT NULL DEFAULT 0 CHECK (use_count >= 0);

CREATE INDEX IF NOT EXISTS characters_public_idx
    ON characters (discoverable, discovery_state, visibility);

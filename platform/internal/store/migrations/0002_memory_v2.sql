-- Gap 2 + gap 1 support: bi-temporal ledger, canonical slots, embeddings,
-- and an extraction watermark so conversations are re-processed as they grow.

-- pgvector is packaged for PostgreSQL 17 in this nixpkgs, so semantic
-- retrieval is available. It is deliberately NOT used for supersede
-- detection: cosine similarity cannot separate a contradiction from a
-- restatement (contradictions are more embedding-similar to the original
-- than paraphrases are). Supersession is deterministic; vectors are for
-- retrieval only.
--
-- pgvector is not a `trusted` extension, so this role cannot install it.
-- NixOS provisions it as the superuser in postStart; IF NOT EXISTS then
-- short-circuits on existence and skips the privilege check.
CREATE EXTENSION IF NOT EXISTS vector;

-- --- Bi-temporal memory ledger ---------------------------------------------
-- Facts are retired, never deleted: valid_to is stamped and superseded_by_id
-- links to the replacement, so "as of" queries stay reconstructable.
ALTER TABLE memory_cards
    ADD COLUMN IF NOT EXISTS valid_from   TIMESTAMPTZ NOT NULL DEFAULT now(),
    ADD COLUMN IF NOT EXISTS valid_to     TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS superseded_by UUID REFERENCES memory_cards(id),
    ADD COLUMN IF NOT EXISTS slot_key     TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS object_key   TEXT NOT NULL DEFAULT '',
    -- Whether several values may be active in this slot at once. Carried as a
    -- column rather than inferred from the slot string, because the marker
    -- lives in the relation half ("alex|multi:studies"), which no simple
    -- prefix match can see.
    ADD COLUMN IF NOT EXISTS multi_valued BOOLEAN NOT NULL DEFAULT false;

-- The deterministic invariant: at most one active value per slot.
-- Partial unique index enforces it in the database, not in application code,
-- so a buggy or racing writer cannot leave two contradictory active facts.
--
-- Two scoping details matter:
--   * The scope matches the worker's lookup scope (user + character + slot):
--     two characters may each hold "alex lives in X" without contradicting.
--     character_id is nullable and NULLs compare as distinct in a unique
--     index, so it is coalesced to keep the invariant real there too.
--   * Multi-valued slots are excluded via the multi_valued flag. "alex studies
--     dolphins" and "alex studies whales" are both true and are both meant to
--     stay active, which would violate the index.
CREATE UNIQUE INDEX IF NOT EXISTS memory_cards_slot_active
    ON memory_cards (user_id, coalesce(character_id, ''), slot_key)
    WHERE is_active AND slot_key <> '' AND NOT multi_valued;

CREATE INDEX IF NOT EXISTS memory_cards_slot_idx
    ON memory_cards (user_id, coalesce(character_id, ''), slot_key);

-- --- Extraction watermark (gap 3) ------------------------------------------
-- Conversations are re-processed as they grow instead of exactly once.
CREATE TABLE IF NOT EXISTS memory_state (
    conversation_id   UUID PRIMARY KEY REFERENCES conversations(id) ON DELETE CASCADE,
    processed_messages INTEGER NOT NULL DEFAULT 0,
    last_message_id   UUID,
    last_run_at       TIMESTAMPTZ,
    runs              INTEGER NOT NULL DEFAULT 0
);

-- --- Semantic retrieval (WS3 vector RAG over memory cards) ------------------
CREATE TABLE IF NOT EXISTS memory_embeddings (
    card_id    UUID PRIMARY KEY REFERENCES memory_cards(id) ON DELETE CASCADE,
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    embedding  vector(768),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- HNSW gives sub-linear nearest-neighbour search over the embeddings.
CREATE INDEX IF NOT EXISTS memory_embeddings_hnsw
    ON memory_embeddings USING hnsw (embedding vector_cosine_ops);

-- Retrieval is always scoped per user; a user-scoped index keeps the
-- filter inside the search rather than as a post-filter.
CREATE INDEX IF NOT EXISTS memory_embeddings_user_idx
    ON memory_embeddings (user_id);
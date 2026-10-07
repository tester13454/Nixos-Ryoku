-- Schema for the character platform. Money is integer minor units (BIGINT);
-- the ledger is append-only. See internal/domain for type definitions.

CREATE TABLE IF NOT EXISTS users (
    id             UUID PRIMARY KEY,
    email          TEXT NOT NULL UNIQUE,
    display_name   TEXT NOT NULL,
    password_hash  TEXT NOT NULL,
    tier           TEXT NOT NULL DEFAULT 'free',
    coins          BIGINT NOT NULL DEFAULT 0 CHECK (coins >= 0),
    geo_tier       TEXT NOT NULL DEFAULT 'B',
    store_country  TEXT NOT NULL DEFAULT '',
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Session tokens are opaque HMAC tokens; only their hash is stored so a
-- database leak cannot be replayed against the API.
CREATE TABLE IF NOT EXISTS sessions (
    token_hash  TEXT PRIMARY KEY,
    user_id     UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at  TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS sessions_user_idx ON sessions(user_id);
CREATE INDEX IF NOT EXISTS sessions_expiry_idx ON sessions(expires_at);

CREATE TABLE IF NOT EXISTS characters (
    id             TEXT PRIMARY KEY,
    name           TEXT NOT NULL,
    creator        TEXT NOT NULL DEFAULT '',
    description    TEXT NOT NULL DEFAULT '',
    personality    TEXT NOT NULL DEFAULT '',
    scenario       TEXT NOT NULL DEFAULT '',
    first_mes      TEXT NOT NULL DEFAULT '',
    tags           TEXT[] NOT NULL DEFAULT '{}',
    avatar_url     TEXT NOT NULL DEFAULT '',
    content_rating TEXT NOT NULL DEFAULT 'unknown',
    source         TEXT NOT NULL DEFAULT 'third_party',
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS characters_tags_idx ON characters USING GIN (tags);

CREATE TABLE IF NOT EXISTS conversations (
    id            UUID PRIMARY KEY,
    user_id       UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    character_id  TEXT REFERENCES characters(id) ON DELETE SET NULL,
    title         TEXT NOT NULL DEFAULT 'New chat',
    model         TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS conversations_user_idx ON conversations(user_id, updated_at DESC);

CREATE TABLE IF NOT EXISTS messages (
    id              UUID PRIMARY KEY,
    conversation_id UUID NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    role            TEXT NOT NULL,
    content         TEXT NOT NULL,
    model           TEXT NOT NULL DEFAULT '',
    input_tokens    INTEGER NOT NULL DEFAULT 0,
    output_tokens   INTEGER NOT NULL DEFAULT 0,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS messages_conversation_idx ON messages(conversation_id, created_at);

-- Append-only coin ledger (WS4). Never UPDATE or DELETE: corrections are
-- new compensating rows so history stays auditable.
CREATE TABLE IF NOT EXISTS coin_ledger (
    id          BIGSERIAL PRIMARY KEY,
    user_id     UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    delta       BIGINT NOT NULL,
    balance     BIGINT NOT NULL,
    reason      TEXT NOT NULL,
    source      TEXT NOT NULL,
    geo_tier    TEXT NOT NULL,
    multiplier  DOUBLE PRECISION NOT NULL DEFAULT 1.0,
    ref_id      TEXT,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS coin_ledger_user_idx ON coin_ledger(user_id, created_at DESC);

-- Idempotency for ad rewards: one credit per rewarded-view token (WS4 §3).
CREATE TABLE IF NOT EXISTS ad_rewards (
    token       TEXT PRIMARY KEY,
    user_id     UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    coins       BIGINT NOT NULL,
    network     TEXT NOT NULL DEFAULT 'mock',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS daily_usage (
    user_id          UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    day              DATE NOT NULL,
    turns_used       INTEGER NOT NULL DEFAULT 0,
    heavy_turns_used INTEGER NOT NULL DEFAULT 0,
    checkpoints_seen INTEGER NOT NULL DEFAULT 0,
    session_budget   INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (user_id, day)
);

CREATE TABLE IF NOT EXISTS daily_streaks (
    user_id      UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    day          DATE NOT NULL,
    claimed      BOOLEAN NOT NULL DEFAULT false,
    -- Scoped per user per day. A primary key on `day` alone would allow only one
    -- streak row per day for the entire installation, so the second user to
    -- claim would collide on the key.
    PRIMARY KEY (user_id, day)
);

-- L2/L3 memory nodes (WS2). Superseded facts stay as rows with
-- is_active=false so history and audit remain intact.
CREATE TABLE IF NOT EXISTS memory_cards (
    id              UUID PRIMARY KEY,
    user_id         UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    character_id    TEXT REFERENCES characters(id) ON DELETE CASCADE,
    conversation_id UUID REFERENCES conversations(id) ON DELETE CASCADE,
    layer           TEXT NOT NULL,
    kind            TEXT NOT NULL,
    subject         TEXT NOT NULL DEFAULT '',
    predicate       TEXT NOT NULL DEFAULT '',
    object          TEXT NOT NULL DEFAULT '',
    content         TEXT NOT NULL,
    confidence      DOUBLE PRECISION NOT NULL DEFAULT 0.5,
    is_active       BOOLEAN NOT NULL DEFAULT true,
    supersedes_id   UUID REFERENCES memory_cards(id) ON DELETE SET NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS memory_cards_user_idx ON memory_cards(user_id, character_id, is_active);

-- NOTE: pgvector-backed retrieval for L3 semantic recall (WS2/WS3) is NOT
-- created here. This nixpkgs has no packaged pgvector for PostgreSQL 17, and
-- the embedding table is unused until the memory worker lands. When you add
-- pgvector, re-add:
--   CREATE EXTENSION IF NOT EXISTS vector;
--   CREATE TABLE memory_embeddings (... embedding vector(768) ...);

-- Quiet-hours / community pool ledger (WS9).
CREATE TABLE IF NOT EXISTS pool_ledger (
    id          BIGSERIAL PRIMARY KEY,
    direction   TEXT NOT NULL,
    source      TEXT NOT NULL,
    amount      BIGINT NOT NULL,
    memo        TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Export/deletion audit for GDPR/CCPA requests (WS8).
CREATE TABLE IF NOT EXISTS data_requests (
    id          UUID PRIMARY KEY,
    user_id     UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind        TEXT NOT NULL,
    status      TEXT NOT NULL DEFAULT 'queued',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    completed_at TIMESTAMPTZ
);
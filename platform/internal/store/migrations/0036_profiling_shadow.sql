-- Profiling engine + Laya shadow log.
--
-- relation_shadow is the eval set for the Laya decision sidecar: every
-- row records what the deterministic heuristic (relations.py) assigned
-- and what Laya answered for the same predicate. Laya never writes
-- memory; this table is the only thing it influences, and promotion to
-- primary requires beating the heuristic on these rows first.
CREATE TABLE IF NOT EXISTS relation_shadow (
    id           BIGSERIAL PRIMARY KEY,
    predicate    TEXT NOT NULL,
    heuristic_slot TEXT NOT NULL,
    laya_slot    TEXT NOT NULL DEFAULT '',
    laya_confidence DOUBLE PRECISION NOT NULL DEFAULT 0,
    agree        BOOLEAN NOT NULL DEFAULT FALSE,
    observed_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_relation_shadow_observed ON relation_shadow (observed_at);
CREATE INDEX IF NOT EXISTS idx_relation_shadow_agree ON relation_shadow (agree, observed_at);

-- account_profiles holds the longitudinal profiling engine's per-account
-- feature vector (time-decayed, JSONB). Unlike abuse_flags (flat 14-day
-- observations), a profile is a baseline: extractors update it, heads
-- read it, and the feedback loop tunes it. No raw text is stored here --
-- only counts, bands, and histograms.
CREATE TABLE IF NOT EXISTS account_profiles (
    user_id     UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    features    JSONB NOT NULL DEFAULT '{}',
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- author_similarity caches pairwise same-author scores between accounts
-- (cosine over classify-sidecar embeddings of recent user messages).
-- Pair order is canonical (a < b) so each pair has exactly one row.
-- Scores decay: rows older than 30 days are re-computed, never trusted.
CREATE TABLE IF NOT EXISTS author_similarity (
    a           UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    b           UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    score       DOUBLE PRECISION NOT NULL,
    computed_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (a, b),
    CHECK (a < b)
);
CREATE INDEX IF NOT EXISTS idx_author_similarity_computed ON author_similarity (computed_at);

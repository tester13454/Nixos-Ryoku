-- Enforcement pipeline v2: deep flagging, cases, waves.
--
-- Layer 1 stores FLAGS, never actions: an abuse_flags row is an
-- observation, not a verdict. Layer 2 (nightly scoring job in Go)
-- aggregates flags into cases; Layer 3 (wave executor) suspends whole
-- case rosters on a delayed schedule. enforcement_log is the Art. 22
-- receipt: every automated enforcement action records the wave, the
-- reasons, and the families that built the score.
CREATE TABLE IF NOT EXISTS abuse_flags (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id     UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    family      TEXT NOT NULL,          -- device|attestation|velocity|economic|behavioral|content
    kind        TEXT NOT NULL,          -- family-specific signal name
    weight      SMALLINT NOT NULL,
    evidence    JSONB NOT NULL DEFAULT '{}',
    observed_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_abuse_flags_user
    ON abuse_flags(user_id, observed_at);
CREATE INDEX IF NOT EXISTS idx_abuse_flags_family
    ON abuse_flags(family, observed_at);

CREATE TABLE IF NOT EXISTS enforcement_cases (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    status      TEXT NOT NULL DEFAULT 'gathering',  -- gathering|scheduled|executed|cancelled
    score_peak  INT NOT NULL DEFAULT 0,
    opened_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    closed_at   TIMESTAMPTZ
);

CREATE TABLE IF NOT EXISTS enforcement_case_members (
    case_id       UUID NOT NULL REFERENCES enforcement_cases(id),
    user_id       UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    joined_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    score_at_join INT NOT NULL,
    families      TEXT[] NOT NULL DEFAULT '{}',
    PRIMARY KEY (case_id, user_id)
);

CREATE TABLE IF NOT EXISTS enforcement_waves (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    opened_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    fires_at     TIMESTAMPTZ NOT NULL,
    status       TEXT NOT NULL DEFAULT 'open',  -- open|executed|cancelled
    executed_at  TIMESTAMPTZ,
    banned_count INT
);

CREATE TABLE IF NOT EXISTS enforcement_log (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    wave_id    UUID REFERENCES enforcement_waves(id),
    user_id    UUID REFERENCES users(id) ON DELETE SET NULL,
    action     TEXT NOT NULL,               -- suspended|would_suspend|linked_sweep|flag
    reasons    JSONB NOT NULL DEFAULT '{}',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_enforcement_log_user
    ON enforcement_log(user_id, created_at);

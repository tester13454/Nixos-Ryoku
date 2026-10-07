-- Linkvertise free coins sessions (WS4/WS8 extension)
-- Tracks user sessions for Linkvertise rewarded link flow with Anubis anti-bot protection

CREATE TABLE IF NOT EXISTS linkvertise_sessions (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id         UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    coin_amount     INT NOT NULL,
    coin_pack_id    TEXT NOT NULL,
    lv_link_id      TEXT NOT NULL,
    session_token   TEXT NOT NULL UNIQUE,
    hmac_signature  TEXT NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at      TIMESTAMPTZ NOT NULL,
    completed_at    TIMESTAMPTZ,
    ip_address      INET,
    user_agent      TEXT,
    anubis_verified BOOLEAN NOT NULL DEFAULT FALSE
);

CREATE INDEX IF NOT EXISTS idx_linkvertise_sessions_user ON linkvertise_sessions(user_id);
CREATE INDEX IF NOT EXISTS idx_linkvertise_sessions_token ON linkvertise_sessions(session_token);
CREATE INDEX IF NOT EXISTS idx_linkvertise_sessions_expires ON linkvertise_sessions(expires_at);

-- Rate limiting table for Linkvertise sessions
CREATE TABLE IF NOT EXISTS linkvertise_rate_limits (
    user_id       UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    window_start  TIMESTAMPTZ NOT NULL,
    request_count INT NOT NULL DEFAULT 0,
    PRIMARY KEY (user_id, window_start)
);
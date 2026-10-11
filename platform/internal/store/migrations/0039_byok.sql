-- BYOK: user-supplied OpenAI-compatible keys + 50-coin monthly unlock.
--
-- user_provider_keys stores the key ENCRYPTED AT REST (server-secret
-- XChaCha20-Poly1305). The key never returns after PUT (write-only),
-- never enters logs or the process environment, and is wiped on
-- DELETE. endpoint is the OpenAI-compatible base URL the user owns.
CREATE TABLE IF NOT EXISTS user_provider_keys (
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    provider   TEXT NOT NULL DEFAULT 'openai-compatible',
    endpoint   TEXT NOT NULL,
    enc_key    BYTEA NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, provider)
);

-- byok_month entitlement: 50-coin debits stamp a 30-day window; the
-- newest active window wins. The coin ledger stays the audit trail
-- (source=byok_month rows); this table is the derived current state
-- so the gate reads one row instead of scanning the ledger per turn.
CREATE TABLE IF NOT EXISTS byok_entitlements (
    user_id     UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    active_until TIMESTAMPTZ NOT NULL,
    granted_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

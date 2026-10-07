-- Onboarding attestation (account-farming defense).
--
-- New accounts start with coin_earning_blocked = TRUE (set explicitly by the
-- registration handlers, not by the column default, so seed/test inserts and
-- pre-existing rows stay open). A clean attestation clears it.
-- registration_ip_hash is HMAC(ip, token-secret || YYYY-MM-DD): rotated
-- daily with nothing stored, and the raw IP never touches the disk.

ALTER TABLE users
    ADD COLUMN IF NOT EXISTS coin_earning_blocked BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS risk_score SMALLINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS attestation_flags JSONB NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS registration_ip_hash VARCHAR(64);

CREATE INDEX IF NOT EXISTS idx_users_reg_ip_created
    ON users(registration_ip_hash, created_at);

CREATE TABLE IF NOT EXISTS onboarding_attestation_logs (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id     UUID REFERENCES users(id) ON DELETE CASCADE,
    ip_hash     VARCHAR(64) NOT NULL,
    cpu_time_ms INT NOT NULL,
    hw_concurrency INT NOT NULL,
    canvas_hash VARCHAR(64),
    risk_score  SMALLINT NOT NULL,
    failed_checks TEXT[] NOT NULL DEFAULT '{}',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_attest_canvas_created
    ON onboarding_attestation_logs(canvas_hash, created_at);

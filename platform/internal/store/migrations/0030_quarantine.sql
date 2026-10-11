-- Secondary-device access gate: quarantine rows for logins from unseen
-- devices on distinct subnets (marketplace / proxy-farming handoff
-- defense).
--
-- Sessions stay opaque and stateless: the session row is minted normally
-- and this table carries the restriction. A `pending` row for the
-- session's token hash is what the auth middleware reads; release marks
-- the row (never deletes it -- the row is the audit trail of what was
-- inspected and decided), and a held inspection feeds the wave pipeline
-- through abuse_flags like every other signal.
--
-- Subnet and IP columns hold salted hashes only (monthly salt for
-- subnets, daily for IPs, computed at login). Raw addresses never touch
-- this table; user_agent is product metadata, not identity.
CREATE TABLE IF NOT EXISTS device_quarantine (
    id                 BIGSERIAL PRIMARY KEY,
    user_id            UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    session_token_hash TEXT NOT NULL UNIQUE,
    device_hash        TEXT NOT NULL DEFAULT '',
    subnet_hash        VARCHAR(64) NOT NULL DEFAULT '',
    ip_hash            VARCHAR(64) NOT NULL DEFAULT '',
    user_agent         TEXT NOT NULL DEFAULT '',
    -- Coarse device class labels ({gpu, screen, cores}, same buckets as
    -- the stable hash, minus the hash), for the Tier-1 handoff delta.
    -- Empty when the login carried no device payload.
    device_buckets     JSONB NOT NULL DEFAULT '{}',
    status             TEXT NOT NULL DEFAULT 'pending',
    inspector          JSONB NOT NULL DEFAULT '{}',
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    inspected_at       TIMESTAMPTZ
);

-- Worker sweep: pending rows oldest first.
CREATE INDEX IF NOT EXISTS device_quarantine_pending_idx
    ON device_quarantine (status, created_at)
    WHERE status = 'pending';

-- Seen-subnet history: recent rows for one account.
CREATE INDEX IF NOT EXISTS device_quarantine_user_time_idx
    ON device_quarantine (user_id, created_at DESC);

-- Subnet-velocity: distinct accounts per subnet hash in a window.
CREATE INDEX IF NOT EXISTS device_quarantine_subnet_time_idx
    ON device_quarantine (subnet_hash, created_at DESC);

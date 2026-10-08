-- Account strikes, appeals, and suspension (anti-farming enforcement).
--
-- Strikes live in the main database, not the devices one: enforcement
-- reads them on hot paths (login, register) where a cross-database join
-- is unavailable by design. The devices database holds only opaque
-- hashes; the *meaning* (who is struck, who is banned) stays here.

ALTER TABLE users
    ADD COLUMN IF NOT EXISTS suspended BOOLEAN NOT NULL DEFAULT FALSE;

-- Strike log. Corroborated strikes (currently: 3) suspend the account.
-- Dry-run mode records without executing; see SuspendDryRun.
CREATE TABLE IF NOT EXISTS account_strikes (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    reason     TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_account_strikes_user
    ON account_strikes(user_id, created_at);

-- Appeal queue. There is no admin UI; appeals are drained by hand
-- (UPDATE users SET suspended = false ... + status='granted'). The row
-- is the receipt that a human looked.
CREATE TABLE IF NOT EXISTS account_appeals (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    status     TEXT NOT NULL DEFAULT 'open',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_account_appeals_user
    ON account_appeals(user_id, created_at);

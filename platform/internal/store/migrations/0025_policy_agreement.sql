-- Policy agreement audit trail (ToS/Privacy/AUP gate).
--
-- NULL means the account predates the gate and is treated as accepted
-- under the prior terms; only new agreements write rows. Never backfilled:
-- a timestamp must mean someone actually clicked, or the audit trail is
-- fiction.
ALTER TABLE users
    ADD COLUMN IF NOT EXISTS tos_agreed_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS policy_version TEXT;

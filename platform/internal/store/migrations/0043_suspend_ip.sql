-- Suspend-time IP tracking for grant reversals.
--
-- suspendAccount bans the peer IP hash, but grant only knew the
-- registration hash and attestation-logged hashes: a peer IP that
-- matched neither lingered banned after a successful appeal. The
-- suspend path now records its hash here; grant unbans and clears it.
ALTER TABLE users ADD COLUMN IF NOT EXISTS suspended_ip_hash TEXT NOT NULL DEFAULT '';

-- Premium entitlements (style packs and future coin-sink features).
--
-- One row per (user, feature). Monthly features carry expires_at and
-- are renewed by re-purchase; one-time features leave it NULL and are
-- owned forever. meta carries per-feature payload (e.g. the active
-- style pack id). The premium gate reads this table; the purchase
-- route writes it inside the same coin-debit pattern as BYOK.
CREATE TABLE IF NOT EXISTS user_entitlements (
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    feature    TEXT NOT NULL,
    granted_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at TIMESTAMPTZ,
    meta       JSONB NOT NULL DEFAULT '{}',
    PRIMARY KEY (user_id, feature)
);
CREATE INDEX IF NOT EXISTS idx_user_entitlements_expiry
    ON user_entitlements (user_id, expires_at);

-- The account's active steering pack. Empty = the house default.
-- Owned packs are tracked in user_entitlements ('style_pack:<id>');
-- this column is the selector, set only after the entitlement check.
ALTER TABLE users ADD COLUMN IF NOT EXISTS style_pack TEXT NOT NULL DEFAULT '';

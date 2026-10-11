-- Email verification: proving control of the account address.
--
-- Addresses are self-asserted at registration (shape check only), so
-- nothing may be *sent* to one until the owner proves receipt. The
-- appeal-outcome mailer gates on email_verified_at for exactly this
-- reason: verdicts must not go to typos, strangers, or throwaways.
--
-- Tokens store hashes only (same pattern as sessions): a table read
-- must never yield a usable confirmation link. Single-use via
-- delete-on-verify; expiry bounds the window.
ALTER TABLE users
    ADD COLUMN IF NOT EXISTS email_verified_at TIMESTAMPTZ;

CREATE TABLE IF NOT EXISTS email_verify_tokens (
    token_hash TEXT PRIMARY KEY,
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS email_verify_tokens_user_idx
    ON email_verify_tokens(user_id);
CREATE INDEX IF NOT EXISTS email_verify_tokens_expiry_idx
    ON email_verify_tokens(expires_at);

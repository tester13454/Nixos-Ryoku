-- Consent and age fields (plan WS8 §2).
--
-- The plan requires four things to be recorded on every account rather than
-- inferred: whether the owner agreed to their chats and ratings being used to
-- improve models, which version of that notice they agreed to, their region,
-- and that they are an adult.
--
-- These are deliberately columns on the account and not a settings blob, so a
-- data request can join on them without parsing JSON, and so withdrawing consent
-- is a single indexed write that cannot leave a stale copy behind.
--
-- consent_version matters because the notice can change. "Agreed" without
-- knowing to which wording is not consent, and an account that never agreed
-- keeps consent_training false and consent_version NULL.
ALTER TABLE users
    ADD COLUMN IF NOT EXISTS consent_training    BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS consent_version     TEXT,
    ADD COLUMN IF NOT EXISTS consent_at         TIMESTAMPTZ,
    -- NOT NULL: region is scanned into a plain string on every read, and a
    -- nullable column that reads NULL turns into a scan error on the first
    -- existing row rather than an empty value.
    ADD COLUMN IF NOT EXISTS region              TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS age_verified        BOOLEAN NOT NULL DEFAULT false;

-- Withdrawal has to be unambiguous: consent_at is cleared along with the flag so
-- a withdrawn account has no timestamp suggesting a live agreement.
COMMENT ON COLUMN users.consent_training IS
    'Owner agreed that de-identified chats and ratings may be used to improve models. False by default and never set implicitly.';
COMMENT ON COLUMN users.consent_version IS
    'Which version of the consent notice was agreed to. NULL when never agreed.';
COMMENT ON COLUMN users.age_verified IS
    'Owner confirmed they are an adult. The plan excludes under-18 accounts from training data entirely.';

-- Ban-reason tags + express-appeal routing columns.
--
-- Every suspension now carries a machine-readable reason code (set at
-- the suspendAccount choke point, cleared on grant), so the appeal
-- system can route each ban to the correct flow instead of treating
-- every ban as an identical human-queue item. Free-text reasons stay
-- where they are; the code is the router, not a replacement.
ALTER TABLE users ADD COLUMN IF NOT EXISTS ban_reason_code TEXT;
ALTER TABLE users ADD COLUMN IF NOT EXISTS ban_reason_detail JSONB NOT NULL DEFAULT '{}';
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'users_ban_reason_code_check'
    ) THEN
        ALTER TABLE users ADD CONSTRAINT users_ban_reason_code_check
            CHECK (ban_reason_code IS NULL OR ban_reason_code IN
                ('minor','spam','fraud','evasion','harassment','automation','other'));
    END IF;
END $$;
CREATE INDEX IF NOT EXISTS idx_users_ban_reason_code
    ON users (ban_reason_code) WHERE ban_reason_code IS NOT NULL;

-- Appeal routing: which flow owns this appeal, the machine-readable
-- reason it was filed under, step state for express flows, and the
-- automated verdict (model scores + margins) for audit. Existing rows
-- stay human-lane: express is opt-in per new appeal only.
ALTER TABLE account_appeals ADD COLUMN IF NOT EXISTS reason_code TEXT;
ALTER TABLE account_appeals ADD COLUMN IF NOT EXISTS flow TEXT NOT NULL DEFAULT 'human';
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'account_appeals_flow_check'
    ) THEN
        ALTER TABLE account_appeals ADD CONSTRAINT account_appeals_flow_check
            CHECK (flow IN ('express','human'));
    END IF;
END $$;
ALTER TABLE account_appeals ADD COLUMN IF NOT EXISTS flow_state JSONB NOT NULL DEFAULT '{}';
ALTER TABLE account_appeals ADD COLUMN IF NOT EXISTS auto_verdict JSONB;

-- Backfill currently-suspended accounts from their latest strike: an
-- underage strike means a minor ban, anything else (or no strikes)
-- lands on 'other' for a reviewer to correct. Conservative on purpose:
-- a wrong 'minor' would open an age-assurance flow that doesn't apply.
UPDATE users u SET ban_reason_code = (
    SELECT CASE WHEN s.reason ILIKE '%underage%' OR s.reason ILIKE '%age_hold%'
        THEN 'minor' ELSE 'other' END
    FROM account_strikes s
    WHERE s.user_id = u.id
    ORDER BY s.created_at DESC LIMIT 1
) WHERE u.suspended AND u.ban_reason_code IS NULL;

-- Open appeals inherit the account's backfilled code.
UPDATE account_appeals a SET reason_code = u.ban_reason_code
FROM users u
WHERE a.user_id = u.id AND a.status = 'open'
  AND a.reason_code IS NULL AND u.ban_reason_code IS NOT NULL;

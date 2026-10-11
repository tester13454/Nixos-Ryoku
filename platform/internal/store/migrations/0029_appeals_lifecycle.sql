-- Appeal lifecycle: reviewer roles, reviewable appeal states, and the
-- references that tie an appeal to the wave/case that caused it.
--
-- The appeal queue existed as open-only rows drained by hand. Enforcement
-- day one needs more: a reviewer role that can grant or deny, terminal
-- appeal states with reviewer attribution, and a link from each appeal to
-- the enforcement wave/case under review, so a grant knows what to undo.

-- Reviewer role. Plain accounts stay 'user'; operators promote reviewers
-- with an explicit UPDATE, never through any signup path.
ALTER TABLE users
    ADD COLUMN IF NOT EXISTS role TEXT NOT NULL DEFAULT 'user';

-- Appeal states grow from open-only to a lifecycle. The CHECK is
-- drop-then-add so re-applying this migration is a no-op.
ALTER TABLE account_appeals
    ADD COLUMN IF NOT EXISTS reviewed_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS reviewed_by UUID REFERENCES users(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS review_reason TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS wave_id UUID REFERENCES enforcement_waves(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS case_id UUID REFERENCES enforcement_cases(id) ON DELETE SET NULL;

ALTER TABLE account_appeals DROP CONSTRAINT IF EXISTS account_appeals_status_check;
ALTER TABLE account_appeals ADD CONSTRAINT account_appeals_status_check
    CHECK (status IN ('open', 'granted', 'denied'));

-- One open appeal per account: re-filing while one is open returns the
-- existing row (see RecordAppeal), and the database now enforces it too.
CREATE UNIQUE INDEX IF NOT EXISTS account_appeals_one_open
    ON account_appeals (user_id)
    WHERE status = 'open';

CREATE INDEX IF NOT EXISTS idx_account_appeals_status
    ON account_appeals (status, created_at DESC);

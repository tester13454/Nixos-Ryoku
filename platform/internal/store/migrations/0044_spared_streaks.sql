-- Per-user spare streaks for the persistent-linkage escalation.
--
-- spared_count on enforcement_case_members resets every wave because
-- CompleteWave closes processed cases: a streak keyed per case-member
-- row can never reach PersistentSpareStreak=3. This table tracks the
-- streak per account across waves (reset on suspension), which is what
-- the escalation rule always meant.
CREATE TABLE IF NOT EXISTS spared_streaks (
    user_id    UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    streak     INT NOT NULL DEFAULT 0 CHECK (streak >= 0),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

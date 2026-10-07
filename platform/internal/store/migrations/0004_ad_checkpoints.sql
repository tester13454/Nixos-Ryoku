-- Phase 5: a real ad checkpoint object.
--
-- Previously the only trace of an ad was `needs_ad`, an advisory boolean in
-- the completion response, and `checkpoints_seen`, a counter written once and
-- never read by any decision. Nothing recorded that a checkpoint was *due*,
-- nothing correlated a presented checkpoint with the reward it granted, and
-- nothing stopped a client from replaying one.
--
-- Design notes for reviewers:
--   * ONE impression per checkpoint. The unique key on (checkpoint_id) is what
--     enforces "one ad break is one billable impression"; it is not left to the
--     client. Reporting more impressions than ads served is invalid traffic.
--   * The reward is ours, not the network's. Completing a checkpoint grants
--     coins and session budget; it never emits an ad-network event.
--   * Grading is recorded, not trusted: watch_ms and focus_ratio come from the
--     client, so they are stored with the raw values and the verdict so the
--     numbers can be audited later.

CREATE TABLE IF NOT EXISTS ad_checkpoints (
    id            UUID PRIMARY KEY,
    user_id       UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    -- due_at is when the checkpoint became payable; a checkpoint is issued for
    -- a turn count, so this is bookkeeping rather than a promise to show an ad
    -- at a wall-clock time.
    due_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    state         TEXT NOT NULL DEFAULT 'due'
                  CHECK (state IN ('due','completed','expired','skipped')),
    reward_coins  BIGINT NOT NULL DEFAULT 0,
    reward_turns  INTEGER NOT NULL DEFAULT 0,
    completed_at  TIMESTAMPTZ,
    network       TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS ad_checkpoints_due_idx
    ON ad_checkpoints (user_id, state, due_at DESC);

-- At most one live checkpoint per user: a client cannot bank several and
-- complete them later to mint a burst of rewards.
CREATE UNIQUE INDEX IF NOT EXISTS ad_checkpoints_one_live
    ON ad_checkpoints (user_id)
    WHERE state = 'due';

-- One impression per checkpoint, full stop.
CREATE TABLE IF NOT EXISTS ad_impressions (
    checkpoint_id UUID PRIMARY KEY REFERENCES ad_checkpoints(id) ON DELETE CASCADE,
    user_id       UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    network       TEXT NOT NULL DEFAULT '',
    creative_id   TEXT NOT NULL DEFAULT '',
    -- 0-1 fraction of the ad's pixels in an in-focus tab, per MRC viewability.
    viewable_ratio REAL NOT NULL DEFAULT 0,
    -- Continuous seconds the ad met the viewability threshold (MRC requires 1).
    viewable_seconds INTEGER NOT NULL DEFAULT 0,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Grading evidence for a completion attempt. Kept separate from the impression
-- so a failed attempt can be recorded without implying a billable view.
CREATE TABLE IF NOT EXISTS checkpoint_attempts (
    id            UUID PRIMARY KEY,
    checkpoint_id UUID NOT NULL REFERENCES ad_checkpoints(id) ON DELETE CASCADE,
    user_id       UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    -- Client-reported presence signals. Untrusted; stored for auditing.
    watch_ms      INTEGER NOT NULL DEFAULT 0,
    focus_ratio   REAL NOT NULL DEFAULT 0,
    tab_visible   BOOLEAN NOT NULL DEFAULT false,
    -- Server verdict.
    graded        BOOLEAN NOT NULL DEFAULT false,
    grade_reason  TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS checkpoint_attempts_idx
    ON checkpoint_attempts (checkpoint_id, created_at DESC);

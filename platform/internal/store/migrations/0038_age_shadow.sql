-- Shadow-mode laya-age verdicts.
--
-- The shadow classifier scores recent chatter LOG-ONLY: the Go writer
-- has no flags.Emitter handle (code-level no-enforcement guarantee),
-- so no row here can become a flag, a case, or a suspension. Rows
-- feed the weekly label join (reviewer verdicts, appeals, holds) that
-- builds the promotion dossier.
CREATE TABLE IF NOT EXISTS age_shadow_verdicts (
    id           BIGSERIAL PRIMARY KEY,
    user_id      UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    verdict      TEXT NOT NULL CHECK (verdict IN ('BAN','HOLD','SAFE','ERROR')),
    p_speaker_role DOUBLE PRECISION NOT NULL DEFAULT 0,
    p_states_own_age DOUBLE PRECISION NOT NULL DEFAULT 0,
    p_adult_evidence DOUBLE PRECISION NOT NULL DEFAULT 0,
    reasons      JSONB NOT NULL DEFAULT '[]',
    model        TEXT NOT NULL,
    rung0_score  INT NOT NULL DEFAULT 0,
    classified_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_age_shadow_user ON age_shadow_verdicts (user_id, classified_at DESC);
CREATE INDEX IF NOT EXISTS idx_age_shadow_time ON age_shadow_verdicts (classified_at);
-- One verdict per account per day keeps the pass from hot-looping
-- the same actives; re-scores land as new rows only after the window.
-- The date bucket lives in its own column: an expression index over
-- classified_at::date is rejected (cast is not IMMUTABLE across
-- timestamptz settings), so the writer stamps classified_day instead.
ALTER TABLE age_shadow_verdicts
    ADD COLUMN IF NOT EXISTS classified_day DATE NOT NULL DEFAULT now()::date;
CREATE UNIQUE INDEX IF NOT EXISTS uq_age_shadow_daily
    ON age_shadow_verdicts (user_id, classified_day);

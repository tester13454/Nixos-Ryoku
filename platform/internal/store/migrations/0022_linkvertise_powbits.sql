-- Per-session proof-of-work difficulty (adaptive anti-bypass).
-- Fast landings (callback hit seconds after start = adblock instant-pass
-- signature) earn expensive challenges; normal landings keep base cost.
-- DEFAULT 0 = fall back to configured base bits (pre-existing rows).

ALTER TABLE linkvertise_sessions
    ADD COLUMN IF NOT EXISTS pow_bits INT NOT NULL DEFAULT 0;

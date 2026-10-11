-- TLS fingerprints on quarantine rows (marketplace-handoff Tier 1).
--
-- JA3 (numeric code points) and JA4_a (anonymized: SNI presence only,
-- never the hostname) are corroborating signals, never verdicts. Empty
-- for plaintext loopback logins and for handshakes that never reached
-- the app's own TLS termination (edge proxies terminate first): absent
-- data abstains, it never accuses.
ALTER TABLE device_quarantine
    ADD COLUMN IF NOT EXISTS tls_ja3 TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS tls_ja4 TEXT NOT NULL DEFAULT '';

-- Cross-account JA4 counting for the graph tier. JA4 collides across
-- identical browser builds by design, so this index serves
-- corroboration queries, never a block list.
CREATE INDEX IF NOT EXISTS device_quarantine_ja4_time_idx
    ON device_quarantine (tls_ja4, created_at DESC);

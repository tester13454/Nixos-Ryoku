-- Mail outbox: durable, retryable sending for account-address mail.
--
-- Appeal verdicts (and email-verification links) are queued here, never
-- sent inline from request handlers: SMTP is slow and fallible, and a
-- verdict must survive a dead mailer. The sender worker owns delivery;
-- rows are the audit trail either way. Payloads carry rendered bodies
-- so a retry sends exactly what the first attempt would have.
CREATE TABLE IF NOT EXISTS mail_outbox (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    to_email     TEXT NOT NULL,
    template     TEXT NOT NULL,
    subject      TEXT NOT NULL DEFAULT '',
    body         TEXT NOT NULL DEFAULT '',
    status       TEXT NOT NULL DEFAULT 'queued',
    attempts     INTEGER NOT NULL DEFAULT 0,
    next_retry_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_error   TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    sent_at      TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS mail_outbox_due_idx
    ON mail_outbox (status, next_retry_at)
    WHERE status IN ('queued', 'retry');

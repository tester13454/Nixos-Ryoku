-- Security audit stream for Aegis.
--
-- The platform already records operator actions in enforcement_log, but that
-- trail is written by application code: a handler that forgets to call the
-- helper leaves no trace, and a compromised process can omit it. This table is
-- the second, mechanical witness. Triggers mirror security-relevant row changes
-- (accounts, sessions, enforcement, quarantine, entitlements, coins, strikes)
-- into one append-only stream that the off-host Aegis watcher tails over the
-- local socket. Nothing here is authoritative on its own; Aegis correlates it
-- with kernel/journal evidence.
--
-- Detail never carries secrets or raw identifiers: changed-field names and
-- coarse outcomes only. Password hashes, session token hashes, emails and raw
-- IPs are deliberately excluded.

CREATE TABLE IF NOT EXISTS security_audit (
    id         BIGSERIAL PRIMARY KEY,
    ts         TIMESTAMPTZ NOT NULL DEFAULT now(),
    actor_id   TEXT NOT NULL DEFAULT '',
    actor_role TEXT NOT NULL DEFAULT '',
    action     TEXT NOT NULL,
    target     TEXT NOT NULL DEFAULT '',
    outcome    TEXT NOT NULL DEFAULT 'success',
    detail     JSONB NOT NULL DEFAULT '{}'::jsonb
);

CREATE INDEX IF NOT EXISTS idx_security_audit_ts ON security_audit (ts);
CREATE INDEX IF NOT EXISTS idx_security_audit_action ON security_audit (action, ts);
CREATE INDEX IF NOT EXISTS idx_security_audit_actor ON security_audit (actor_id, ts);

-- Append-only: even the owning application role cannot rewrite history through
-- this table. A superuser still can, which is why the watcher is off-host and
-- the sensor chain is signed.
CREATE OR REPLACE FUNCTION aegis_security_audit_immutable()
RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'security_audit is append-only';
END;
$$;

DROP TRIGGER IF EXISTS security_audit_immutable ON security_audit;
CREATE TRIGGER security_audit_immutable
    BEFORE UPDATE OR DELETE ON security_audit
    FOR EACH ROW EXECUTE FUNCTION aegis_security_audit_immutable();

-- One generic mirror. The application may set aegis.actor_id / aegis.actor_role
-- for the current transaction (SET LOCAL); otherwise the actor is empty and the
-- watcher correlates the event by entity instead.
CREATE OR REPLACE FUNCTION aegis_security_audit()
RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    actor  TEXT := coalesce(current_setting('aegis.actor_id', true), '');
    role   TEXT := coalesce(current_setting('aegis.actor_role', true), '');
    act    TEXT := '';
    tgt    TEXT := '';
    out    TEXT := 'success';
    det    JSONB := '{}'::jsonb;
    newr   JSONB;
    oldr   JSONB;
BEGIN
    IF TG_OP <> 'DELETE' THEN
        newr := to_jsonb(NEW);
    END IF;
    IF TG_OP <> 'INSERT' THEN
        oldr := to_jsonb(OLD);
    END IF;

    IF TG_TABLE_NAME = 'users' THEN
        tgt := coalesce(newr ->> 'id', oldr ->> 'id', '');
        IF TG_OP = 'INSERT' THEN
            act := 'user.create';
        ELSIF TG_OP = 'DELETE' THEN
            act := 'user.delete';
        ELSE
            act := 'user.update';
            IF oldr ->> 'role' IS DISTINCT FROM newr ->> 'role' THEN
                det := det || jsonb_build_object('role_changed', true, 'role', newr ->> 'role');
            END IF;
            IF oldr ->> 'suspended' IS DISTINCT FROM newr ->> 'suspended' THEN
                det := det || jsonb_build_object('suspended', newr ->> 'suspended');
            END IF;
            IF oldr ->> 'password_hash' IS DISTINCT FROM newr ->> 'password_hash' THEN
                det := det || jsonb_build_object('password_changed', true);
            END IF;
            IF oldr ->> 'email' IS DISTINCT FROM newr ->> 'email' THEN
                det := det || jsonb_build_object('email_changed', true);
            END IF;
            IF oldr ->> 'is_test' IS DISTINCT FROM newr ->> 'is_test' THEN
                det := det || jsonb_build_object('is_test', newr ->> 'is_test');
            END IF;
            IF oldr ->> 'coins' IS DISTINCT FROM newr ->> 'coins' THEN
                det := det || jsonb_build_object('coins_changed', true);
            END IF;
            -- Only emit when something security-relevant actually moved.
            IF det = '{}'::jsonb THEN
                RETURN coalesce(NEW, OLD);
            END IF;
        END IF;
    ELSIF TG_TABLE_NAME = 'sessions' THEN
        tgt := coalesce(newr ->> 'user_id', oldr ->> 'user_id', '');
        act := CASE WHEN TG_OP = 'INSERT' THEN 'auth.session_create'
                    WHEN TG_OP = 'DELETE' THEN 'auth.session_delete'
                    ELSE 'auth.session_update' END;
    ELSIF TG_TABLE_NAME = 'enforcement_log' THEN
        tgt := coalesce(newr ->> 'user_id', oldr ->> 'user_id', '');
        act := 'enforcement.' || coalesce(newr ->> 'action', oldr ->> 'action', 'unknown');
        IF TG_OP = 'INSERT' AND newr ? 'reasons' THEN
            det := jsonb_build_object(
                'operator', newr #> '{reasons,operator}',
                'reason', left(coalesce(newr #>> '{reasons,reason}', ''), 256)
            );
            IF det ->> 'operator' IS NOT NULL THEN
                actor := det ->> 'operator';
            END IF;
        END IF;
    ELSIF TG_TABLE_NAME = 'device_quarantine' THEN
        tgt := coalesce(newr ->> 'user_id', oldr ->> 'user_id', '');
        act := 'quarantine.' || coalesce(newr ->> 'status', oldr ->> 'status', 'unknown');
        det := jsonb_build_object('status', coalesce(newr ->> 'status', oldr ->> 'status', ''));
    ELSIF TG_TABLE_NAME = 'user_entitlements' THEN
        tgt := coalesce(newr ->> 'user_id', oldr ->> 'user_id', '');
        act := CASE WHEN TG_OP = 'INSERT' THEN 'entitlement.grant'
                    WHEN TG_OP = 'DELETE' THEN 'entitlement.revoke'
                    ELSE 'entitlement.update' END;
        det := jsonb_build_object('feature', coalesce(newr ->> 'feature', oldr ->> 'feature', ''));
    ELSIF TG_TABLE_NAME = 'coin_ledger' THEN
        tgt := coalesce(newr ->> 'user_id', oldr ->> 'user_id', '');
        act := 'coin.ledger';
        det := jsonb_build_object(
            'delta', newr ->> 'delta',
            'balance', newr ->> 'balance',
            'reason', left(coalesce(newr ->> 'reason', ''), 128),
            'source', newr ->> 'source'
        );
    ELSIF TG_TABLE_NAME = 'account_strikes' THEN
        tgt := coalesce(newr ->> 'user_id', oldr ->> 'user_id', '');
        act := 'strike.create';
        det := jsonb_build_object('reason', left(coalesce(newr ->> 'reason', ''), 256));
    ELSIF TG_TABLE_NAME = 'account_appeals' THEN
        tgt := coalesce(newr ->> 'user_id', oldr ->> 'user_id', '');
        act := 'appeal.' || coalesce(newr ->> 'status', oldr ->> 'status', 'unknown');
        det := jsonb_build_object('status', coalesce(newr ->> 'status', oldr ->> 'status', ''));
    ELSE
        act := TG_TABLE_NAME || '.' || lower(TG_OP);
        tgt := coalesce(newr ->> 'id', oldr ->> 'id', '');
    END IF;

    INSERT INTO security_audit (actor_id, actor_role, action, target, outcome, detail)
    VALUES (actor, role, act, tgt, out, det);
    RETURN coalesce(NEW, OLD);
END;
$$;

DO $$
DECLARE
    tbl TEXT;
BEGIN
    FOREACH tbl IN ARRAY ARRAY[
        'users', 'sessions', 'enforcement_log', 'device_quarantine',
        'user_entitlements', 'coin_ledger', 'account_strikes', 'account_appeals'
    ] LOOP
        EXECUTE format('DROP TRIGGER IF EXISTS aegis_audit ON %I', tbl);
        EXECUTE format(
            'CREATE TRIGGER aegis_audit AFTER INSERT OR UPDATE OR DELETE ON %I '
            'FOR EACH ROW EXECUTE FUNCTION aegis_security_audit()', tbl);
    END LOOP;
END;
$$;

-- Read-only reader for the Aegis sensor. The role is created by the NixOS
-- module; grant only when it exists so this migration is safe on a fresh
-- cluster where platform.service applies it before aegis-db-init runs.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'aegis_reader') THEN
        GRANT USAGE ON SCHEMA public TO aegis_reader;
        GRANT SELECT ON security_audit TO aegis_reader;
    END IF;
END;
$$;

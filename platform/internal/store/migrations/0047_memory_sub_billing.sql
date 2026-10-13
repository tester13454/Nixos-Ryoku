-- Subscription-aware billing gate (replaces the one-time debit).
--
-- Allow iff within quota OR a live subscription covers the account.
-- Otherwise try to START/RENEW the sub (6 coins x blocks owed,
-- 30-day window, extending a live one): success clears grace and
-- allows; unaffordable ensures a sub row with grace_since stamped
-- (new stretches start now) and prompt_earn set, and refuses.
-- Callers DEFER on FALSE -- never drop, never partially bill.
CREATE OR REPLACE FUNCTION memory_overage_charge(
    p_user UUID, p_new_total BIGINT,
    p_quota BIGINT, p_block BIGINT, p_price INT)
RETURNS BOOLEAN LANGUAGE plpgsql AS $$
DECLARE
    v_excess BIGINT;
    v_owed   INT;
    v_paid   INT;
    v_due    INT;
    v_sub    TIMESTAMPTZ;
    v_win    TIMESTAMPTZ;
    v_live   BOOLEAN;
BEGIN
    IF p_new_total <= p_quota THEN
        RETURN TRUE;
    END IF;
    SELECT active_until INTO v_sub FROM memory_overage_subs WHERE user_id = p_user;
    v_live := v_sub IS NOT NULL AND v_sub > now();
    -- Per-window payment: only debits since the current window START
    -- count (expired window start, or everything for a first window).
    -- Lifetime totals must NOT carry forward, or one payment would
    -- renew forever. (One-time debits predating subscriptions are
    -- intentionally not honored: subscriptions began with v2026.10.)
    IF v_sub IS NULL THEN
        v_win := '-infinity'::timestamptz;
    ELSE
        v_win := v_sub - interval '30 days';
    END IF;
    v_excess := p_new_total - p_quota;
    v_owed := CEIL(v_excess::DOUBLE PRECISION / p_block::DOUBLE PRECISION)::INT;
    -- created_at >= v_win (inclusive): now() is the transaction
    -- start, so the debit that minted the window sits exactly on its
    -- edge; strict > would orphan it and double-charge.
    SELECT COALESCE(SUM(-delta) / NULLIF(p_price, 0), 0)::INT INTO v_paid
      FROM coin_ledger
     WHERE user_id = p_user AND source = 'memory_overage'
       AND created_at >= v_win;
    v_due := v_owed - v_paid;
    IF v_due <= 0 THEN
        -- Covered: mint/extend the window when none is live (renewal
        -- or first window); a live window is left untouched (no free
        -- extension for already-paid blocks).
        IF NOT v_live THEN
            INSERT INTO memory_overage_subs (user_id, active_until, grace_since, prompt_earn)
            VALUES (p_user, now() + interval '30 days', NULL, FALSE)
            ON CONFLICT (user_id) DO UPDATE SET
                active_until = GREATEST(memory_overage_subs.active_until, now()) + interval '30 days',
                grace_since = NULL, prompt_earn = FALSE, updated_at = now();
        END IF;
        RETURN TRUE;
    END IF;
    -- Due > 0: top up (mid-window growth) or renew (expired window).
    -- Renewals extend; mid-window top-ups keep the window (blocks are
    -- priced per window, the window is per time).
    UPDATE users SET coins = coins - (v_due * p_price)
     WHERE id = p_user AND coins >= (v_due * p_price);
    IF NOT FOUND THEN
        -- Unaffordable growth on a LIVE window defers without starting
        -- grace (the base window is paid; only the growth waits). Only
        -- an unpaid, windowless account starts the 72-hour clock.
        INSERT INTO memory_overage_subs (user_id, active_until, grace_since, prompt_earn)
        VALUES (p_user, now(), CASE WHEN v_live THEN NULL ELSE now() END, TRUE)
        ON CONFLICT (user_id) DO UPDATE SET
            grace_since = CASE WHEN v_live THEN memory_overage_subs.grace_since
                               ELSE COALESCE(memory_overage_subs.grace_since, now()) END,
            prompt_earn = TRUE, updated_at = now();
        RETURN FALSE;
    END IF;
    INSERT INTO coin_ledger (user_id, delta, balance, reason, source, geo_tier)
    SELECT p_user, -(v_due * p_price), coins,
           'memory overage: ' || v_due || ' x 50MB block(s), 30 days', 'memory_overage', geo_tier
      FROM users WHERE id = p_user;
    IF NOT v_live THEN
        INSERT INTO memory_overage_subs (user_id, active_until, grace_since, prompt_earn)
        VALUES (p_user, now() + interval '30 days', NULL, FALSE)
        ON CONFLICT (user_id) DO UPDATE SET
            active_until = GREATEST(memory_overage_subs.active_until, now()) + interval '30 days',
            grace_since = NULL, prompt_earn = FALSE, updated_at = now();
    END IF;
    RETURN TRUE;
END;
$$;

-- Trim to quota after an unpaid grace expiry. Deletes card rows (and
-- their embeddings via CASCADE) in tier order — unpinned L2
-- summaries, unpinned L3 triples, unpinned L1 facts, pinned cards
-- last — oldest first within each tier, stopping the moment the
-- meter is back within quota. Returns (deleted, freed_bytes).
-- Destructive by design; only the sweeper calls it past the 72-hour
-- grace, and removals are logged by the caller.
CREATE OR REPLACE FUNCTION memory_trim_to_quota(p_user UUID, p_quota BIGINT)
RETURNS TABLE (deleted INT, freed BIGINT) LANGUAGE plpgsql AS $$
DECLARE
    v_bytes BIGINT;
    v_del   INT := 0;
    v_free  BIGINT := 0;
    r       RECORD;
BEGIN
    SELECT COALESCE(bytes, 0) INTO v_bytes FROM user_memory_bytes WHERE user_id = p_user;
    FOR r IN
        SELECT c.id AS cid,
               memory_card_bytes(c.content, e.card_id IS NOT NULL) AS cb
          FROM memory_cards c
          LEFT JOIN memory_embeddings e ON e.card_id = c.id
         WHERE c.user_id = p_user AND c.is_active
         ORDER BY
           CASE WHEN c.pinned THEN 3
                WHEN c.layer = 'L1' THEN 2
                WHEN c.layer = 'L3' THEN 1
                ELSE 0 END,
           c.created_at ASC
    LOOP
        EXIT WHEN v_bytes <= p_quota;
        DELETE FROM memory_cards WHERE id = r.cid;
        PERFORM bump_memory_bytes(p_user, -r.cb);
        v_bytes := v_bytes - r.cb;
        v_del := v_del + 1;
        v_free := v_free + r.cb;
    END LOOP;
    deleted := v_del;
    freed := v_free;
    RETURN NEXT;
END;
$$;

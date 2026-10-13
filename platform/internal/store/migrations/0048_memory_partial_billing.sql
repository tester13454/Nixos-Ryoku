-- Byte-proportional partial billing (replaces block-quantized v1).
--
-- The user's spec: spend whatever coins they have, save as much as
-- possible. 6 coins at 15/block buys 0.4 blocks — quantizing to whole
-- blocks would refuse it and trim 50MB they could have kept. So
-- coverage is tracked in BYTES: coins spent / price x block, added to
-- the free quota. Trim-to-covered removes only the uncovered tail.
--
-- memory_overage_charge v4:
--   within quota -> allow
--   live window with covered_extra >= owed_extra -> allow
--   else spend min(balance, owed_cost) coins,
--        covered_extra_bytes += (spent / price) * block,
--        extend window by spent/price x 30 days (>=1 block = full
--        month; fractional buys stay within the current stretch),
--        clear grace (they paid what they could)
--   unaffordable entirely -> grace + prompt as before
ALTER TABLE memory_overage_subs
    ADD COLUMN IF NOT EXISTS covered_extra_bytes BIGINT NOT NULL DEFAULT 0;
ALTER TABLE memory_overage_subs DROP COLUMN IF EXISTS blocks_covered;

CREATE OR REPLACE FUNCTION memory_overage_charge(
    p_user UUID, p_new_total BIGINT,
    p_quota BIGINT, p_block BIGINT, p_price INT)
RETURNS BOOLEAN LANGUAGE plpgsql AS $$
DECLARE
    v_owed_extra BIGINT;
    v_owed_cost  BIGINT;
    v_covered    BIGINT;
    v_sub        TIMESTAMPTZ;
    v_live       BOOLEAN;
    v_spent      BIGINT;
    v_new_cover  BIGINT;
BEGIN
    IF p_new_total <= p_quota THEN
        RETURN TRUE;
    END IF;
    v_owed_extra := p_new_total - p_quota;

    SELECT active_until, covered_extra_bytes INTO v_sub, v_covered
      FROM memory_overage_subs WHERE user_id = p_user;
    v_live := v_sub IS NOT NULL AND v_sub > now();
    IF v_sub IS NULL THEN
        v_covered := 0;
    END IF;

    -- A live window whose coverage reaches the owed extra: allow.
    IF v_live AND v_covered >= v_owed_extra THEN
        RETURN TRUE;
    END IF;

    v_owed_cost := CEIL(v_owed_extra::DOUBLE PRECISION / p_block::DOUBLE PRECISION)::INT * p_price;
    IF v_live AND v_covered > 0 THEN
        -- Mid-window growth: only the uncovered gap bills.
        v_owed_cost := CEIL(GREATEST(v_owed_extra - v_covered, 0)::DOUBLE PRECISION
                            / p_block::DOUBLE PRECISION)::INT * p_price;
    END IF;
    IF v_owed_cost <= 0 THEN
        RETURN TRUE;
    END IF;

    -- Spend everything available up to the owed cost.
    v_spent := LEAST(v_owed_cost, (SELECT coins FROM users WHERE id = p_user));

    IF v_spent <= 0 THEN
        INSERT INTO memory_overage_subs (user_id, active_until, grace_since, prompt_earn, covered_extra_bytes)
        VALUES (p_user, now(), CASE WHEN v_live THEN NULL ELSE now() END, TRUE,
                CASE WHEN v_live THEN v_covered ELSE 0 END)
        ON CONFLICT (user_id) DO UPDATE SET
            grace_since = CASE WHEN v_live THEN memory_overage_subs.grace_since
                               ELSE COALESCE(memory_overage_subs.grace_since, now()) END,
            prompt_earn = TRUE, updated_at = now();
        RETURN FALSE;
    END IF;

    UPDATE users SET coins = coins - v_spent
     WHERE id = p_user AND coins >= v_spent;
    IF NOT FOUND THEN
        RETURN FALSE; -- raced; next pass retries
    END IF;

    INSERT INTO coin_ledger (user_id, delta, balance, reason, source, geo_tier)
    SELECT p_user, -v_spent, coins,
           'memory overage: ' || (v_spent / p_price) || ' of '
             || CEIL(v_owed_extra::DOUBLE PRECISION / p_block::DOUBLE PRECISION)::INT
             || ' x 50MB block(s)', 'memory_overage', geo_tier
      FROM users WHERE id = p_user;

    -- Coins buy byte-coverage proportionally: spent/price x block.
    v_new_cover := v_covered + (v_spent::DOUBLE PRECISION / p_price::DOUBLE PRECISION
                                * p_block::DOUBLE PRECISION)::BIGINT;

    IF v_live THEN
        UPDATE memory_overage_subs
           SET covered_extra_bytes = v_new_cover,
               grace_since = NULL, prompt_earn = FALSE, updated_at = now()
         WHERE user_id = p_user;
    ELSE
        -- First window: 30 days if they bought a full block or more,
        -- otherwise the coverage is one-shot (expires with grace).
        INSERT INTO memory_overage_subs (user_id, active_until, grace_since, prompt_earn, covered_extra_bytes)
        VALUES (p_user,
                CASE WHEN v_new_cover >= p_block
                     THEN now() + interval '30 days' ELSE now() END,
                NULL, FALSE, v_new_cover)
        ON CONFLICT (user_id) DO UPDATE SET
            active_until = CASE WHEN v_new_cover >= p_block
                                THEN now() + interval '30 days'
                                ELSE memory_overage_subs.active_until END,
            covered_extra_bytes = v_new_cover,
            grace_since = NULL, prompt_earn = FALSE, updated_at = now();
    END IF;
    RETURN TRUE;
END;
$$;

-- Trim to a covered ceiling in BYTES (not blocks): keeps every byte
-- the account's coins bought. Same tier order as before.
CREATE OR REPLACE FUNCTION memory_trim_to_paid(p_user UUID, p_paid_quota BIGINT)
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
        EXIT WHEN v_bytes <= p_paid_quota;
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

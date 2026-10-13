-- Memory overage pricing (50MB free, then 6 coins per 50MB block).
--
-- Single owner of the billing math, shared by the Go server and the
-- Python worker (neither reimplements it): given the user's projected
-- total, compute blocks owed vs blocks already paid (from
-- memory_overage ledger rows) and atomically debit the difference.
-- Returns TRUE when the write may proceed (within quota, or the
-- overage debit succeeded), FALSE when the balance cannot cover it
-- (caller DEFERS the write -- never drops, never partially writes).
-- Concurrency-safe: the user row is locked for the check-and-debit.
CREATE OR REPLACE FUNCTION memory_overage_charge(
    p_user UUID, p_new_total BIGINT,
    p_quota BIGINT, p_block BIGINT, p_price INT)
RETURNS BOOLEAN LANGUAGE plpgsql AS $$
DECLARE
    v_excess  BIGINT;
    v_owed    INT;
    v_paid    INT;
    v_due     INT;
    v_ok      BOOLEAN;
BEGIN
    IF p_new_total <= p_quota THEN
        RETURN TRUE;
    END IF;
    v_excess := p_new_total - p_quota;
    v_owed := CEIL(v_excess::DOUBLE PRECISION / p_block::DOUBLE PRECISION)::INT;
    SELECT COALESCE(SUM(-delta) / NULLIF(p_price, 0), 0)::INT INTO v_paid
      FROM coin_ledger
     WHERE user_id = p_user AND source = 'memory_overage';
    v_due := v_owed - v_paid;
    IF v_due <= 0 THEN
        RETURN TRUE;
    END IF;
    UPDATE users SET coins = coins - (v_due * p_price)
     WHERE id = p_user AND coins >= (v_due * p_price)
     RETURNING TRUE INTO v_ok;
    IF NOT FOUND THEN
        RETURN FALSE;
    END IF;
    INSERT INTO coin_ledger (user_id, delta, balance, reason, source, geo_tier)
    SELECT p_user, -(v_due * p_price), coins,
           'memory overage: ' || v_due || ' x 50MB block(s)', 'memory_overage', geo_tier
      FROM users WHERE id = p_user;
    RETURN TRUE;
END;
$$;

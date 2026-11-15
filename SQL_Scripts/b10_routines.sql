-- B10: additional PL/pgSQL routines; apply after create_comp_club.sql.
-- Reapplying this file replaces routines without changing tables or data.
BEGIN;

-- Read-only reconciliation of a wallet with its immutable ledger.
-- SQLSTATE: 22023 invalid ID, P0002 missing user, 23514 inconsistent balance.
CREATE OR REPLACE FUNCTION public.assert_user_balance(p_user_id BIGINT)
RETURNS VOID
LANGUAGE plpgsql
STABLE
SET search_path = public, pg_catalog
AS $$
DECLARE
    v_balance NUMERIC;
    v_ledger_balance NUMERIC;
BEGIN
    IF p_user_id IS NULL OR p_user_id <= 0 THEN
        RAISE EXCEPTION 'User ID must be positive' USING ERRCODE = '22023';
    END IF;

    SELECT u.balance INTO v_balance
      FROM public.users u WHERE u.user_id = p_user_id;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'User % does not exist', p_user_id USING ERRCODE = 'P0002';
    END IF;

    SELECT COALESCE(SUM(bt.amount), 0::NUMERIC) INTO v_ledger_balance
      FROM public.balance_transactions bt WHERE bt.user_id = p_user_id;
    IF v_balance IN ('NaN'::NUMERIC, 'Infinity'::NUMERIC, '-Infinity'::NUMERIC)
       OR v_ledger_balance IN ('NaN'::NUMERIC, 'Infinity'::NUMERIC, '-Infinity'::NUMERIC)
       OR v_balance IS DISTINCT FROM v_ledger_balance THEN
        RAISE EXCEPTION 'User % balance does not match its ledger', p_user_id
            USING ERRCODE = '23514';
    END IF;
END;
$$;

-- Administrative correction, not a substitute for top-up/payment services.
-- The expected balance is an optimistic concurrency check. A nonzero delta
-- makes an immediate/concurrent replay with the same expected balance fail.
-- The existing ledger trigger is the only writer of the resulting balance.
-- SQLSTATE: 22023 invalid input, P0002 missing user, 40001 stale balance;
-- ledger/audit constraints propagate normally and roll back the entire CALL.
CREATE OR REPLACE PROCEDURE public.adjust_user_balance(
    p_user_id BIGINT,
    p_amount NUMERIC,
    p_expected_balance NUMERIC,
    p_reason TEXT,
    p_actor_user_id BIGINT DEFAULT NULL
)
LANGUAGE plpgsql
SET search_path = public, pg_catalog
AS $$
DECLARE
    v_balance NUMERIC;
    v_transaction public.balance_transactions%ROWTYPE;
    v_saved_actor TEXT := CURRENT_SETTING('app.user_id', TRUE);
    v_saved_reason TEXT := CURRENT_SETTING('app.audit_reason', TRUE);
BEGIN
    IF p_user_id IS NULL OR p_user_id <= 0
       OR p_amount IS NULL OR p_amount = 0
       OR p_amount IN ('NaN'::NUMERIC, 'Infinity'::NUMERIC, '-Infinity'::NUMERIC)
       OR ABS(p_amount) > 9999999999.99 OR p_amount <> TRUNC(p_amount, 2)
       OR p_expected_balance IS NULL OR p_expected_balance < 0
       OR p_expected_balance IN ('NaN'::NUMERIC, 'Infinity'::NUMERIC, '-Infinity'::NUMERIC)
       OR p_expected_balance > 9999999999.99
       OR p_expected_balance <> TRUNC(p_expected_balance, 2)
       OR p_reason IS NULL OR CHAR_LENGTH(BTRIM(p_reason)) NOT BETWEEN 1 AND 500
       OR (p_actor_user_id IS NOT NULL AND p_actor_user_id <= 0) THEN
        RAISE EXCEPTION 'Invalid balance adjustment arguments' USING ERRCODE = '22023';
    END IF;

    SELECT u.balance INTO v_balance
      FROM public.users u WHERE u.user_id = p_user_id FOR UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'User % does not exist', p_user_id USING ERRCODE = 'P0002';
    END IF;
    PERFORM public.assert_user_balance(p_user_id);
    IF v_balance IS DISTINCT FROM p_expected_balance THEN
        RAISE EXCEPTION 'Balance changed; reread it before making an adjustment'
            USING ERRCODE = '40001';
    END IF;

    IF p_actor_user_id IS NOT NULL THEN
        PERFORM SET_CONFIG('app.user_id', p_actor_user_id::TEXT, TRUE);
    END IF;
    PERFORM SET_CONFIG('app.audit_reason', BTRIM(p_reason), TRUE);
    INSERT INTO public.balance_transactions(
        user_id, payment_id, transaction_type, amount, balance_after
    ) VALUES (p_user_id, NULL, 'adjustment', p_amount, 0)
    RETURNING * INTO v_transaction;

    PERFORM public.assert_user_balance(p_user_id);
    -- With B11 the ledger trigger has already written this exact row event.
    -- Keep standalone B10 compatible without duplicating the B11 audit.
    IF NOT EXISTS (SELECT 1 FROM public.audit_log
                    WHERE entity_name = 'balance_transactions'
                      AND entity_id = v_transaction.transaction_id AND operation = 'INSERT') THEN
    INSERT INTO public.audit_log(entity_name, entity_id, operation, new_data, actor_user_id)
    VALUES (
        'balance_transactions', v_transaction.transaction_id, 'INSERT',
        TO_JSONB(v_transaction) || JSONB_BUILD_OBJECT('reason', BTRIM(p_reason)),
        p_actor_user_id
    );
    END IF;
    PERFORM SET_CONFIG('app.user_id', COALESCE(v_saved_actor, ''), TRUE);
    PERFORM SET_CONFIG('app.audit_reason', COALESCE(v_saved_reason, ''), TRUE);
    -- No COMMIT: the caller may compose this operation with other SQL actions.
END;
$$;

-- Live financial statistics in the half-open interval [p_from, p_to).
-- Refunds restate the original paid_at period, consistently with B09.
-- Internal top-ups and ledger entries are excluded to prevent double counting.
-- SQLSTATE: 22023 missing/empty/reversed interval.
CREATE OR REPLACE FUNCTION public.get_financial_statistics(
    p_from TIMESTAMPTZ,
    p_to TIMESTAMPTZ
)
RETURNS TABLE (
    purpose VARCHAR,
    method VARCHAR,
    gross_payment_count BIGINT,
    refunded_payment_count BIGINT,
    gross_revenue_amount NUMERIC,
    refunded_revenue_amount NUMERIC,
    revenue_amount NUMERIC
)
LANGUAGE plpgsql
STABLE
SET search_path = public, pg_catalog
AS $$
BEGIN
    IF p_from IS NULL OR p_to IS NULL OR p_from >= p_to THEN
        RAISE EXCEPTION 'Statistics interval must have a start before its end'
            USING ERRCODE = '22023';
    END IF;

    RETURN QUERY
    SELECT
        p.purpose,
        p.method,
        COUNT(*),
        COUNT(*) FILTER (WHERE p.status = 'refunded'),
        SUM(p.amount),
        COALESCE(SUM(p.amount) FILTER (WHERE p.status = 'refunded'), 0::NUMERIC),
        COALESCE(SUM(p.amount) FILTER (WHERE p.status = 'succeeded'), 0::NUMERIC)
    FROM public.payments p
    WHERE p.paid_at >= p_from AND p.paid_at < p_to
      AND p.purpose IN ('session', 'order')
      AND p.status IN ('succeeded', 'refunded')
    GROUP BY p.purpose, p.method
    ORDER BY p.purpose, p.method;
END;
$$;

COMMIT;

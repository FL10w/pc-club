-- B11: apply after the schema and B10 scripts, before starting the new Go binary.
-- Financial row events are audited here, not again by Go. Reapplying is safe.
BEGIN;
SET LOCAL search_path = public, pg_catalog;

CREATE OR REPLACE FUNCTION public.sanitize_audit_data(p_data JSONB)
RETURNS JSONB
LANGUAGE plpgsql IMMUTABLE
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE v_result JSONB;
BEGIN
    IF JSONB_TYPEOF(p_data) = 'object' THEN
        SELECT COALESCE(JSONB_OBJECT_AGG(e.key, public.sanitize_audit_data(e.value)), '{}'::JSONB)
          INTO v_result FROM JSONB_EACH(p_data) e
         WHERE LOWER(e.key) !~ '(password|passwd|secret|token|authorization|api[_-]?key)';
        RETURN v_result;
    ELSIF JSONB_TYPEOF(p_data) = 'array' THEN
        SELECT COALESCE(JSONB_AGG(public.sanitize_audit_data(e.value) ORDER BY e.position), '[]'::JSONB)
          INTO v_result FROM JSONB_ARRAY_ELEMENTS(p_data) WITH ORDINALITY e(value, position);
        RETURN v_result;
    END IF;
    RETURN p_data;
END;
$$;

CREATE OR REPLACE FUNCTION public.financial_audit_data(p_entity TEXT, p_data JSONB)
RETURNS JSONB
LANGUAGE plpgsql IMMUTABLE
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE v_keys TEXT[]; v_result JSONB;
BEGIN
    IF p_data IS NULL THEN RETURN NULL; END IF;
    IF p_entity = 'payments' THEN
        v_keys := ARRAY['payment_id','user_id','session_id','order_id','amount',
            'purpose','method','status','created_at','paid_at','transaction_id','balance_after'];
    ELSIF p_entity = 'balance_transactions' THEN
        v_keys := ARRAY['transaction_id','user_id','payment_id','transaction_type',
            'amount','balance_before','balance_after','created_at','reason'];
    ELSE
        RETURN public.sanitize_audit_data(p_data);
    END IF;
    IF JSONB_TYPEOF(p_data) <> 'object' THEN
        RAISE EXCEPTION 'Financial audit data must be a JSON object' USING ERRCODE = '22023';
    END IF;
    SELECT COALESCE(JSONB_OBJECT_AGG(e.key, e.value), '{}'::JSONB)
      INTO v_result FROM JSONB_EACH(p_data) e WHERE e.key = ANY(v_keys);
    RETURN public.sanitize_audit_data(v_result);
END;
$$;

CREATE OR REPLACE FUNCTION public.prepare_audit_entry()
RETURNS TRIGGER
LANGUAGE plpgsql
SET search_path = pg_catalog, pg_temp
AS $$
BEGIN
    NEW.old_data := public.financial_audit_data(NEW.entity_name, NEW.old_data);
    NEW.new_data := public.financial_audit_data(NEW.entity_name, NEW.new_data);
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS trg_prepare_audit_entry ON audit_log;
CREATE TRIGGER trg_prepare_audit_entry
BEFORE INSERT ON audit_log FOR EACH ROW EXECUTE FUNCTION public.prepare_audit_entry();

CREATE OR REPLACE FUNCTION public.write_financial_audit()
RETURNS TRIGGER
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
    v_old JSONB; v_new JSONB; v_id BIGINT; v_actor BIGINT; v_reason TEXT;
    v_trusted_context BOOLEAN;
BEGIN
    IF TG_OP <> 'INSERT' THEN
        v_old := public.financial_audit_data(TG_TABLE_NAME, TO_JSONB(OLD));
    END IF;
    IF TG_OP <> 'DELETE' THEN
        v_new := public.financial_audit_data(TG_TABLE_NAME, TO_JSONB(NEW));
    END IF;
    IF TG_OP = 'UPDATE' AND v_old IS NOT DISTINCT FROM v_new THEN
        RETURN NEW; -- Ignore retries/no-op updates that only change updated_at.
    END IF;
    -- Custom settings are writable by the login; do not trust the app role.
    v_trusted_context := SESSION_USER <> 'pcclub_app'
        AND CURRENT_SETTING('role', TRUE) IS DISTINCT FROM 'pcclub_app'
        AND PG_HAS_ROLE(SESSION_USER, CURRENT_USER, 'USAGE');
    IF v_trusted_context THEN
        v_actor := NULLIF(CURRENT_SETTING('app.user_id', TRUE), '')::BIGINT;
    END IF;
    IF TG_TABLE_NAME = 'payments' THEN
        v_id := COALESCE((v_new->>'payment_id')::BIGINT, (v_old->>'payment_id')::BIGINT);
    ELSE
        v_id := (v_new->>'transaction_id')::BIGINT;
        v_new := v_new || JSONB_BUILD_OBJECT('balance_before', NEW.balance_after - NEW.amount);
        IF NEW.transaction_type = 'adjustment' AND v_trusted_context THEN
            v_reason := NULLIF(CURRENT_SETTING('app.audit_reason', TRUE), '');
            IF v_reason IS NOT NULL THEN
                v_new := v_new || JSONB_BUILD_OBJECT('reason', v_reason);
            END IF;
        END IF;
    END IF;
    INSERT INTO public.audit_log(entity_name, entity_id, operation, old_data, new_data, actor_user_id, changed_at)
    VALUES (TG_TABLE_NAME, v_id, TG_OP, v_old, v_new, v_actor, CLOCK_TIMESTAMP());
    IF TG_OP = 'DELETE' THEN RETURN OLD; END IF;
    RETURN NEW;
END;
$$;
REVOKE EXECUTE ON FUNCTION public.write_financial_audit() FROM PUBLIC;

DROP TRIGGER IF EXISTS trg_audit_payments ON payments;
CREATE TRIGGER trg_audit_payments
AFTER INSERT OR UPDATE OR DELETE ON payments
FOR EACH ROW EXECUTE FUNCTION public.write_financial_audit();

DROP TRIGGER IF EXISTS trg_audit_balance_transactions ON balance_transactions;
CREATE TRIGGER trg_audit_balance_transactions
AFTER INSERT ON balance_transactions
FOR EACH ROW EXECUTE FUNCTION public.write_financial_audit();

CREATE OR REPLACE FUNCTION public.protect_audit_history()
RETURNS TRIGGER
LANGUAGE plpgsql
SET search_path = pg_catalog, pg_temp
AS $$
BEGIN
    -- Preserve the schema's ON DELETE SET NULL for a removed actor, while
    -- forbidding user-issued edits and all other changes to the historical row.
    IF TG_OP = 'UPDATE' AND PG_TRIGGER_DEPTH() > 1
       AND OLD.actor_user_id IS NOT NULL AND NEW.actor_user_id IS NULL
       AND (TO_JSONB(NEW) - 'actor_user_id') = (TO_JSONB(OLD) - 'actor_user_id')
       AND NOT EXISTS (SELECT 1 FROM public.users WHERE user_id = OLD.actor_user_id) THEN
        RETURN NEW;
    END IF;
    RAISE EXCEPTION 'Audit history is append-only' USING ERRCODE = '42501';
END;
$$;

DROP TRIGGER IF EXISTS trg_protect_audit_history ON audit_log;
CREATE TRIGGER trg_protect_audit_history
BEFORE UPDATE OR DELETE ON audit_log
FOR EACH ROW EXECUTE FUNCTION public.protect_audit_history();
DROP TRIGGER IF EXISTS trg_protect_audit_truncate ON audit_log;
CREATE TRIGGER trg_protect_audit_truncate
BEFORE TRUNCATE ON audit_log
FOR EACH STATEMENT EXECUTE FUNCTION public.protect_audit_history();
REVOKE UPDATE, DELETE, TRUNCATE ON audit_log FROM PUBLIC;

-- adjust_user_balance is replaced below to pass actor/reason to its ledger
-- trigger, retaining a fallback audit for installations that still use B10.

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

-- Remove the old API view on upgrade without rewriting audit history.
DROP VIEW IF EXISTS public.v_financial_audit;

COMMIT;

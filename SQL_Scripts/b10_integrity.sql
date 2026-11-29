-- B10: install after create_comp_club.sql and b10_routines.sql.
-- Installs or replaces financial integrity functions and triggers without changing tables.
-- Run with psql -v ON_ERROR_STOP=1. Reapplying is safe.
BEGIN;
SET LOCAL search_path = public, pg_catalog;

CREATE OR REPLACE FUNCTION apply_balance_transaction()
RETURNS TRIGGER
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
    v_payment_user_id BIGINT;
    v_payment_purpose VARCHAR(20);
    v_payment_method VARCHAR(20);
    v_payment_status VARCHAR(20);
    v_payment_amount NUMERIC(12,2);
BEGIN
    IF NEW.amount IS NULL OR NEW.amount = 'NaN'::NUMERIC THEN
        RAISE EXCEPTION 'Balance transaction amount must be finite'
            USING ERRCODE = '23514';
    END IF;

    -- All wallet writers serialize on the user, before checking for duplicates.
    -- A BEFORE INSERT side effect must never survive ON CONFLICT DO NOTHING.
    PERFORM 1 FROM public.users WHERE user_id = NEW.user_id FOR UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'User % does not exist or has insufficient balance', NEW.user_id
            USING ERRCODE = '23514';
    END IF;
    IF NEW.payment_id IS NOT NULL AND EXISTS (
        SELECT 1 FROM public.balance_transactions
         WHERE payment_id = NEW.payment_id
           AND transaction_type = NEW.transaction_type
    ) THEN
        RAISE EXCEPTION 'Payment % already has a % ledger entry', NEW.payment_id, NEW.transaction_type
            USING ERRCODE = '23505',
                  CONSTRAINT = 'uq_balance_transaction_once_per_payment_type';
    END IF;

    IF NEW.payment_id IS NOT NULL THEN
        SELECT user_id, purpose, method, status, amount
          INTO v_payment_user_id, v_payment_purpose, v_payment_method, v_payment_status, v_payment_amount
          FROM public.payments
         WHERE payment_id = NEW.payment_id;

        IF v_payment_user_id IS DISTINCT FROM NEW.user_id THEN
            RAISE EXCEPTION 'Payment % does not belong to user %', NEW.payment_id, NEW.user_id
                USING ERRCODE = '23514';
        END IF;
        IF NEW.transaction_type <> 'refund' AND v_payment_status <> 'succeeded' THEN
            RAISE EXCEPTION 'Balance transaction requires a successful payment'
                USING ERRCODE = '23514';
        ELSIF NEW.transaction_type = 'refund' AND v_payment_status <> 'refunded' THEN
            RAISE EXCEPTION 'Refund ledger entry requires a refunded payment'
                USING ERRCODE = '23514';
        END IF;
        IF NEW.transaction_type = 'topup'
           AND (v_payment_purpose <> 'topup' OR NEW.amount <> v_payment_amount) THEN
            RAISE EXCEPTION 'Top-up ledger entry does not match payment'
                USING ERRCODE = '23514';
        ELSIF NEW.transaction_type = 'session_payment'
           AND (v_payment_purpose <> 'session' OR v_payment_method <> 'balance' OR NEW.amount <> -v_payment_amount) THEN
            RAISE EXCEPTION 'Session ledger entry does not match payment'
                USING ERRCODE = '23514';
        ELSIF NEW.transaction_type = 'order_payment'
           AND (v_payment_purpose <> 'order' OR v_payment_method <> 'balance' OR NEW.amount <> -v_payment_amount) THEN
            RAISE EXCEPTION 'Order ledger entry does not match payment'
                USING ERRCODE = '23514';
        ELSIF NEW.transaction_type = 'refund' THEN
            IF v_payment_method <> 'balance'
               OR v_payment_purpose NOT IN ('session', 'order')
               OR NEW.amount <> v_payment_amount
               OR NOT EXISTS (
                   SELECT 1 FROM public.balance_transactions old_tx
                    WHERE old_tx.payment_id = NEW.payment_id
                      AND old_tx.transaction_type IN ('session_payment', 'order_payment')
                      AND old_tx.amount = -v_payment_amount
               ) THEN
                RAISE EXCEPTION 'Refund must reverse an existing wallet payment exactly once'
                    USING ERRCODE = '23514';
            END IF;
        END IF;
    END IF;

    UPDATE public.users
       SET balance = balance + NEW.amount,
           updated_at = CURRENT_TIMESTAMP
     WHERE user_id = NEW.user_id
       AND balance + NEW.amount >= 0
    RETURNING balance INTO NEW.balance_after;

    IF NOT FOUND THEN
        RAISE EXCEPTION 'User % does not exist or has insufficient balance', NEW.user_id
            USING ERRCODE = '23514';
    END IF;

    RETURN NEW;
END;
$$;

REVOKE EXECUTE ON FUNCTION public.apply_balance_transaction() FROM PUBLIC;

CREATE OR REPLACE FUNCTION protect_payment_history()
RETURNS TRIGGER
LANGUAGE plpgsql
SET search_path = public, pg_catalog
AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        IF OLD.status <> 'pending' THEN
            RAISE EXCEPTION 'Processed payment history cannot be deleted'
                USING ERRCODE = '23514';
        END IF;
        RETURN OLD;
    END IF;
    IF OLD.status IN ('failed', 'cancelled', 'refunded') AND NEW.status <> OLD.status THEN
        RAISE EXCEPTION 'Terminal payment cannot change status' USING ERRCODE = '23514';
    END IF;
    IF OLD.status = 'succeeded' AND NEW.status NOT IN ('succeeded', 'refunded') THEN
        RAISE EXCEPTION 'Successful payment can only be refunded' USING ERRCODE = '23514';
    END IF;
    IF NEW.status = 'refunded' AND OLD.status = 'succeeded'
       AND OLD.session_id IS NOT NULL
       AND EXISTS (SELECT 1 FROM sessions s
                   WHERE s.session_id = OLD.session_id AND s.status = 'active') THEN
        RAISE EXCEPTION 'End/cancel active session before issuing a refund'
            USING ERRCODE = '23514';
    END IF;
    IF OLD.status = 'pending' AND NEW.status NOT IN ('pending', 'succeeded', 'failed', 'cancelled') THEN
        RAISE EXCEPTION 'Invalid payment transition' USING ERRCODE = '23514';
    END IF;
    IF OLD.status <> 'pending' AND (
         NEW.user_id IS DISTINCT FROM OLD.user_id
      OR NEW.session_id IS DISTINCT FROM OLD.session_id
      OR NEW.order_id IS DISTINCT FROM OLD.order_id
      OR NEW.amount IS DISTINCT FROM OLD.amount
      OR NEW.purpose IS DISTINCT FROM OLD.purpose
      OR NEW.method IS DISTINCT FROM OLD.method
      OR NEW.paid_at IS DISTINCT FROM OLD.paid_at
      OR NEW.external_reference IS DISTINCT FROM OLD.external_reference
    ) THEN
        RAISE EXCEPTION 'Financial details of a processed payment cannot be changed'
            USING ERRCODE = '23514';
    END IF;
    RETURN NEW;
END;
$$;

CREATE OR REPLACE FUNCTION public.require_order_read_committed()
RETURNS VOID
LANGUAGE plpgsql
SET search_path = pg_catalog, pg_temp
AS $$
BEGIN
    -- After waiting on the order lock, the next statement must see newly
    -- committed items/payments. A fixed snapshot can retain the old rows.
    IF current_setting('transaction_isolation') NOT IN ('read committed', 'read uncommitted') THEN
        RAISE EXCEPTION 'Order payment and item writes require READ COMMITTED isolation'
            USING ERRCODE = '0A000', CONSTRAINT = 'order_write_isolation';
    END IF;
END;
$$;

CREATE OR REPLACE FUNCTION validate_payment_owner()
RETURNS TRIGGER
LANGUAGE plpgsql
SET search_path = public, pg_catalog
AS $$
DECLARE
    v_owner_id BIGINT;
    v_expected_amount NUMERIC(12,2);
BEGIN
    IF NEW.amount = 'NaN'::NUMERIC THEN
        RAISE EXCEPTION 'Payment amount must be finite' USING ERRCODE = '23514';
    END IF;
    IF NEW.session_id IS NOT NULL THEN
        SELECT user_id, total_price
          INTO v_owner_id, v_expected_amount
          FROM sessions
         WHERE session_id = NEW.session_id;
        IF v_owner_id IS DISTINCT FROM NEW.user_id THEN
            RAISE EXCEPTION 'Payment user does not match session owner'
                USING ERRCODE = '23514';
        END IF;
        IF NEW.amount <> v_expected_amount THEN
            RAISE EXCEPTION 'Session payment amount must equal session total_price'
                USING ERRCODE = '23514';
        END IF;
    END IF;

    IF NEW.order_id IS NOT NULL THEN
        PERFORM public.require_order_read_committed();
        SELECT user_id INTO v_owner_id FROM food_orders
         WHERE order_id = NEW.order_id FOR NO KEY UPDATE;
        SELECT COALESCE(SUM(quantity * unit_price), 0)::NUMERIC(12,2)
          INTO v_expected_amount FROM order_items WHERE order_id = NEW.order_id;
        IF v_owner_id IS DISTINCT FROM NEW.user_id THEN
            RAISE EXCEPTION 'Payment user does not match order owner'
                USING ERRCODE = '23514';
        END IF;
        IF NEW.amount <> v_expected_amount THEN
            RAISE EXCEPTION 'Order payment amount must equal the sum of order items'
                USING ERRCODE = '23514';
        END IF;
    END IF;

    RETURN NEW;
END;
$$;

CREATE OR REPLACE FUNCTION update_stock_on_order_status()
RETURNS TRIGGER
LANGUAGE plpgsql
SET search_path = public, pg_catalog
AS $$
DECLARE
    item RECORD;
BEGIN
    IF NEW.status = 'paid' AND OLD.status IN ('new', 'awaiting_payment') THEN
        IF NOT EXISTS (
            SELECT 1 FROM payments
             WHERE order_id = NEW.order_id AND status = 'succeeded'
        ) THEN
            RAISE EXCEPTION 'Order % cannot be marked paid without a successful payment', NEW.order_id
                USING ERRCODE = '23514';
        END IF;
        IF NOT EXISTS (SELECT 1 FROM order_items WHERE order_id = NEW.order_id) THEN
            RAISE EXCEPTION 'Cannot pay an empty order %', NEW.order_id
                USING ERRCODE = '23514';
        END IF;

        FOR item IN
            SELECT product_id, quantity
            FROM order_items
            WHERE order_id = NEW.order_id
            ORDER BY product_id
        LOOP
            UPDATE products
               SET stock_quantity = stock_quantity - item.quantity,
                   updated_at = CURRENT_TIMESTAMP
             WHERE product_id = item.product_id
               AND is_active = TRUE
               AND stock_quantity >= item.quantity;

            IF NOT FOUND THEN
                RAISE EXCEPTION 'Insufficient stock for product %', item.product_id
                    USING ERRCODE = '23514';
            END IF;
        END LOOP;

    ELSIF NEW.status IN ('cancelled', 'refunded') AND OLD.status IN ('paid', 'preparing') THEN
        IF NOT EXISTS (SELECT 1 FROM payments pm
                       WHERE pm.order_id = NEW.order_id AND pm.status = 'refunded') THEN
            RAISE EXCEPTION 'Refund payment before cancelling/refunding a paid order'
                USING ERRCODE = '23514';
        END IF;
        FOR item IN
            SELECT product_id, quantity FROM order_items
             WHERE order_id = NEW.order_id
             ORDER BY product_id
        LOOP
            UPDATE products
               SET stock_quantity = stock_quantity + item.quantity,
                   updated_at = CURRENT_TIMESTAMP
             WHERE product_id = item.product_id;
        END LOOP;
    END IF;

    RETURN NEW;
END;
$$;

CREATE OR REPLACE TRIGGER trg_apply_balance_transaction
BEFORE INSERT ON balance_transactions
FOR EACH ROW EXECUTE FUNCTION apply_balance_transaction();

-- Reuse the existing history guard for DELETE as well as UPDATE.
CREATE OR REPLACE TRIGGER trg_protect_payment_history
BEFORE UPDATE OR DELETE ON payments
FOR EACH ROW EXECUTE FUNCTION protect_payment_history();

CREATE OR REPLACE TRIGGER trg_validate_payment_owner
BEFORE INSERT OR UPDATE ON payments
FOR EACH ROW EXECUTE FUNCTION validate_payment_owner();

CREATE OR REPLACE TRIGGER trg_update_stock_on_order_status
AFTER UPDATE OF status ON food_orders
FOR EACH ROW EXECUTE FUNCTION update_stock_on_order_status();

-- Validate the final transaction state, after the ledger INSERT has completed.
-- Reading NEW.balance here would incorrectly use an intermediate wallet value.
CREATE OR REPLACE FUNCTION require_user_balance_ledger()
RETURNS TRIGGER
LANGUAGE plpgsql
SET search_path = public, pg_catalog
AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM users WHERE user_id = NEW.user_id) THEN
        PERFORM assert_user_balance(NEW.user_id);
    END IF;
    RETURN NULL;
END;
$$;

DROP TRIGGER IF EXISTS trg_require_user_balance_ledger ON users;
CREATE CONSTRAINT TRIGGER trg_require_user_balance_ledger
AFTER INSERT OR UPDATE OF balance ON users
DEFERRABLE INITIALLY DEFERRED
FOR EACH ROW EXECUTE FUNCTION require_user_balance_ledger();

COMMIT;
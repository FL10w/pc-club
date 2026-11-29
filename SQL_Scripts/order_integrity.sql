-- Keep order, payment and stock consistent for every SQL client.
BEGIN;

CREATE OR REPLACE FUNCTION public.check_initial_food_order_status()
RETURNS TRIGGER
LANGUAGE plpgsql
SET search_path = pg_catalog, pg_temp
AS $$
BEGIN
    IF NEW.status NOT IN ('new', 'awaiting_payment') THEN
        RAISE EXCEPTION 'A new order must start unpaid' USING ERRCODE = '23514';
    END IF;
    RETURN NEW;
END;
$$;

CREATE OR REPLACE TRIGGER trg_check_initial_food_order_status
BEFORE INSERT ON public.food_orders
FOR EACH ROW EXECUTE FUNCTION public.check_initial_food_order_status();

CREATE OR REPLACE FUNCTION public.protect_paid_order_items()
RETURNS TRIGGER
LANGUAGE plpgsql
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
    v_order_id BIGINT;
    v_status VARCHAR(20);
BEGIN
    IF TG_OP = 'UPDATE' AND NEW.order_id IS DISTINCT FROM OLD.order_id THEN
        RAISE EXCEPTION 'An order item cannot be moved' USING ERRCODE = '23514';
    END IF;
    v_order_id := CASE WHEN TG_OP = 'DELETE' THEN OLD.order_id ELSE NEW.order_id END;
    PERFORM public.require_order_read_committed();
    -- Match the lock held during payment validation before reading the items.
    SELECT status INTO v_status FROM public.food_orders
     WHERE order_id = v_order_id FOR NO KEY UPDATE;
    IF v_status NOT IN ('new', 'awaiting_payment') OR EXISTS (
        SELECT 1 FROM public.payments
         WHERE order_id = v_order_id AND status IN ('succeeded', 'refunded')
    ) THEN
        RAISE EXCEPTION 'Items of a paid/closed order cannot be changed' USING ERRCODE = '23514';
    END IF;
    IF TG_OP = 'DELETE' THEN
        RETURN OLD;
    END IF;
    RETURN NEW;
END;
$$;

CREATE OR REPLACE TRIGGER trg_protect_paid_order_items
BEFORE INSERT OR UPDATE OR DELETE ON public.order_items
FOR EACH ROW EXECUTE FUNCTION public.protect_paid_order_items();

CREATE OR REPLACE FUNCTION public.check_order_payment_state()
RETURNS TRIGGER
LANGUAGE plpgsql
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
    v_order_status VARCHAR(20);
    v_payment_status VARCHAR(20);
BEGIN
    PERFORM public.require_order_read_committed();
    -- Read the final state, not the queued trigger's possibly outdated NEW.
    SELECT o.status, p.status INTO v_order_status, v_payment_status
      FROM public.food_orders o
      LEFT JOIN public.payments p ON p.order_id = o.order_id
                                  AND p.status IN ('succeeded', 'refunded')
     WHERE o.order_id = NEW.order_id;
    IF NOT FOUND THEN
        RETURN NULL;
    END IF;
    IF (v_order_status IN ('paid', 'preparing', 'completed')
        AND v_payment_status IS DISTINCT FROM 'succeeded')
       OR (v_order_status = 'refunded' AND v_payment_status IS DISTINCT FROM 'refunded')
       OR (v_payment_status = 'succeeded' AND v_order_status NOT IN ('paid', 'preparing', 'completed'))
       OR (v_payment_status = 'refunded' AND v_order_status NOT IN ('refunded', 'cancelled')) THEN
        RAISE EXCEPTION 'Order % and its payment have inconsistent states', NEW.order_id
            USING ERRCODE = '23514', CONSTRAINT = 'ck_order_payment_state';
    END IF;
    RETURN NULL;
END;
$$;

DROP TRIGGER IF EXISTS trg_check_order_payment_state ON public.food_orders;
CREATE CONSTRAINT TRIGGER trg_check_order_payment_state
AFTER UPDATE OF status ON public.food_orders
DEFERRABLE INITIALLY DEFERRED
FOR EACH ROW EXECUTE FUNCTION public.check_order_payment_state();

DROP TRIGGER IF EXISTS trg_check_payment_order_state ON public.payments;
CREATE CONSTRAINT TRIGGER trg_check_payment_order_state
AFTER INSERT OR UPDATE ON public.payments
DEFERRABLE INITIALLY DEFERRED
FOR EACH ROW
WHEN (NEW.order_id IS NOT NULL AND NEW.status IN ('succeeded', 'refunded'))
EXECUTE FUNCTION public.check_order_payment_state();

COMMIT;

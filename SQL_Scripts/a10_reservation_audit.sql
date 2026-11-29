-- A10: harden the shared row audit writer and install application audit triggers.
-- Apply after B11 and A09. No table changes or historical data rewrites.
BEGIN;

CREATE OR REPLACE FUNCTION public.write_audit_log()
RETURNS TRIGGER
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
    v_old JSONB;
    v_new JSONB;
    v_entity_id BIGINT;
    v_actor_id BIGINT;
    v_ignored_keys TEXT[] := ARRAY['updated_at'];
    v_changed_at TIMESTAMPTZ := CURRENT_TIMESTAMP;
BEGIN
    IF TG_OP = 'INSERT' THEN
        v_new := TO_JSONB(NEW);
        v_entity_id := (v_new ->> TG_ARGV[0])::BIGINT;
    ELSIF TG_OP = 'UPDATE' THEN
        v_old := TO_JSONB(OLD);
        v_new := TO_JSONB(NEW);
        v_entity_id := (v_new ->> TG_ARGV[0])::BIGINT;
        IF TG_TABLE_NAME IN ('reservations', 'users', 'sessions', 'food_orders', 'order_items') THEN
            -- Wallet-only changes already have a ledger audit. Compare before
            -- sanitizing so a password change still creates a redacted event.
            IF TG_TABLE_NAME = 'users' THEN
                v_ignored_keys := v_ignored_keys || ARRAY['balance'];
            END IF;
            IF (v_old - v_ignored_keys) = (v_new - v_ignored_keys) THEN
                RETURN NEW;
            END IF;
        END IF;
    ELSE
        v_old := TO_JSONB(OLD);
        v_entity_id := (v_old ->> TG_ARGV[0])::BIGINT;
    END IF;

    IF TG_TABLE_NAME IN ('reservations', 'users', 'sessions', 'food_orders', 'order_items') THEN
        -- Record the actual event time, not the transaction start before a lock wait.
        v_changed_at := CLOCK_TIMESTAMP();
    END IF;
    -- Custom settings are writable by the login. Only trust database operators
    -- with the writer owner's privileges, never the application role or row owner.
    IF SESSION_USER <> 'pcclub_app'
       AND CURRENT_SETTING('role', TRUE) IS DISTINCT FROM 'pcclub_app'
       AND PG_HAS_ROLE(SESSION_USER, CURRENT_USER, 'USAGE') THEN
        v_actor_id := NULLIF(CURRENT_SETTING('app.user_id', TRUE), '')::BIGINT;
        IF TG_TABLE_NAME = 'users' AND TG_OP = 'DELETE' AND v_actor_id = v_entity_id THEN
            v_actor_id := NULL; -- The actor FK cannot reference the just-deleted user.
        END IF;
    END IF;

    -- B11's prepare_audit_entry sanitizes payloads; its append-only guards
    -- protect this same audit_log. An error propagates and aborts the change.
    INSERT INTO public.audit_log(entity_name, entity_id, operation, old_data, new_data,
                          actor_user_id, changed_at)
    VALUES (TG_TABLE_NAME, v_entity_id, TG_OP, v_old, v_new,
            v_actor_id, v_changed_at);

    IF TG_OP = 'DELETE' THEN
        RETURN OLD;
    END IF;
    RETURN NEW;
END;
$$;
REVOKE EXECUTE ON FUNCTION public.write_audit_log() FROM PUBLIC;

-- Keep the existing trigger names and a single writer per table, including
-- direct SQL. Replacing a binding repairs it without duplicating audit events.
CREATE OR REPLACE TRIGGER trg_audit_tariffs
AFTER INSERT OR UPDATE OR DELETE ON public.tariffs
FOR EACH ROW EXECUTE FUNCTION public.write_audit_log('tariff_id');
ALTER TABLE public.tariffs ENABLE TRIGGER trg_audit_tariffs;

CREATE OR REPLACE TRIGGER trg_audit_products
AFTER INSERT OR UPDATE OR DELETE ON public.products
FOR EACH ROW EXECUTE FUNCTION public.write_audit_log('product_id');
ALTER TABLE public.products ENABLE TRIGGER trg_audit_products;

CREATE OR REPLACE TRIGGER trg_audit_discounts
AFTER INSERT OR UPDATE OR DELETE ON public.discounts
FOR EACH ROW EXECUTE FUNCTION public.write_audit_log('discount_id');
ALTER TABLE public.discounts ENABLE TRIGGER trg_audit_discounts;

CREATE OR REPLACE TRIGGER trg_audit_reservations
AFTER INSERT OR UPDATE OR DELETE ON public.reservations
FOR EACH ROW EXECUTE FUNCTION public.write_audit_log('reservation_id');
ALTER TABLE public.reservations ENABLE TRIGGER trg_audit_reservations;

CREATE OR REPLACE TRIGGER trg_audit_users
AFTER INSERT OR UPDATE OR DELETE ON public.users
FOR EACH ROW EXECUTE FUNCTION public.write_audit_log('user_id');
ALTER TABLE public.users ENABLE TRIGGER trg_audit_users;

CREATE OR REPLACE TRIGGER trg_audit_sessions
AFTER INSERT OR UPDATE OR DELETE ON public.sessions
FOR EACH ROW EXECUTE FUNCTION public.write_audit_log('session_id');
ALTER TABLE public.sessions ENABLE TRIGGER trg_audit_sessions;

CREATE OR REPLACE TRIGGER trg_audit_food_orders
AFTER INSERT OR UPDATE OR DELETE ON public.food_orders
FOR EACH ROW EXECUTE FUNCTION public.write_audit_log('order_id');
ALTER TABLE public.food_orders ENABLE TRIGGER trg_audit_food_orders;

CREATE OR REPLACE TRIGGER trg_audit_order_items
AFTER INSERT OR UPDATE OR DELETE ON public.order_items
FOR EACH ROW EXECUTE FUNCTION public.write_audit_log('order_item_id');
ALTER TABLE public.order_items ENABLE TRIGGER trg_audit_order_items;

COMMIT;

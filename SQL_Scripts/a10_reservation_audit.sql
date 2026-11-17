-- A10: reuse the existing reservation audit trigger and shared audit writer.
-- Apply after B11 and A09. No table changes or historical data rewrites.
BEGIN;

CREATE OR REPLACE FUNCTION public.write_audit_log()
RETURNS TRIGGER
LANGUAGE plpgsql
SET search_path = public, pg_catalog
AS $$
DECLARE
    v_old JSONB;
    v_new JSONB;
    v_entity_id BIGINT;
    v_actor_id BIGINT;
    v_changed_at TIMESTAMPTZ := CURRENT_TIMESTAMP;
BEGIN
    IF TG_OP = 'INSERT' THEN
        v_new := TO_JSONB(NEW);
        v_entity_id := (v_new ->> TG_ARGV[0])::BIGINT;
    ELSIF TG_OP = 'UPDATE' THEN
        v_old := TO_JSONB(OLD);
        v_new := TO_JSONB(NEW);
        v_entity_id := (v_new ->> TG_ARGV[0])::BIGINT;
        -- Go already skips idempotent reservation writes. Direct SQL must
        -- also avoid events whose only difference is the technical timestamp.
        IF TG_TABLE_NAME = 'reservations'
           AND ((v_old - 'updated_at') IS NOT DISTINCT FROM (v_new - 'updated_at')) THEN
            RETURN NEW;
        END IF;
    ELSE
        v_old := TO_JSONB(OLD);
        v_entity_id := (v_old ->> TG_ARGV[0])::BIGINT;
    END IF;

    IF TG_TABLE_NAME = 'reservations' THEN
        -- CURRENT_TIMESTAMP is the transaction start, possibly before a lock
        -- wait. Record the actual event time without changing other entities.
        v_changed_at := CLOCK_TIMESTAMP();
    END IF;
    -- Only a trusted server/SQL caller may supply this transaction-local
    -- identity. A reservation owner is not automatically its initiator;
    -- without authenticated context app.user_id is unset and the actor is NULL.
    v_actor_id := NULLIF(CURRENT_SETTING('app.user_id', TRUE), '')::BIGINT;

    -- B11's prepare_audit_entry sanitizes payloads; its append-only guards
    -- protect this same audit_log. An error propagates and aborts the change.
    INSERT INTO audit_log(entity_name, entity_id, operation, old_data, new_data,
                          actor_user_id, changed_at)
    VALUES (TG_TABLE_NAME, v_entity_id, TG_OP, v_old, v_new,
            v_actor_id, v_changed_at);

    IF TG_OP = 'DELETE' THEN
        RETURN OLD;
    END IF;
    RETURN NEW;
END;
$$;

-- Keep the existing trigger name and single writer, including direct SQL.
-- Replacing its definition repairs missing/incomplete bindings without adding
-- another audit trigger or leaving duplicate events after repeated upgrades.
CREATE OR REPLACE TRIGGER trg_audit_reservations
AFTER INSERT OR UPDATE OR DELETE ON public.reservations
FOR EACH ROW EXECUTE FUNCTION public.write_audit_log('reservation_id');
ALTER TABLE public.reservations ENABLE TRIGGER trg_audit_reservations;

COMMIT;

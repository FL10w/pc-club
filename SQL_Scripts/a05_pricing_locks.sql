-- A05: serialize tariff/discount edits with direct SQL session creation too.
-- No pricing calculations or table definitions are changed.
BEGIN;

CREATE OR REPLACE FUNCTION lock_session_pricing()
RETURNS TRIGGER
LANGUAGE plpgsql
SET search_path = public, pg_catalog
AS $$
BEGIN
    PERFORM 1 FROM tariffs WHERE tariff_id = NEW.tariff_id FOR SHARE;
    IF NEW.discount_id IS NOT NULL THEN
        PERFORM 1 FROM discounts WHERE discount_id = NEW.discount_id FOR SHARE;
    END IF;
    RETURN NEW;
END;
$$;

-- PostgreSQL orders triggers of the same kind by name: lock pricing BEFORE
-- trg_validate_session_rules reads it and locks the place. Go uses this order.
DROP TRIGGER IF EXISTS trg_lock_session_pricing ON sessions;
CREATE TRIGGER trg_lock_session_pricing
BEFORE INSERT ON sessions
FOR EACH ROW EXECUTE FUNCTION lock_session_pricing();

COMMIT;

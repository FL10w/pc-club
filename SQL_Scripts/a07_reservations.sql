-- A07: add lifecycle safety while preserving the exclusion constraint.
BEGIN;

CREATE OR REPLACE FUNCTION public.protect_reservation_state()
RETURNS TRIGGER
LANGUAGE plpgsql
SET search_path = public, pg_catalog
AS $$
DECLARE v_checked_at TIMESTAMPTZ;
BEGIN
    IF NEW.user_id IS DISTINCT FROM OLD.user_id THEN
        RAISE EXCEPTION 'Reservation owner is immutable'
            USING ERRCODE='23514', CONSTRAINT='a07_reservation_state';
    END IF;
    -- API writers already acquire these parents before the reservation row.
    -- Direct SQL updates also synchronize with session creation. A conflicting
    -- inverse-order SQL writer may receive PostgreSQL deadlock/serialization error.
    PERFORM 1 FROM places
     WHERE place_id IN (OLD.place_id, NEW.place_id)
     ORDER BY place_id FOR UPDATE;
    -- statement_timestamp() predates a lock wait. Recheck the actual clock
    -- only after acquiring the parents before enforcing time transitions.
    v_checked_at := clock_timestamp();

    IF NEW.place_id IS NOT DISTINCT FROM OLD.place_id
       AND NEW.starts_at IS NOT DISTINCT FROM OLD.starts_at
       AND NEW.ends_at IS NOT DISTINCT FROM OLD.ends_at
       AND NEW.status IS NOT DISTINCT FROM OLD.status
       AND NEW.note IS NOT DISTINCT FROM OLD.note THEN
        RETURN NEW;
    END IF;
    IF OLD.status NOT IN ('pending','confirmed')
       OR EXISTS (SELECT 1 FROM sessions WHERE reservation_id=OLD.reservation_id) THEN
        RAISE EXCEPTION 'Terminal or used reservation is immutable'
            USING ERRCODE='23514', CONSTRAINT='a07_reservation_state';
    END IF;
    IF (NEW.place_id IS DISTINCT FROM OLD.place_id
        OR NEW.starts_at IS DISTINCT FROM OLD.starts_at
        OR NEW.ends_at IS DISTINCT FROM OLD.ends_at)
       AND OLD.starts_at < v_checked_at THEN
        RAISE EXCEPTION 'A reservation that has started cannot be rescheduled'
            USING ERRCODE='23514', CONSTRAINT='a07_reservation_state';
    END IF;
    IF NEW.status IS DISTINCT FROM OLD.status THEN
        IF NEW.place_id IS DISTINCT FROM OLD.place_id
           OR NEW.starts_at IS DISTINCT FROM OLD.starts_at
           OR NEW.ends_at IS DISTINCT FROM OLD.ends_at
           OR NEW.note IS DISTINCT FROM OLD.note THEN
            RAISE EXCEPTION 'Change status separately from reservation details'
                USING ERRCODE='23514', CONSTRAINT='a07_reservation_state';
        END IF;
        IF NEW.status='confirmed' AND OLD.status='pending'
           AND OLD.starts_at >= v_checked_at THEN
            RETURN NEW;
        ELSIF NEW.status='cancelled' THEN
            RETURN NEW;
        ELSIF NEW.status='completed' AND OLD.status='confirmed'
              AND OLD.ends_at <= v_checked_at THEN
            RETURN NEW;
        ELSIF NEW.status='no_show' AND OLD.starts_at <= v_checked_at THEN
            RETURN NEW;
        END IF;
        RAISE EXCEPTION 'Invalid reservation status transition: % -> %',OLD.status,NEW.status
            USING ERRCODE='23514', CONSTRAINT='a07_reservation_state';
    END IF;
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS trg_a07_reservation_state ON public.reservations;
CREATE TRIGGER trg_a07_reservation_state
BEFORE UPDATE ON public.reservations
FOR EACH ROW EXECUTE FUNCTION public.protect_reservation_state();

CREATE OR REPLACE FUNCTION public.validate_reservation_availability()
RETURNS TRIGGER
LANGUAGE plpgsql
SET search_path = public, pg_catalog
AS $$
DECLARE
    v_place_status VARCHAR(20);
    v_checked_at TIMESTAMPTZ;
BEGIN
    IF TG_OP='UPDATE' THEN
        IF NEW.user_id IS DISTINCT FROM OLD.user_id THEN
            RAISE EXCEPTION 'Cannot transfer an existing reservation to another user'
                USING ERRCODE='23514';
        END IF;
        -- A note-only update does not create a new claim on a place or period.
        IF NEW.place_id IS NOT DISTINCT FROM OLD.place_id
           AND NEW.starts_at IS NOT DISTINCT FROM OLD.starts_at
           AND NEW.ends_at IS NOT DISTINCT FROM OLD.ends_at
           AND NEW.status IS NOT DISTINCT FROM OLD.status THEN
            RETURN NEW;
        END IF;
    END IF;
    IF NEW.status IN ('pending','confirmed') THEN
        SELECT status INTO v_place_status FROM places WHERE place_id=NEW.place_id FOR UPDATE;
        IF NOT FOUND OR v_place_status<>'active' THEN
            RAISE EXCEPTION 'Cannot reserve an inactive or missing place %',NEW.place_id USING ERRCODE='23514';
        END IF;
        v_checked_at := clock_timestamp();
        IF NOT EXISTS (SELECT 1 FROM devices WHERE place_id=NEW.place_id AND status='working') THEN
            RAISE EXCEPTION 'Place % has no working computer',NEW.place_id USING ERRCODE='23514';
        END IF;
        IF NOT EXISTS (SELECT 1 FROM places p JOIN zones z ON z.zone_id=p.zone_id WHERE p.place_id=NEW.place_id AND z.is_active) THEN
            RAISE EXCEPTION 'Place % belongs to an inactive zone',NEW.place_id USING ERRCODE='23514';
        END IF;
        IF NOT EXISTS (SELECT 1 FROM users WHERE user_id=NEW.user_id AND status='active') THEN
            RAISE EXCEPTION 'Blocked user cannot book a place' USING ERRCODE='23514';
        END IF;
        -- Match A06: an overdue active session has no known end until completed.
        IF EXISTS (
            SELECT 1 FROM sessions s WHERE s.place_id=NEW.place_id AND s.status='active'
              AND tstzrange(s.started_at,
                  CASE WHEN s.planned_end_at<=v_checked_at THEN NULL::timestamptz ELSE s.planned_end_at END,'[)')
                  && tstzrange(NEW.starts_at,NEW.ends_at,'[)')
        ) THEN
            RAISE EXCEPTION 'Place % already has an active session in this interval',NEW.place_id USING ERRCODE='23514';
        END IF;
    END IF;
    RETURN NEW;
END;
$$;

CREATE OR REPLACE TRIGGER trg_validate_reservation_availability
BEFORE INSERT OR UPDATE OF user_id, place_id, starts_at, ends_at, status ON public.reservations
FOR EACH ROW EXECUTE FUNCTION public.validate_reservation_availability();

COMMIT;

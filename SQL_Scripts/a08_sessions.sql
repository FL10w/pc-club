-- A08: complete the existing session lifecycle without changing payment logic.
-- Apply after a07_reservations.sql. All objects are repeatable; no table changes.
BEGIN;

CREATE OR REPLACE FUNCTION public.lock_session_claim()
RETURNS TRIGGER
LANGUAGE plpgsql
SET search_path = public, pg_catalog
AS $$
BEGIN
    -- Match API writers: owner -> place -> reservation -> pricing. In
    -- particular, cancellation cannot race a reservation-backed session start.
    PERFORM 1 FROM users WHERE user_id=NEW.user_id FOR UPDATE;
    PERFORM 1 FROM places WHERE place_id=NEW.place_id FOR UPDATE;
    IF NEW.reservation_id IS NOT NULL THEN
        PERFORM 1 FROM reservations WHERE reservation_id=NEW.reservation_id FOR UPDATE;
    END IF;
    -- validate_session_rules retains owner/place/interval/status checks;
    -- unique indexes retain one active session per user and per place.
    RETURN NEW;
END;
$$;

-- PostgreSQL orders BEFORE INSERT triggers alphabetically. Acquire the
-- resource parents before trg_lock_session_pricing and trg_validate_session_rules.
DROP TRIGGER IF EXISTS trg_a08_lock_session_claim ON public.sessions;
CREATE TRIGGER trg_a08_lock_session_claim
BEFORE INSERT ON public.sessions
FOR EACH ROW EXECUTE FUNCTION public.lock_session_claim();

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
    PERFORM 1 FROM places
     WHERE place_id IN (OLD.place_id, NEW.place_id)
     ORDER BY place_id FOR UPDATE;
    v_checked_at := clock_timestamp();

    IF NEW.place_id IS NOT DISTINCT FROM OLD.place_id
       AND NEW.starts_at IS NOT DISTINCT FROM OLD.starts_at
       AND NEW.ends_at IS NOT DISTINCT FROM OLD.ends_at
       AND NEW.status IS NOT DISTINCT FROM OLD.status
       AND NEW.note IS NOT DISTINCT FROM OLD.note THEN
        RETURN NEW;
    END IF;

    -- The only exception to A07's used-reservation guard: the matching
    -- session has actually completed. Its AFTER UPDATE trigger performs this
    -- update in the same transaction, including when play ends early.
    -- No caller-controlled flag or actor identity can bypass the guard.
    IF OLD.status IN ('pending','confirmed') AND NEW.status='completed'
       AND NEW.place_id IS NOT DISTINCT FROM OLD.place_id
       AND NEW.starts_at IS NOT DISTINCT FROM OLD.starts_at
       AND NEW.ends_at IS NOT DISTINCT FROM OLD.ends_at
       AND NEW.note IS NOT DISTINCT FROM OLD.note
       AND EXISTS (
           SELECT 1 FROM sessions s
            WHERE s.reservation_id=OLD.reservation_id
              AND s.user_id=OLD.user_id AND s.place_id=OLD.place_id
              AND s.status='completed' AND s.ended_at IS NOT NULL
       ) THEN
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

CREATE OR REPLACE FUNCTION public.complete_session_reservation()
RETURNS TRIGGER
LANGUAGE plpgsql
SET search_path = public, pg_catalog
AS $$
BEGIN
    IF OLD.status='active' AND NEW.status='completed'
       AND NEW.reservation_id IS NOT NULL THEN
        UPDATE reservations SET status='completed'
         WHERE reservation_id=NEW.reservation_id
           AND user_id=NEW.user_id AND place_id=NEW.place_id
           AND status IN ('pending','confirmed');
        IF NOT FOUND THEN
            RAISE EXCEPTION 'Session reservation cannot be completed'
                USING ERRCODE='23514', CONSTRAINT='a08_session_reservation_state';
        END IF;
    END IF;
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS trg_a08_complete_session_reservation ON public.sessions;
CREATE TRIGGER trg_a08_complete_session_reservation
AFTER UPDATE OF status ON public.sessions
FOR EACH ROW EXECUTE FUNCTION public.complete_session_reservation();

CREATE OR REPLACE FUNCTION public.validate_session_status_change()
RETURNS TRIGGER
LANGUAGE plpgsql
SET search_path = public, pg_catalog
AS $$
BEGIN
    IF OLD.status<>'active'
       AND (NEW.status IS DISTINCT FROM OLD.status
            OR NEW.ended_at IS DISTINCT FROM OLD.ended_at) THEN
        RAISE EXCEPTION 'A terminal session cannot be changed'
            USING ERRCODE='23514', CONSTRAINT='a08_session_state';
    END IF;
    IF NEW.status IS DISTINCT FROM OLD.status
       AND (OLD.status<>'active' OR NEW.status NOT IN ('completed','cancelled')) THEN
        RAISE EXCEPTION 'Invalid session status transition: % -> %',OLD.status,NEW.status
            USING ERRCODE='23514', CONSTRAINT='a08_session_state';
    END IF;
    RETURN NEW;
END;
$$;

-- Include ended_at so an UPDATE of the end time alone is checked too.
DROP TRIGGER IF EXISTS trg_validate_session_status_change ON public.sessions;
CREATE TRIGGER trg_validate_session_status_change
BEFORE UPDATE OF status, ended_at ON public.sessions
FOR EACH ROW EXECUTE FUNCTION public.validate_session_status_change();

COMMIT;

-- A09: protect the shared place-lock protocol from stale transaction snapshots.
-- Apply after A08. Existing exclusion/unique constraints and lifecycle/payment
-- triggers remain the authorities for business conflicts. No table/data changes.
BEGIN;

CREATE OR REPLACE FUNCTION public.require_claim_read_committed()
RETURNS TRIGGER
LANGUAGE plpgsql
SET search_path = public, pg_catalog
AS $$
BEGIN
    -- A place row lock serializes writers, but does not create a new row
    -- version. Under REPEATABLE READ a waiter can therefore keep a snapshot
    -- from before the previous claim committed. Mixing SERIALIZABLE with
    -- READ COMMITTED writers has the same gap: not every writer participates
    -- in SSI. PostgreSQL's READ UNCOMMITTED has READ COMMITTED semantics.
    -- The Go claim services explicitly begin READ COMMITTED transactions;
    -- this guard protects direct SQL writers and future alternative clients.
    IF current_setting('transaction_isolation') NOT IN ('read committed','read uncommitted') THEN
        RAISE EXCEPTION 'Reservation and session writes require READ COMMITTED isolation'
            USING ERRCODE='0A000', CONSTRAINT='a09_claim_isolation',
                  HINT='Restart the whole transaction with READ COMMITTED before changing reservations or sessions.';
    END IF;
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS trg_a09_claim_isolation ON public.reservations;
CREATE TRIGGER trg_a09_claim_isolation
BEFORE INSERT OR UPDATE ON public.reservations
FOR EACH ROW EXECUTE FUNCTION public.require_claim_read_committed();

DROP TRIGGER IF EXISTS trg_a09_claim_isolation ON public.sessions;
CREATE TRIGGER trg_a09_claim_isolation
BEFORE INSERT OR UPDATE ON public.sessions
FOR EACH ROW EXECUTE FUNCTION public.require_claim_read_committed();

COMMIT;

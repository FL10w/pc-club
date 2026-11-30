\set ON_ERROR_STOP on
BEGIN;
\if :{?upgrade_booking}
-- Existing coursework-simple database, with the application stopped.
LOCK TABLE reservations IN ACCESS EXCLUSIVE MODE;
UPDATE reservations SET status='confirmed' WHERE status='pending';
ALTER TABLE reservations
    ALTER COLUMN status SET DEFAULT 'confirmed',
    DROP CONSTRAINT reservations_status_check,
    DROP CONSTRAINT no_overlapping_bookings,
    ADD CONSTRAINT reservations_status_check CHECK (status IN ('confirmed','completed','cancelled')),
    ADD CONSTRAINT no_overlapping_bookings EXCLUDE USING gist (
        place_id WITH =, tstzrange(starts_at, ends_at, '[)') WITH &&
    ) WHERE (status = 'confirmed');
\ir pricing.sql
\ir operations.sql
DROP FUNCTION IF EXISTS change_booking(bigint,text);
DROP FUNCTION IF EXISTS calculate_order_total(bigint);
DROP FUNCTION IF EXISTS report_reservation_trends(timestamptz,timestamptz);
DROP FUNCTION IF EXISTS refresh_daily_revenue();
REVOKE EXECUTE ON FUNCTION cancel_booking(bigint) FROM PUBLIC;
SELECT 'GRANT EXECUTE ON FUNCTION cancel_booking(bigint) TO pcclub_app'
WHERE EXISTS (SELECT FROM pg_roles WHERE rolname='pcclub_app') \gexec
\else
\ir schema.sql
\ir migration_pricing.sql
\ir pricing.sql
\ir operations.sql
\ir reports.sql
\endif
COMMIT;

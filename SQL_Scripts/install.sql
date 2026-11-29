-- A NEW, EMPTY database only. Paths are relative to this script, not the CWD.
-- psql -v ON_ERROR_STOP=1 -d pcclub -f SQL_Scripts/install.sql
\set ON_ERROR_STOP on
\ir create_comp_club.sql
\ir b10_routines.sql
\ir b10_integrity.sql
\ir b11_financial_audit.sql
\ir b12_performance.sql
\ir a05_pricing_locks.sql
\ir a06_availability.sql
\ir a07_reservations.sql
\ir a08_sessions.sql
\ir a09_concurrency.sql
\ir a10_reservation_audit.sql
\ir a11_performance.sql
\ir order_integrity.sql
\ir operational_reports.sql

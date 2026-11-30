\set ON_ERROR_STOP on
BEGIN;
\ir schema.sql
\ir migration_pricing.sql
\ir pricing.sql
\ir operations.sql
\ir reports.sql
COMMIT;

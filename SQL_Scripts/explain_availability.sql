-- A06 read-only diagnostics. Run against your own representative test database.
-- No configuration, table, index or booking changes are made here.
\set ON_ERROR_STOP on

EXPLAIN (ANALYZE, BUFFERS)
SELECT place_id, zone_id, zone_name, place_number, device_id, cpu, gpu, ram_gb
FROM public.find_available_places(
    statement_timestamp() + INTERVAL '30 minutes',
    statement_timestamp() + INTERVAL '90 minutes', NULL)
ORDER BY place_id ASC LIMIT 50 OFFSET 0;

-- Set this to an existing test zone to study zone-filtered search.
\set availability_zone_id 1
EXPLAIN (ANALYZE, BUFFERS)
SELECT place_id, zone_id, zone_name, place_number, device_id, cpu, gpu, ram_gb
FROM public.find_available_places(
    statement_timestamp() + INTERVAL '30 minutes',
    statement_timestamp() + INTERVAL '90 minutes', :availability_zone_id)
ORDER BY place_id ASC LIMIT 50 OFFSET 0;

-- A larger OFFSET must still examine skipped matching rows.
EXPLAIN (ANALYZE, BUFFERS)
SELECT place_id, zone_id, zone_name, place_number, device_id, cpu, gpu, ram_gb
FROM public.find_available_places(
    statement_timestamp() + INTERVAL '30 minutes',
    statement_timestamp() + INTERVAL '90 minutes', NULL)
ORDER BY place_id ASC LIMIT 50 OFFSET 2000;

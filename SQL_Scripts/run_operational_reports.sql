-- After installing operational_reports.sql, run:
-- psql -v ON_ERROR_STOP=1 -d pcclub -f SQL_Scripts/run_operational_reports.sql
-- Optional -v parameters: report_from/report_to (RFC3339), report_limit/report_offset.
-- The interval is [from,to); Moscow calendar dates are used for daily cohorts.
\set ON_ERROR_STOP on
\if :{?report_from}
\else
 SELECT (date_trunc('month',statement_timestamp())-interval '1 month')::text AS report_from \gset
\endif
\if :{?report_to}
\else
 SELECT statement_timestamp()::text AS report_to \gset
\endif
\if :{?report_limit}
\else
 \set report_limit 50
\endif
\if :{?report_offset}
\else
 \set report_offset 0
\endif
SELECT set_config('reports.from', :'report_from', false),
       set_config('reports.to', :'report_to', false),
       set_config('reports.limit', :'report_limit', false),
       set_config('reports.offset', :'report_offset', false);
DO $$ BEGIN
 IF current_setting('reports.to')::timestamptz <= current_setting('reports.from')::timestamptz
    OR current_setting('reports.to')::timestamptz-current_setting('reports.from')::timestamptz > interval '366 days'
    OR current_setting('reports.limit')::integer NOT BETWEEN 1 AND 100
    OR current_setting('reports.offset')::integer < 0 THEN
  RAISE EXCEPTION 'Invalid report interval or pagination' USING ERRCODE='22023';
 END IF;
END $$;

SELECT * FROM public.report_zone_utilization(:'report_from', :'report_to')
ORDER BY rank,zone_id LIMIT :'report_limit' OFFSET :'report_offset';

SELECT to_char(r.day::timestamp,'YYYY-MM-DD') AS day,
       zone_id,zone_name,total,pending,confirmed,completed,cancelled,no_show,
       previous_day_total,day_change,rolling_7_day_average,average_lead_minutes
FROM public.report_reservation_trends(:'report_from', :'report_to') r
ORDER BY r.day DESC,zone_id LIMIT :'report_limit' OFFSET :'report_offset';

SELECT * FROM public.report_tariff_usage(:'report_from', :'report_to')
ORDER BY rank,tariff_id LIMIT :'report_limit' OFFSET :'report_offset';

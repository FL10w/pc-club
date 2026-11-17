-- Three operational reports complement the five financial reports.sql reports.
-- Run with psql -v ON_ERROR_STOP=1 -f SQL_Scripts/operational_reports.sql.
-- Optional parameters: report_from/report_to (RFC3339), report_limit/report_offset.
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

-- OPERATIONAL_REPORT_1: installed-capacity utilization by zone; clipped union of actual session intervals prevents double counting.
WITH clipped AS (
    SELECT s.place_id, GREATEST(s.started_at,:'report_from'::timestamptz) AS starts_at,
           LEAST(COALESCE(s.ended_at,statement_timestamp()),:'report_to'::timestamptz) AS ends_at
    FROM sessions s
    WHERE s.started_at < :'report_to' AND COALESCE(s.ended_at,statement_timestamp()) > :'report_from'
), ranges AS (
    SELECT place_id,COUNT(*)::bigint AS session_count,
           range_agg(tstzrange(starts_at,ends_at,'[)')) AS occupied
    FROM clipped WHERE ends_at > starts_at GROUP BY place_id
), place_usage AS (
    SELECT r.place_id,r.session_count,
           SUM(EXTRACT(EPOCH FROM (upper(part)-lower(part)))) AS occupied_seconds
    FROM ranges r CROSS JOIN LATERAL unnest(r.occupied) part
    GROUP BY r.place_id,r.session_count
), zone_totals AS (
    SELECT z.zone_id,z.name AS zone_name,COUNT(p.place_id)::bigint AS place_count,
           COALESCE(SUM(u.session_count),0)::bigint AS session_count,
           COALESCE(SUM(u.occupied_seconds),0) AS occupied_seconds,
           COUNT(p.place_id)*EXTRACT(EPOCH FROM (:'report_to'::timestamptz-:'report_from'::timestamptz)) AS capacity_seconds
    FROM zones z LEFT JOIN places p ON p.zone_id=z.zone_id
    LEFT JOIN place_usage u ON u.place_id=p.place_id GROUP BY z.zone_id,z.name
)
SELECT DENSE_RANK() OVER (ORDER BY COALESCE(occupied_seconds/NULLIF(capacity_seconds,0),0) DESC)::bigint,
       zone_id,zone_name,place_count,session_count,
       ROUND(occupied_seconds/60,2)::float8,ROUND(capacity_seconds/60,2)::float8,
       ROUND(100*occupied_seconds/NULLIF(capacity_seconds,0),2)::float8
FROM zone_totals ORDER BY 1,zone_id LIMIT :'report_limit' OFFSET :'report_offset';

-- OPERATIONAL_REPORT_2: creation-day cohorts and current reservation outcomes; zero days, LAG and seven-day trend.
WITH days AS (
    SELECT d::date AS day FROM generate_series(
        ((:'report_from'::timestamptz AT TIME ZONE 'Europe/Moscow')::date)::timestamp,
        (((:'report_to'::timestamptz-interval '1 microsecond') AT TIME ZONE 'Europe/Moscow')::date)::timestamp,
        interval '1 day') d
), cohorts AS (
    SELECT (r.created_at AT TIME ZONE 'Europe/Moscow')::date AS day,p.zone_id,
           COUNT(*)::bigint AS total,
           COUNT(*) FILTER (WHERE r.status='pending')::bigint AS pending,
           COUNT(*) FILTER (WHERE r.status='confirmed')::bigint AS confirmed,
           COUNT(*) FILTER (WHERE r.status='completed')::bigint AS completed,
           COUNT(*) FILTER (WHERE r.status='cancelled')::bigint AS cancelled,
           COUNT(*) FILTER (WHERE r.status='no_show')::bigint AS no_show,
           AVG(EXTRACT(EPOCH FROM (r.starts_at-r.created_at))/60) AS average_lead_minutes
    FROM reservations r JOIN places p ON p.place_id=r.place_id
    WHERE r.created_at >= :'report_from' AND r.created_at < :'report_to'
    GROUP BY 1,p.zone_id
), complete_days AS (
    SELECT d.day,z.zone_id,z.name AS zone_name,
           COALESCE(c.total,0) AS total,COALESCE(c.pending,0) AS pending,
           COALESCE(c.confirmed,0) AS confirmed,COALESCE(c.completed,0) AS completed,
           COALESCE(c.cancelled,0) AS cancelled,COALESCE(c.no_show,0) AS no_show,
           c.average_lead_minutes
    FROM days d CROSS JOIN zones z LEFT JOIN cohorts c ON c.day=d.day AND c.zone_id=z.zone_id
), trends AS (
    SELECT *,LAG(total) OVER (PARTITION BY zone_id ORDER BY day) AS previous_day_total,
           AVG(total) OVER (PARTITION BY zone_id ORDER BY day ROWS BETWEEN 6 PRECEDING AND CURRENT ROW) AS rolling_average
    FROM complete_days
)
SELECT to_char(day::timestamp,'YYYY-MM-DD'),zone_id,zone_name,total,pending,confirmed,completed,cancelled,no_show,
       previous_day_total,(total-previous_day_total)::bigint,
       ROUND(rolling_average,2)::float8,ROUND(average_lead_minutes,2)::float8
FROM trends ORDER BY day DESC,zone_id LIMIT :'report_limit' OFFSET :'report_offset';

-- OPERATIONAL_REPORT_3: session starts by tariff; saved duration, distinct players, rank and share.
WITH usage AS (
    SELECT tariff_id,COUNT(*)::bigint AS session_count,COUNT(DISTINCT user_id)::bigint AS unique_users,
           COUNT(*) FILTER (WHERE status='completed')::bigint AS completed,
           COUNT(*) FILTER (WHERE status='active')::bigint AS active,
           COUNT(*) FILTER (WHERE status='cancelled')::bigint AS cancelled,
           SUM(duration_minutes)::bigint AS booked_minutes,AVG(duration_minutes) AS average_booked_minutes
    FROM sessions WHERE started_at >= :'report_from' AND started_at < :'report_to' GROUP BY tariff_id
), totals AS (
    SELECT t.tariff_id,t.zone_id,z.name AS zone_name,t.name AS tariff_name,
           COALESCE(u.session_count,0) AS session_count,COALESCE(u.unique_users,0) AS unique_users,
           COALESCE(u.completed,0) AS completed,COALESCE(u.active,0) AS active,
           COALESCE(u.cancelled,0) AS cancelled,COALESCE(u.booked_minutes,0) AS booked_minutes,
           u.average_booked_minutes
    FROM tariffs t JOIN zones z ON z.zone_id=t.zone_id LEFT JOIN usage u ON u.tariff_id=t.tariff_id
)
SELECT DENSE_RANK() OVER (ORDER BY session_count DESC)::bigint,
       tariff_id,zone_id,zone_name,tariff_name,session_count,unique_users,completed,active,cancelled,
       booked_minutes,ROUND(average_booked_minutes,2)::float8,
       ROUND(100.0*session_count/NULLIF(SUM(session_count) OVER (),0),2)::float8
FROM totals ORDER BY 1,tariff_id LIMIT :'report_limit' OFFSET :'report_offset';


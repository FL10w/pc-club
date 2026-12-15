CREATE VIEW v_payment_revenue AS
SELECT payment_id, (paid_at AT TIME ZONE 'Europe/Moscow')::date AS day,
       CASE WHEN session_id IS NULL THEN 'order' ELSE 'session' END AS source, amount
FROM payments;

CREATE MATERIALIZED VIEW mv_daily_revenue AS
SELECT day, source, count(*) AS payment_count, sum(amount) AS revenue
FROM v_payment_revenue GROUP BY day, source;
CREATE UNIQUE INDEX daily_revenue_key ON mv_daily_revenue(day,source);

CREATE OR REPLACE FUNCTION public.report_zone_utilization(p_from timestamptz, p_to timestamptz)
RETURNS TABLE (
    rank bigint, zone_id bigint, zone_name varchar, place_count bigint,
    session_count bigint, occupied_minutes float8, capacity_minutes float8,
    utilization_percent float8
)
LANGUAGE sql STABLE
BEGIN ATOMIC
WITH clipped AS (
    SELECT s.place_id, GREATEST(s.started_at,p_from) AS starts_at,
           LEAST(COALESCE(s.ended_at,LEAST(s.planned_end_at,statement_timestamp())),p_to) AS ends_at
    FROM public.sessions s
    WHERE s.started_at < p_to AND COALESCE(s.ended_at,statement_timestamp()) > p_from
), ranges AS (
    SELECT place_id,COUNT(*)::bigint AS session_count,
           range_agg(tstzrange(starts_at,ends_at,'[)')) AS occupied
    FROM clipped WHERE ends_at > starts_at GROUP BY place_id
), place_usage AS (
    SELECT place_id, session_count,
           (SELECT SUM(EXTRACT(EPOCH FROM upper(part) - lower(part)))
            FROM unnest(occupied) AS part) AS occupied_seconds
    FROM ranges
), zone_totals AS (
    SELECT z.zone_id,z.name AS zone_name,COUNT(p.place_id)::bigint AS place_count,
           COALESCE(SUM(u.session_count),0)::bigint AS session_count,
           COALESCE(SUM(u.occupied_seconds),0) AS occupied_seconds,
           COUNT(p.place_id)*EXTRACT(EPOCH FROM (p_to-p_from)) AS capacity_seconds
    FROM public.zones z LEFT JOIN public.places p ON p.zone_id=z.zone_id
    LEFT JOIN place_usage u ON u.place_id=p.place_id GROUP BY z.zone_id,z.name
)
SELECT DENSE_RANK() OVER (ORDER BY COALESCE(occupied_seconds/NULLIF(capacity_seconds,0),0) DESC)::bigint,
       zone_id,zone_name,place_count,session_count,
       ROUND(occupied_seconds/60,2)::float8,ROUND(capacity_seconds/60,2)::float8,
       ROUND(100*occupied_seconds/NULLIF(capacity_seconds,0),2)::float8
FROM zone_totals;
END;

CREATE OR REPLACE FUNCTION public.report_tariff_usage(p_from timestamptz, p_to timestamptz)
RETURNS TABLE (
    rank bigint, tariff_id bigint, zone_id bigint, zone_name varchar, tariff_name varchar,
    session_count bigint, unique_users bigint, completed_sessions bigint,
    active_sessions bigint, booked_minutes bigint,
    average_booked_minutes float8, share_percent float8
)
LANGUAGE sql STABLE
BEGIN ATOMIC
WITH totals AS (
    SELECT t.tariff_id, t.zone_id, z.name AS zone_name, t.name AS tariff_name,
           count(s.session_id) AS session_count,
           count(DISTINCT s.user_id) AS unique_users,
           count(*) FILTER (WHERE s.status = 'completed') AS completed,
           count(*) FILTER (WHERE s.status = 'active') AS active,
           coalesce(sum(s.duration_minutes), 0) AS booked_minutes,
           avg(s.duration_minutes) AS average_booked_minutes
    FROM public.tariffs t
    JOIN public.zones z ON z.zone_id = t.zone_id
    LEFT JOIN public.sessions s ON s.tariff_id = t.tariff_id
        AND s.started_at >= p_from AND s.started_at < p_to
    GROUP BY t.tariff_id, t.zone_id, z.name, t.name
)
SELECT DENSE_RANK() OVER (ORDER BY session_count DESC)::bigint,
       tariff_id,zone_id,zone_name,tariff_name,session_count,unique_users,completed,active,
       booked_minutes,ROUND(average_booked_minutes,2)::float8,
       ROUND(100.0*session_count/NULLIF(SUM(session_count) OVER (),0),2)::float8
FROM totals;
END;

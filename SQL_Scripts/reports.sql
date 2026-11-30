
CREATE VIEW v_order_totals AS
SELECT o.order_id, o.user_id, o.status, coalesce(sum(i.quantity*i.unit_price),0) AS total
FROM food_orders o LEFT JOIN order_items i USING(order_id)
GROUP BY o.order_id;

CREATE VIEW v_payment_revenue AS
SELECT payment_id, (paid_at AT TIME ZONE 'Europe/Moscow')::date AS day,
       CASE WHEN session_id IS NULL THEN 'order' ELSE 'session' END AS source, amount
FROM payments;

CREATE MATERIALIZED VIEW mv_daily_revenue AS
SELECT day, source, count(*) AS payment_count, sum(amount) AS revenue
FROM v_payment_revenue GROUP BY day, source;
CREATE UNIQUE INDEX daily_revenue_key ON mv_daily_revenue(day,source);

CREATE FUNCTION refresh_daily_revenue() RETURNS void
LANGUAGE sql SET search_path = pg_catalog, public, pg_temp AS $$
    REFRESH MATERIALIZED VIEW mv_daily_revenue;
$$;

-- Install after the base schema. See queries.sql for psql examples.
-- Callers order and paginate the complete results, after ranks and trends are computed.

-- Current registered places define installed capacity. Unioning clipped session
-- intervals per place prevents double counting overlapping historical sessions.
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
    SELECT r.place_id,r.session_count,
           SUM(EXTRACT(EPOCH FROM (upper(part)-lower(part)))) AS occupied_seconds
    FROM ranges r CROSS JOIN LATERAL unnest(r.occupied) part
    GROUP BY r.place_id,r.session_count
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

-- Moscow creation-day cohorts track current reservation outcomes. Zero days
-- participate in LAG and the seven-day moving average.
CREATE OR REPLACE FUNCTION public.report_reservation_trends(p_from timestamptz, p_to timestamptz)
RETURNS TABLE (
    day date, zone_id bigint, zone_name varchar, total bigint, pending bigint,
    confirmed bigint, completed bigint, cancelled bigint,
    previous_day_total bigint, day_change bigint, rolling_7_day_average float8,
    average_lead_minutes float8
)
LANGUAGE sql STABLE
BEGIN ATOMIC
WITH days AS (
    SELECT d::date AS day FROM generate_series(
        ((p_from AT TIME ZONE 'Europe/Moscow')::date)::timestamp,
        (((p_to-interval '1 microsecond') AT TIME ZONE 'Europe/Moscow')::date)::timestamp,
        interval '1 day') d
), cohorts AS (
    SELECT (r.created_at AT TIME ZONE 'Europe/Moscow')::date AS day,p.zone_id,
           COUNT(*)::bigint AS total,
           COUNT(*) FILTER (WHERE r.status='pending')::bigint AS pending,
           COUNT(*) FILTER (WHERE r.status='confirmed')::bigint AS confirmed,
           COUNT(*) FILTER (WHERE r.status='completed')::bigint AS completed,
           COUNT(*) FILTER (WHERE r.status='cancelled')::bigint AS cancelled,
           AVG(EXTRACT(EPOCH FROM (r.starts_at-r.created_at))/60) AS average_lead_minutes
    FROM public.reservations r JOIN public.places p ON p.place_id=r.place_id
    WHERE r.created_at >= p_from AND r.created_at < p_to
    GROUP BY 1,p.zone_id
), complete_days AS (
    SELECT d.day,z.zone_id,z.name AS zone_name,
           COALESCE(c.total,0) AS total,COALESCE(c.pending,0) AS pending,
           COALESCE(c.confirmed,0) AS confirmed,COALESCE(c.completed,0) AS completed,
           COALESCE(c.cancelled,0) AS cancelled,c.average_lead_minutes
    FROM days d CROSS JOIN public.zones z LEFT JOIN cohorts c ON c.day=d.day AND c.zone_id=z.zone_id
), trends AS (
    SELECT *,LAG(total) OVER (PARTITION BY zone_id ORDER BY day) AS previous_day_total,
           AVG(total) OVER (PARTITION BY zone_id ORDER BY day ROWS BETWEEN 6 PRECEDING AND CURRENT ROW) AS rolling_average
    FROM complete_days
)
SELECT day,zone_id,zone_name,total,pending,confirmed,completed,cancelled,
       previous_day_total,(total-previous_day_total)::bigint,
       ROUND(rolling_average,2)::float8,ROUND(average_lead_minutes,2)::float8
FROM trends;
END;

-- Session starts by tariff; saved duration, distinct players, rank and share.
CREATE OR REPLACE FUNCTION public.report_tariff_usage(p_from timestamptz, p_to timestamptz)
RETURNS TABLE (
    rank bigint, tariff_id bigint, zone_id bigint, zone_name varchar, tariff_name varchar,
    session_count bigint, unique_users bigint, completed_sessions bigint,
    active_sessions bigint, booked_minutes bigint,
    average_booked_minutes float8, share_percent float8
)
LANGUAGE sql STABLE
BEGIN ATOMIC
WITH usage AS (
    SELECT tariff_id,COUNT(*)::bigint AS session_count,COUNT(DISTINCT user_id)::bigint AS unique_users,
           COUNT(*) FILTER (WHERE status='completed')::bigint AS completed,
           COUNT(*) FILTER (WHERE status='active')::bigint AS active,
           SUM(duration_minutes)::bigint AS booked_minutes,AVG(duration_minutes) AS average_booked_minutes
    FROM public.sessions WHERE started_at >= p_from AND started_at < p_to GROUP BY tariff_id
), totals AS (
    SELECT t.tariff_id,t.zone_id,z.name AS zone_name,t.name AS tariff_name,
           COALESCE(u.session_count,0) AS session_count,COALESCE(u.unique_users,0) AS unique_users,
           COALESCE(u.completed,0) AS completed,COALESCE(u.active,0) AS active,
           COALESCE(u.booked_minutes,0) AS booked_minutes,
           u.average_booked_minutes
    FROM public.tariffs t JOIN public.zones z ON z.zone_id=t.zone_id LEFT JOIN usage u ON u.tariff_id=t.tariff_id
)
SELECT DENSE_RANK() OVER (ORDER BY session_count DESC)::bigint,
       tariff_id,zone_id,zone_name,tariff_name,session_count,unique_users,completed,active,
       booked_minutes,ROUND(average_booked_minutes,2)::float8,
       ROUND(100.0*session_count/NULLIF(SUM(session_count) OVER (),0),2)::float8
FROM totals;
END;


-- Weekend takes precedence over the weekday bands. The busy factor is independent.
-- The candidate is counted. The ratio is compared before rounding for display.
CREATE OR REPLACE FUNCTION calculate_session_price(p_place bigint, p_tariff bigint, p_start timestamptz)
RETURNS TABLE (
    duration_minutes integer, base_price numeric, time_multiplier numeric,
    occupancy_multiplier numeric, zone_load_percent numeric, total_price numeric
)
LANGUAGE sql STABLE
SET search_path = pg_catalog, public, pg_temp
AS $$
    WITH selected AS (
        SELECT p.zone_id, t.duration_minutes, t.price,
               p_start AT TIME ZONE 'Europe/Moscow' AS local_start
        FROM places p
        JOIN zones z USING (zone_id)
        JOIN tariffs t USING (zone_id)
        WHERE p.place_id = p_place AND t.tariff_id = p_tariff
          AND p.status = 'active' AND z.is_active AND t.is_active
    ), loads AS (
        SELECT x.zone_id, 100.0 * count(*) FILTER (
            WHERE p.place_id = p_place OR s.session_id IS NOT NULL
        ) / count(*) AS percent
        FROM selected x
        JOIN places p ON p.zone_id = x.zone_id AND p.status = 'active'
        LEFT JOIN sessions s ON s.place_id = p.place_id AND s.status = 'active'
            AND s.started_at <= p_start AND s.planned_end_at > p_start
        GROUP BY x.zone_id
    )
    SELECT x.duration_minutes, x.price, band.multiplier,
           factor.busy, round(l.percent, 2), round(x.price * band.multiplier * factor.busy, 2)
    FROM selected x
    JOIN loads l USING (zone_id)
    JOIN pricing_rules busy ON busy.rule_code = 'busy'
    LEFT JOIN pricing_rules weekend ON weekend.rule_code = 'weekend'
    LEFT JOIN pricing_rules evening ON evening.rule_code = 'evening'
    LEFT JOIN pricing_rules weekday_day ON weekday_day.rule_code = 'weekday_day'
    LEFT JOIN pricing_rules ordinary ON ordinary.rule_code = 'ordinary'
    CROSS JOIN LATERAL (
        SELECT CASE
            WHEN extract(isodow FROM x.local_start) >= 6
                THEN coalesce(weekend.multiplier, ordinary.multiplier)
            WHEN x.local_start::time >= evening.starts_local AND x.local_start::time < evening.ends_local
                THEN evening.multiplier
            WHEN x.local_start::time >= weekday_day.starts_local AND x.local_start::time < weekday_day.ends_local
                THEN weekday_day.multiplier
            ELSE ordinary.multiplier
        END
    ) band(multiplier)
    CROSS JOIN LATERAL (
        SELECT CASE WHEN l.percent >= busy.min_load_percent THEN busy.multiplier ELSE 1.00 END
    ) factor(busy)
    WHERE band.multiplier IS NOT NULL;
$$;

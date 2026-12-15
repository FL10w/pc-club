CREATE OR REPLACE FUNCTION calculate_session_price(p_place bigint, p_tariff bigint, p_start timestamptz)
RETURNS TABLE (
    duration_minutes integer, base_price numeric, time_multiplier numeric,
    occupancy_multiplier numeric, zone_load_percent numeric, total_price numeric
)
LANGUAGE plpgsql STABLE
SET search_path = pg_catalog, public, pg_temp
AS $$
DECLARE
    v_zone bigint;
    local_start timestamp := p_start AT TIME ZONE 'Europe/Moscow';
    busy pricing_rules;
BEGIN
    SELECT p.zone_id, t.duration_minutes, t.price
    INTO v_zone, duration_minutes, base_price
    FROM places p
    JOIN zones z USING (zone_id)
    JOIN tariffs t USING (zone_id)
    WHERE p.place_id = p_place AND t.tariff_id = p_tariff
      AND p.status = 'active' AND z.is_active AND t.is_active;
    IF NOT FOUND THEN
        RETURN;
    END IF;

    IF extract(isodow FROM local_start) >= 6 THEN
        SELECT multiplier INTO time_multiplier FROM pricing_rules WHERE rule_code = 'weekend';
    ELSE
        SELECT multiplier INTO time_multiplier
        FROM pricing_rules
        WHERE rule_code IN ('evening', 'weekday_day')
          AND local_start::time >= starts_local AND local_start::time < ends_local
        ORDER BY (rule_code = 'evening') DESC
        LIMIT 1;
    END IF;
    IF time_multiplier IS NULL THEN
        SELECT multiplier INTO time_multiplier FROM pricing_rules WHERE rule_code = 'ordinary';
    END IF;

    SELECT * INTO busy FROM pricing_rules WHERE rule_code = 'busy';
    IF NOT FOUND OR time_multiplier IS NULL THEN
        RETURN;
    END IF;

    SELECT 100.0 * count(*) FILTER (WHERE p.place_id = p_place OR s.session_id IS NOT NULL) / count(*)
    INTO zone_load_percent
    FROM places p
    LEFT JOIN sessions s ON s.place_id = p.place_id AND s.status = 'active'
        AND s.started_at <= p_start AND s.planned_end_at > p_start
    WHERE p.zone_id = v_zone AND p.status = 'active';

    occupancy_multiplier := 1.00;
    IF zone_load_percent >= busy.min_load_percent THEN
        occupancy_multiplier := busy.multiplier;
    END IF;
    zone_load_percent := round(zone_load_percent, 2);
    total_price := round(base_price * time_multiplier * occupancy_multiplier, 2);
    RETURN NEXT;
END;
$$;

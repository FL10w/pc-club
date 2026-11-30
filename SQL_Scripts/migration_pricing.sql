
-- Apply in a transaction after schema.sql, including on a populated v1 database.
-- Old session amounts are unchanged. NULL means the old price has no breakdown.
ALTER TABLE sessions
    ADD COLUMN time_multiplier numeric(5,2) CHECK (time_multiplier > 0),
    ADD COLUMN occupancy_multiplier numeric(5,2) CHECK (occupancy_multiplier > 0),
    ADD COLUMN zone_load_percent numeric(5,2) CHECK (zone_load_percent BETWEEN 0 AND 100),
    ADD CONSTRAINT session_pricing_snapshot CHECK (
        num_nonnulls(time_multiplier, occupancy_multiplier, zone_load_percent) IN (0,3)
        AND (time_multiplier IS NULL OR total_price = round(base_price * time_multiplier * occupancy_multiplier, 2))
    );

CREATE TABLE pricing_rules (
    rule_code text PRIMARY KEY,
    multiplier numeric(5,2) NOT NULL CHECK (multiplier > 0),
    starts_local time,
    ends_local time,
    min_load_percent smallint CHECK (min_load_percent BETWEEN 1 AND 100),
    CHECK (
        (rule_code IN ('weekday_day','evening') AND starts_local IS NOT NULL
            AND ends_local IS NOT NULL AND starts_local < ends_local AND min_load_percent IS NULL)
        OR (rule_code IN ('ordinary','weekend') AND num_nonnulls(starts_local, ends_local, min_load_percent) = 0)
        OR (rule_code = 'busy' AND starts_local IS NULL AND ends_local IS NULL AND min_load_percent IS NOT NULL)
    )
);

INSERT INTO pricing_rules VALUES
    ('weekday_day', 0.80, '00:00', '16:00', NULL),
    ('ordinary',    1.00, NULL, NULL, NULL),
    ('evening',     1.20, '18:00', '23:00', NULL),
    ('weekend',     1.15, NULL, NULL, NULL),
    ('busy',        1.25, NULL, NULL, 80);

\set ON_ERROR_STOP on
\if :{?rows}
\else
\set rows 120000
\endif
-- Run in a separate empty installed database. All data and index changes roll back.
BEGIN;
SET LOCAL jit=off;
INSERT INTO zones(zone_id,name) VALUES(900000,'Benchmark');
INSERT INTO places(place_id,zone_id,place_number)
SELECT 900000+g,900000,g FROM generate_series(1,100) g;
INSERT INTO tariffs(tariff_id,zone_id,name,duration_minutes,price)
VALUES(900000,900000,'1 hour',60,200);
INSERT INTO users(user_id,username,email)
SELECT 900000+g,'bench-'||g,'bench-'||g||'@example.test' FROM generate_series(1,1000) g;

INSERT INTO reservations(reservation_id,user_id,place_id,starts_at,ends_at,status,created_at)
SELECT 900000+g,900001+g%1000,900001+g%100,ts,ts+interval '1 hour','completed',ts-interval '1 day'
FROM generate_series(1,:rows) g CROSS JOIN LATERAL
    (SELECT timestamptz '2024-01-01 00:00+03'+g*interval '5 minutes' AS ts) times;
INSERT INTO sessions(session_id,user_id,place_id,tariff_id,reservation_id,duration_minutes,
    started_at,planned_end_at,ended_at,base_price,total_price,status)
SELECT reservation_id,user_id,place_id,900000,reservation_id,60,starts_at,ends_at,ends_at,200,200,'completed'
FROM reservations WHERE reservation_id > 900000;
INSERT INTO payments(payment_id,user_id,session_id,amount,method,paid_at)
SELECT session_id,user_id,session_id,200,'card',started_at FROM sessions WHERE session_id > 900000;
SELECT (SELECT count(*) FROM reservations) AS reservations,
       (SELECT count(*) FROM sessions) AS sessions,(SELECT count(*) FROM payments) AS payments;
ANALYZE reservations;
ANALYZE sessions;
ANALYZE payments;

-- Keep integrity indexes in both runs. Remove only the three list indexes.
DROP INDEX reservations_user_start, sessions_place_start, payments_user_date;
PREPARE booking_history AS SELECT to_jsonb(t) FROM reservations t
    WHERE user_id=900042 ORDER BY starts_at DESC,reservation_id LIMIT 50;
PREPARE place_history AS SELECT to_jsonb(t) FROM sessions t
    WHERE place_id=900042 ORDER BY started_at DESC,session_id LIMIT 50;
PREPARE payment_history AS SELECT to_jsonb(t) FROM payments t
    WHERE user_id=900042 ORDER BY paid_at DESC,payment_id LIMIT 50;

\echo === Before / booking history ===
EXPLAIN (ANALYZE, BUFFERS) EXECUTE booking_history;
\echo === Before / place history ===
EXPLAIN (ANALYZE, BUFFERS) EXECUTE place_history;
\echo === Before / payment history ===
EXPLAIN (ANALYZE, BUFFERS) EXECUTE payment_history;

CREATE INDEX reservations_user_start ON reservations(user_id,starts_at DESC,reservation_id);
CREATE INDEX sessions_place_start ON sessions(place_id,started_at DESC,session_id);
CREATE INDEX payments_user_date ON payments(user_id,paid_at DESC,payment_id);

\echo === After / booking history ===
EXPLAIN (ANALYZE, BUFFERS) EXECUTE booking_history;
\echo === After / place history ===
EXPLAIN (ANALYZE, BUFFERS) EXECUTE place_history;
\echo === After / payment history ===
EXPLAIN (ANALYZE, BUFFERS) EXECUTE payment_history;
ROLLBACK;

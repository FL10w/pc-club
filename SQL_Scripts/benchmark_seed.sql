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
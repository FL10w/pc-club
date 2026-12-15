\set ON_ERROR_STOP on
BEGIN;
INSERT INTO zones(name,description) VALUES ('Standard','Основной зал'),('VIP','Игровые станции премиум');
INSERT INTO places(zone_id,place_number,status)
SELECT zone_id,n,CASE WHEN n=10 THEN 'maintenance' ELSE 'active' END
FROM zones CROSS JOIN generate_series(1,10) n ORDER BY zone_id,n;
INSERT INTO devices(place_id,inventory_code,cpu,gpu,ram_gb,status)
SELECT place_id,'PC-'||place_id,'Ryzen 5','RTX 4060',32,
       CASE WHEN status='maintenance' THEN 'maintenance' ELSE 'working' END FROM places;
INSERT INTO tariffs(zone_id,name,duration_minutes,price)
SELECT zone_id,'1 час',60,CASE WHEN name='Standard' THEN 200 ELSE 350 END FROM zones;
INSERT INTO tariffs(zone_id,name,duration_minutes,price)
SELECT zone_id,'2 часа',120,CASE WHEN name='Standard' THEN 380 ELSE 650 END FROM zones;
INSERT INTO users(username,email)
SELECT 'player'||g,'player'||g||'@example.test' FROM generate_series(1,50) g;
INSERT INTO products(sku,name,category,price,stock_quantity) VALUES
    ('WATER','Вода','Напитки',70,500),('COLA','Кола','Напитки',110,500),('CHIPS','Чипсы','Снеки',130,500),
    ('JUICE','Сок','Напитки',90,0);

CREATE TEMP TABLE history ON COMMIT DROP AS
SELECT p.place_id,u.user_id,t.tariff_id,t.duration_minutes,
       date_trunc('day',now(),'Europe/Moscow') - interval '31 days'
       + (g-1)/7 * interval '1 day' + interval '10 hours' + (g-1)%7 * interval '2 hours' AS starts_at, g
FROM generate_series(1,210) g
JOIN places p ON p.place_id=1+(g%9)+CASE WHEN g%4=0 THEN 10 ELSE 0 END
JOIN tariffs t ON t.zone_id=p.zone_id AND t.duration_minutes=CASE WHEN g%3=0 THEN 120 ELSE 60 END
JOIN users u ON u.user_id=1+g%50;

INSERT INTO reservations(user_id,place_id,starts_at,ends_at,status,created_at)
SELECT user_id,place_id,starts_at,starts_at+make_interval(mins => duration_minutes),
       CASE WHEN (g+(g-1)/7)%7=0 THEN 'cancelled' ELSE 'completed' END,starts_at-interval '1 day'
FROM history ORDER BY g;

INSERT INTO sessions(user_id,place_id,tariff_id,reservation_id,duration_minutes,
    started_at,planned_end_at,ended_at,base_price,total_price,status,
    time_multiplier,occupancy_multiplier,zone_load_percent)
SELECT h.user_id,h.place_id,h.tariff_id,r.reservation_id,h.duration_minutes,h.starts_at,
       r.ends_at,r.ends_at-make_interval(mins => h.g%12),q.base_price,q.total_price,'completed',
       q.time_multiplier,q.occupancy_multiplier,q.zone_load_percent
FROM history h JOIN reservations r USING (user_id,place_id,starts_at)
CROSS JOIN calculate_session_price(h.place_id,h.tariff_id,h.starts_at) q
WHERE r.status='completed' ORDER BY h.g;

INSERT INTO payments(user_id,session_id,amount,method,paid_at)
SELECT user_id,session_id,total_price,CASE WHEN session_id%3=0 THEN 'cash' ELSE 'card' END,started_at FROM sessions;

INSERT INTO food_orders(user_id,session_id,status,created_at)
SELECT user_id,session_id,CASE WHEN session_id%10=0 THEN 'cancelled' ELSE 'new' END,
       started_at+interval '10 minutes' FROM sessions;
INSERT INTO order_items(order_id,product_id,quantity,unit_price)
SELECT o.order_id,p.product_id,1+(o.order_id%2),p.price
FROM food_orders o JOIN products p ON p.product_id=1+o.order_id%3
    OR (o.order_id%4=0 AND p.sku='WATER' AND o.order_id%3<>0);
UPDATE food_orders SET status='paid',paid_at=created_at+interval '1 minute'
WHERE status='new' AND order_id%5<>0;
INSERT INTO payments(user_id,order_id,amount,method,paid_at)
SELECT o.user_id,o.order_id,v.total,'card',o.paid_at
FROM food_orders o JOIN v_order_totals v USING(order_id) WHERE o.status='paid';

SELECT book_place(1,2,now()+interval '1 day',now()+interval '1 day 2 hours','Пробная бронь');
SELECT session_id FROM start_session(3,19,4,NULL,'card');
UPDATE users SET status='inactive' WHERE username='player50';
REFRESH MATERIALIZED VIEW mv_daily_revenue;
COMMIT;

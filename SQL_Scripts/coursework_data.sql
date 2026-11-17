-- Demonstration dataset for the coursework: >1000 operational rows, no audit
-- rows counted toward that minimum. Run ONCE after install.sql in an empty DB.
-- Existing demo_data.sql remains the small fixture used by legacy report tests.
\set ON_ERROR_STOP on
BEGIN ISOLATION LEVEL READ COMMITTED;
SET LOCAL search_path = public, pg_catalog;

DO $$
DECLARE t record; has_rows boolean;
BEGIN
    FOR t IN SELECT tablename FROM pg_tables WHERE schemaname='public' LOOP
        EXECUTE format('SELECT EXISTS(SELECT 1 FROM public.%I)',t.tablename) INTO has_rows;
        IF has_rows THEN RAISE EXCEPTION 'coursework_data.sql requires an empty database; table % contains rows',t.tablename; END IF;
    END LOOP;
END;
$$;

INSERT INTO users(user_id,username,email,password_hash)
SELECT g,'course-user-'||g,'course-'||g||'@example.test','DEMO-ACCOUNT-NO-PASSWORD-LOGIN'
FROM generate_series(1,120) g;
INSERT INTO zones(zone_id,name,description) VALUES
    (1,'Standard','Coursework demonstration'),(2,'VIP','Coursework demonstration'),(3,'Tournament','Coursework demonstration');
INSERT INTO places(place_id,zone_id,place_number)
SELECT g,((g-1)%3)+1,((g-1)/3)+1 FROM generate_series(1,24) g;
INSERT INTO devices(device_id,place_id,inventory_code,cpu,gpu,ram_gb,storage_gb,operating_system)
SELECT g,g,'COURSE-PC-'||g,'Ryzen 5 7600','GeForce RTX 4060',16,1000,'Windows 11' FROM generate_series(1,24) g;
INSERT INTO tariffs(tariff_id,zone_id,name,duration_minutes,price)
SELECT g,g,'One hour',60,100+g*50 FROM generate_series(1,3) g;
INSERT INTO discounts(name,code,discount_type,value,valid_from)
VALUES ('Student discount','COURSE-STUDENT','percent',10,clock_timestamp()-interval '1 year');
INSERT INTO products(product_id,sku,name,category,price,stock_quantity) VALUES
    (1,'COURSE-WATER','Water','Drinks',50,1000),(2,'COURSE-COLA','Cola','Drinks',100,1000),
    (3,'COURSE-CHIPS','Chips','Snacks',120,1000),(4,'COURSE-SANDWICH','Sandwich','Food',180,1000),
    (5,'COURSE-TEA','Tea','Drinks',60,1000),(6,'COURSE-COFFEE','Coffee','Drinks',90,1000);

-- Six hundred visits on 25 different days: a place has at most one visit per
-- day. Saved prices match its tariff; all mandatory payment triggers remain on.
INSERT INTO sessions(session_id,user_id,place_id,tariff_id,duration_minutes,
                     started_at,planned_end_at,ended_at,base_price,discount_amount,total_price,status)
SELECT g,((g-1)%120)+1,p.place_id,p.zone_id,60,
       stamp,stamp+interval '1 hour',stamp+CASE WHEN g%20=0 THEN interval '15 minutes' ELSE interval '1 hour' END,
       t.price,0,t.price,CASE WHEN g%20=0 THEN 'cancelled' ELSE 'completed' END
FROM generate_series(1,600) g JOIN places p ON p.place_id=((g-1)%24)+1 JOIN tariffs t ON t.tariff_id=p.zone_id
CROSS JOIN LATERAL (SELECT date_trunc('day',statement_timestamp())-interval '30 days'+((g-1)/24)*interval '1 day'+interval '12 hours' AS stamp) d;
INSERT INTO payments(user_id,session_id,amount,purpose,method,status,paid_at,created_at,external_reference)
SELECT user_id,session_id,total_price,'session',CASE WHEN session_id%2=0 THEN 'cash' ELSE 'card' END,
       'succeeded',started_at,started_at,'COURSE-SESSION-'||session_id FROM sessions;

INSERT INTO reservations(reservation_id,user_id,place_id,starts_at,ends_at,status,note,created_at,updated_at)
SELECT g,((g-1)%120)+1,((g-1)%24)+1,
       stamp,stamp+interval '1 hour',CASE WHEN g%5=0 THEN 'no_show' WHEN g%3=0 THEN 'cancelled' ELSE 'completed' END,
       'Historical demonstration reservation',stamp-interval '1 day',stamp+interval '1 hour'
FROM generate_series(1,300) g
CROSS JOIN LATERAL (SELECT date_trunc('day',statement_timestamp())-interval '45 days'+((g-1)/24)*interval '1 day'+interval '10 hours' AS stamp) d;
INSERT INTO reservations(reservation_id,user_id,place_id,starts_at,ends_at,status,note)
SELECT 300+g,60+g,4+g,date_trunc('day',statement_timestamp())+interval '1 day 12 hours',
       date_trunc('day',statement_timestamp())+interval '1 day 13 hours',CASE WHEN g%2=0 THEN 'pending' ELSE 'confirmed' END,
       'Future demonstration reservation' FROM generate_series(1,10) g;

-- Current sessions are paid atomically; their places do not have future claims.
INSERT INTO sessions(session_id,user_id,place_id,tariff_id,duration_minutes,started_at,planned_end_at,base_price,discount_amount,total_price)
SELECT 600+g,g,g,g,60,statement_timestamp()-interval '5 minutes',statement_timestamp()+interval '55 minutes',t.price,0,t.price
FROM generate_series(1,3) g JOIN tariffs t ON t.tariff_id=g;
INSERT INTO payments(user_id,session_id,amount,purpose,method,status,paid_at,external_reference)
SELECT user_id,session_id,total_price,'session','cash','succeeded',statement_timestamp(),'COURSE-SESSION-'||session_id
FROM sessions WHERE session_id>600;

-- Draft, cancelled and paid multi-line orders exercise the real stock trigger.
INSERT INTO food_orders(order_id,user_id,note)
SELECT g,((g-1)%120)+1,'Coursework multi-product order' FROM generate_series(1,60) g;
INSERT INTO order_items(order_id,product_id,quantity,unit_price)
SELECT o.order_id,p.product_id,1,p.price FROM food_orders o CROSS JOIN products p WHERE p.product_id IN (1,3);
UPDATE food_orders SET status='cancelled' WHERE order_id>40;
INSERT INTO payments(user_id,order_id,amount,purpose,method,status,paid_at,external_reference)
SELECT o.user_id,o.order_id,sum(i.quantity*i.unit_price),'order','cash','succeeded',clock_timestamp(),'COURSE-ORDER-'||o.order_id
FROM food_orders o JOIN order_items i USING(order_id) WHERE o.order_id<=20 GROUP BY o.user_id,o.order_id;
UPDATE food_orders SET status='paid' WHERE order_id<=20;

-- Credit three example wallets via the existing payment/ledger mechanism.
INSERT INTO payments(user_id,amount,purpose,method,status,paid_at,external_reference)
SELECT g,1000,'topup','card','succeeded',clock_timestamp(),'COURSE-TOPUP-'||g FROM generate_series(1,3) g;
INSERT INTO balance_transactions(user_id,payment_id,transaction_type,amount,balance_after)
SELECT user_id,payment_id,'topup',amount,0 FROM payments WHERE purpose='topup' AND external_reference LIKE 'COURSE-TOPUP-%';

DO $$
DECLARE t text;
BEGIN
    FOREACH t IN ARRAY ARRAY['users','zones','places','devices','tariffs','products','reservations','sessions','food_orders'] LOOP
        EXECUTE format('SELECT setval(pg_get_serial_sequence(%L,%L),(SELECT max(%I) FROM %I))',
            'public.'||t,CASE t WHEN 'users' THEN 'user_id' WHEN 'zones' THEN 'zone_id' WHEN 'places' THEN 'place_id' WHEN 'devices' THEN 'device_id' WHEN 'tariffs' THEN 'tariff_id' WHEN 'products' THEN 'product_id' WHEN 'reservations' THEN 'reservation_id' WHEN 'sessions' THEN 'session_id' ELSE 'order_id' END,
            CASE t WHEN 'users' THEN 'user_id' WHEN 'zones' THEN 'zone_id' WHEN 'places' THEN 'place_id' WHEN 'devices' THEN 'device_id' WHEN 'tariffs' THEN 'tariff_id' WHEN 'products' THEN 'product_id' WHEN 'reservations' THEN 'reservation_id' WHEN 'sessions' THEN 'session_id' ELSE 'order_id' END,t);
    END LOOP;
END;
$$;
SELECT assert_user_balance(user_id) FROM users;
COMMIT;
REFRESH MATERIALIZED VIEW public.mv_daily_revenue;

SELECT 'users' AS table_name,count(*) AS row_count FROM users
UNION ALL SELECT 'sessions',count(*) FROM sessions
UNION ALL SELECT 'reservations',count(*) FROM reservations
UNION ALL SELECT 'payments',count(*) FROM payments
UNION ALL SELECT 'food_orders',count(*) FROM food_orders
UNION ALL SELECT 'order_items',count(*) FROM order_items;

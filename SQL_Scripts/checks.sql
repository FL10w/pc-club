\set ON_ERROR_STOP on
BEGIN;
SET LOCAL plpgsql.check_asserts = on;
DO $$
DECLARE u bigint; z bigint; p bigint; t bigint; r bigint; s bigint; o bigint; x bigint; y bigint;
        booked_place bigint; booking_id bigint; booked_session bigint; saved_price numeric;
        historical_session bigint;
        quote record; actual numeric; n bigint;
BEGIN
    INSERT INTO products(sku,name,category,price) VALUES ('CRUD-CHECK','Вода','Напитки',50)
    RETURNING product_id INTO x;
    ASSERT (SELECT price FROM products WHERE product_id=x)=50;
    UPDATE products SET price=60 WHERE product_id=x;
    ASSERT (SELECT price FROM products WHERE product_id=x)=60;
    DELETE FROM products WHERE product_id=x;
    ASSERT NOT EXISTS (SELECT FROM products WHERE product_id=x);

    INSERT INTO users(username,email) VALUES('control','control@example.test') RETURNING user_id INTO u;
    INSERT INTO zones(name) VALUES ('Control') RETURNING zone_id INTO z;
    INSERT INTO places(zone_id,place_number)
    SELECT z,g FROM generate_series(1,5) g;
    SELECT place_id INTO p FROM places WHERE zone_id=z AND place_number=1;
    INSERT INTO tariffs(zone_id,name,duration_minutes,price) VALUES(z,'Control 1h',60,100) RETURNING tariff_id INTO t;

    SELECT * INTO STRICT quote FROM calculate_session_price(p,t,'2026-11-23 15:59:59+03');
    ASSERT quote.total_price=80 AND quote.zone_load_percent=20;
    ASSERT (SELECT total_price FROM calculate_session_price(p,t,'2026-11-23 16:00+03'))=100;
    ASSERT (SELECT total_price FROM calculate_session_price(p,t,'2026-11-23 17:59:59+03'))=100;
    ASSERT (SELECT total_price FROM calculate_session_price(p,t,'2026-11-23 18:00+03'))=120;
    ASSERT (SELECT total_price FROM calculate_session_price(p,t,'2026-11-23 22:59:59+03'))=120;
    ASSERT (SELECT total_price FROM calculate_session_price(p,t,'2026-11-23 23:00+03'))=100;
    ASSERT (SELECT total_price FROM calculate_session_price(p,t,'2026-11-28 18:00+03'))=115;

    UPDATE pricing_rules SET starts_local='15:00' WHERE rule_code='evening';
    ASSERT (SELECT total_price FROM calculate_session_price(p,t,'2026-11-23 15:30+03'))=120;
    ASSERT (SELECT total_price FROM calculate_session_price(p,t,'2026-11-29 15:30+03'))=115;
    UPDATE pricing_rules SET starts_local='18:00' WHERE rule_code='evening';

    SELECT b.reservation_id INTO r FROM book_place(u,p,now()+interval '3 hours',now()+interval '4 hours','check') b;
    ASSERT (SELECT status FROM reservations WHERE reservation_id=r)='confirmed';
    BEGIN
        PERFORM book_place(u,p,now()+interval '3 hours 30 minutes',now()+interval '4 hours 30 minutes','overlap');
        RAISE EXCEPTION 'overlap accepted';
    EXCEPTION WHEN exclusion_violation THEN NULL;
    END;
    PERFORM cancel_booking(r);
    ASSERT EXISTS (SELECT FROM audit_log WHERE entity_name='reservations' AND entity_id=r
                   AND operation='INSERT' AND new_data->>'status'='confirmed');
    ASSERT EXISTS (SELECT FROM audit_log WHERE entity_name='reservations' AND entity_id=r
                   AND operation='UPDATE' AND old_data->>'status'='confirmed' AND new_data->>'status'='cancelled');

    UPDATE users SET status='inactive' WHERE user_id=u;
    BEGIN
        PERFORM start_session(u,p,t,NULL,'cash');
        RAISE EXCEPTION 'inactive user started a session';
    EXCEPTION WHEN check_violation THEN NULL;
    END;
    UPDATE users SET status='active' WHERE user_id=u;
    ASSERT NOT EXISTS (SELECT FROM sessions WHERE place_id=p);

    BEGIN
        PERFORM start_session(u,p,t,NULL,'invalid method');
        RAISE EXCEPTION 'bad payment accepted';
    EXCEPTION WHEN check_violation THEN NULL;
    END;
    ASSERT NOT EXISTS (SELECT FROM sessions WHERE place_id=p);
    SELECT q.session_id INTO s FROM start_session(u,p,t,NULL,'cash') q;
    ASSERT (SELECT amount FROM payments WHERE session_id=s)=(SELECT total_price FROM sessions WHERE session_id=s);
    SELECT total_price INTO saved_price FROM sessions WHERE session_id=s;
    UPDATE tariffs SET price=110 WHERE tariff_id=t;
    ASSERT (SELECT total_price FROM sessions WHERE session_id=s)=saved_price;
    ASSERT EXISTS (SELECT FROM audit_log a JOIN payments pay ON pay.payment_id=a.entity_id
                   WHERE a.entity_name='payments' AND pay.session_id=s AND a.operation='INSERT');
    BEGIN
        PERFORM start_session(u,p,t,NULL,'card');
        RAISE EXCEPTION 'duplicate session accepted';
    EXCEPTION WHEN unique_violation THEN NULL;
    END;

    INSERT INTO products(sku,name,category,price,stock_quantity)
    VALUES ('CONTROL-1','Water','Drinks',40,3) RETURNING product_id INTO x;
    INSERT INTO products(sku,name,category,price,stock_quantity)
    VALUES ('CONTROL-2','Juice','Drinks',60,1) RETURNING product_id INTO y;
    SELECT q.order_id INTO o FROM create_order(u,s,'',jsonb_build_array(
        jsonb_build_object('product_id',x,'quantity',2),jsonb_build_object('product_id',y,'quantity',2))) q;
    BEGIN
        PERFORM pay_order(o,'card');
        RAISE EXCEPTION 'insufficient stock accepted';
    EXCEPTION WHEN exclusion_violation THEN NULL;
    END;
    ASSERT (SELECT stock_quantity FROM products WHERE product_id=x)=3;
    ASSERT (SELECT status FROM food_orders WHERE order_id=o)='new';
    ASSERT NOT EXISTS (SELECT FROM payments WHERE order_id=o);
    UPDATE products SET stock_quantity=2 WHERE product_id=y;
    BEGIN
        PERFORM pay_order(o,'invalid method');
        RAISE EXCEPTION 'bad payment accepted';
    EXCEPTION WHEN check_violation THEN NULL;
    END;
    ASSERT (SELECT stock_quantity FROM products WHERE product_id=x)=3;
    ASSERT (SELECT stock_quantity FROM products WHERE product_id=y)=2;
    ASSERT (SELECT status FROM food_orders WHERE order_id=o)='new';
    PERFORM pay_order(o,'card');
    ASSERT (SELECT total FROM v_order_totals WHERE order_id=o)=200;
    ASSERT (SELECT amount FROM payments WHERE order_id=o)=(SELECT total FROM v_order_totals WHERE order_id=o);
    ASSERT (SELECT stock_quantity FROM products WHERE product_id=x)=1;
    PERFORM finish_session(s);

    INSERT INTO food_orders(user_id) VALUES(u) RETURNING order_id INTO o;
    BEGIN
        PERFORM pay_order(o,'cash');
        RAISE EXCEPTION 'empty order accepted';
    EXCEPTION WHEN exclusion_violation THEN NULL;
    END;
    UPDATE products SET price=0 WHERE product_id=x;
    SELECT q.order_id INTO o FROM create_order(u,NULL,'',jsonb_build_array(
        jsonb_build_object('product_id',x,'quantity',1))) q;
    PERFORM pay_order(o,'cash');
    ASSERT (SELECT amount FROM payments WHERE order_id=o)=0;

    SELECT place_id INTO booked_place FROM places WHERE zone_id=z AND place_number=2;
    INSERT INTO reservations(user_id,place_id,starts_at,ends_at,status)
    VALUES(u,booked_place,now()-interval '5 minutes',now()+interval '2 hours','confirmed')
    RETURNING reservation_id INTO booking_id;
    BEGIN
        PERFORM start_session(u,booked_place,t,NULL,'card');
        RAISE EXCEPTION 'walk-in occupied a confirmed booking';
    EXCEPTION WHEN exclusion_violation THEN NULL;
    END;
    BEGIN
        PERFORM start_session(u,booked_place,t,booking_id,'invalid');
        RAISE EXCEPTION 'bad payment accepted';
    EXCEPTION WHEN check_violation THEN NULL;
    END;
    ASSERT (SELECT status FROM reservations WHERE reservation_id=booking_id)='confirmed';
    ASSERT NOT EXISTS(SELECT FROM sessions WHERE reservation_id=booking_id);
    SELECT q.session_id INTO booked_session FROM start_session(u,booked_place,t,booking_id,'card') q;
    ASSERT (SELECT status FROM reservations WHERE reservation_id=booking_id)='completed';
    ASSERT EXISTS(SELECT FROM payments WHERE session_id=booked_session);

    INSERT INTO sessions(user_id,place_id,tariff_id,duration_minutes,started_at,planned_end_at,
                         ended_at,base_price,total_price,status)
    VALUES(u,p,t,60,'2020-01-02 00:10+03','2020-01-02 01:10+03','2020-01-02 01:10+03',100,100,'completed')
    RETURNING session_id INTO historical_session;
    INSERT INTO payments(user_id,session_id,amount,method,paid_at)
    VALUES(u,historical_session,100,'card','2020-01-02 00:10+03');
    SELECT occupied_minutes INTO STRICT actual
    FROM report_zone_utilization('2020-01-02 00:00+03','2020-01-02 02:00+03') WHERE zone_id=z;
    ASSERT actual=60;
    SELECT session_count, booked_minutes INTO STRICT n, actual
    FROM report_tariff_usage('2020-01-02 00:00+03','2020-01-03 00:00+03') WHERE tariff_id=t;
    ASSERT n=1 AND actual=60;
    REFRESH MATERIALIZED VIEW mv_daily_revenue;
    SELECT payment_count, revenue INTO STRICT n, actual
    FROM mv_daily_revenue WHERE day=DATE '2020-01-02' AND source='session';
    ASSERT n=1 AND actual=100;
END;
$$;
ROLLBACK;

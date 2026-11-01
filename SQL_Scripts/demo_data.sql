SET search_path TO public, pg_catalog;

DO $seed$
DECLARE
    v_now TIMESTAMPTZ := CLOCK_TIMESTAMP();
    v_user1 BIGINT;
    v_user2 BIGINT;
    v_standard BIGINT;
    v_vip BIGINT;
    v_standard_place BIGINT;
    v_vip_place BIGINT;
    v_standard_tariff BIGINT;
    v_vip_tariff BIGINT;
    v_discount20 BIGINT;
    v_discount100 BIGINT;
    v_drink BIGINT;
    v_topup_payment BIGINT;
    v_vip_session BIGINT;
    v_vip_payment BIGINT;
    v_free_session BIGINT;
    v_free_payment BIGINT;
    v_order BIGINT;
    v_order_payment BIGINT;
    v_active_session BIGINT;
BEGIN
    INSERT INTO users(username, email, password_hash)
    VALUES ('demo_flow', 'flow.demo@example.test',
        '$2y$10$jRiPkTw1lxRuEady1wmXBu2GEtEF2H86ecNGYuqC1HyQLzaxzP6F2')
    RETURNING user_id INTO v_user1;

    INSERT INTO users(username, email, password_hash)
    VALUES ('demo_guest', 'guest.demo@example.test',
        '$2y$10$jRiPkTw1lxRuEady1wmXBu2GEtEF2H86ecNGYuqC1HyQLzaxzP6F2')
    RETURNING user_id INTO v_user2;

    INSERT INTO zones(name, description)
    VALUES ('Standard', 'Обычные игровые компьютеры')
    RETURNING zone_id INTO v_standard;

    INSERT INTO zones(name, description)
    VALUES ('VIP', 'Игровые компьютеры повышенной мощности')
    RETURNING zone_id INTO v_vip;

    INSERT INTO places(zone_id, place_number)
    VALUES (v_standard, 1)
    RETURNING place_id INTO v_standard_place;

    INSERT INTO places(zone_id, place_number)
    VALUES (v_vip, 1)
    RETURNING place_id INTO v_vip_place;

    INSERT INTO devices(place_id, inventory_code, cpu, gpu, ram_gb, storage_gb, operating_system)
    VALUES
        (v_standard_place, 'DEMO-PC-STD-001', 'Ryzen 5 5600', 'RTX 3060', 16, 512, 'Windows 11'),
        (v_vip_place, 'DEMO-PC-VIP-001', 'Ryzen 7 7800X3D', 'RTX 4070', 32, 1000, 'Windows 11');

    INSERT INTO tariffs(zone_id, name, duration_minutes, price)
    VALUES (v_standard, 'Стандарт, 1 час', 60, 150.00)
    RETURNING tariff_id INTO v_standard_tariff;

    INSERT INTO tariffs(zone_id, name, duration_minutes, price)
    VALUES (v_vip, 'VIP, 1 час', 60, 300.00)
    RETURNING tariff_id INTO v_vip_tariff;

    INSERT INTO discounts(zone_id, name, code, discount_type, value, valid_from, valid_to)
    VALUES (v_vip, 'VIP −20%', 'VIP20', 'percent', 20, v_now - INTERVAL '7 days', v_now + INTERVAL '7 days')
    RETURNING discount_id INTO v_discount20;

    INSERT INTO discounts(zone_id, name, code, discount_type, value, valid_from, valid_to)
    VALUES (v_standard, 'Демо 100% скидки', 'DEMOFREE', 'percent', 100,
            v_now - INTERVAL '7 days', v_now + INTERVAL '7 days')
    RETURNING discount_id INTO v_discount100;

    INSERT INTO products(sku, name, category, price, stock_quantity)
    VALUES ('DRINK-001', 'Энергетик 0.45 л', 'Напитки', 100.00, 20)
    RETURNING product_id INTO v_drink;

    INSERT INTO products(sku, name, category, price, stock_quantity)
    VALUES ('SNACK-001', 'Чипсы', 'Снеки', 80.00, 15);

    INSERT INTO payments(user_id, amount, purpose, method, status, paid_at)
    VALUES (v_user1, 500.00, 'topup', 'card', 'succeeded', v_now)
    RETURNING payment_id INTO v_topup_payment;

    INSERT INTO balance_transactions(user_id, payment_id, transaction_type, amount, balance_after)
    VALUES (v_user1, v_topup_payment, 'topup', 500.00, 0.00);

    INSERT INTO sessions(user_id, place_id, tariff_id, discount_id, duration_minutes,
                         started_at, planned_end_at, ended_at,
                         base_price, discount_amount, total_price, status)
    VALUES (v_user1, v_vip_place, v_vip_tariff, v_discount20, 60,
            v_now - INTERVAL '2 hours', v_now - INTERVAL '1 hour', v_now - INTERVAL '1 hour',
            300.00, 60.00, 240.00, 'completed')
    RETURNING session_id INTO v_vip_session;

    INSERT INTO payments(user_id, session_id, amount, purpose, method, status, paid_at)
    VALUES (v_user1, v_vip_session, 240.00, 'session', 'balance', 'succeeded', v_now)
    RETURNING payment_id INTO v_vip_payment;

    INSERT INTO balance_transactions(user_id, payment_id, transaction_type, amount, balance_after)
    VALUES (v_user1, v_vip_payment, 'session_payment', -240.00, 0.00);

    INSERT INTO food_orders(user_id, session_id, status)
    VALUES (v_user1, v_vip_session, 'new')
    RETURNING order_id INTO v_order;

    INSERT INTO order_items(order_id, product_id, quantity, unit_price)
    VALUES (v_order, v_drink, 1, 100.00);

    INSERT INTO payments(user_id, order_id, amount, purpose, method, status, paid_at)
    VALUES (v_user1, v_order, 100.00, 'order', 'balance', 'succeeded', v_now)
    RETURNING payment_id INTO v_order_payment;

    INSERT INTO balance_transactions(user_id, payment_id, transaction_type, amount, balance_after)
    VALUES (v_user1, v_order_payment, 'order_payment', -100.00, 0.00);

    UPDATE food_orders SET status = 'paid' WHERE order_id = v_order;

    INSERT INTO sessions(user_id, place_id, tariff_id, discount_id, duration_minutes,
                         started_at, planned_end_at, ended_at,
                         base_price, discount_amount, total_price, status)
    VALUES (v_user2, v_standard_place, v_standard_tariff, v_discount100, 60,
            v_now - INTERVAL '3 hours', v_now - INTERVAL '2 hours', v_now - INTERVAL '2 hours',
            150.00, 150.00, 0.00, 'completed')
    RETURNING session_id INTO v_free_session;

    INSERT INTO payments(user_id, session_id, amount, purpose, method, status, paid_at)
    VALUES (v_user2, v_free_session, 0.00, 'session', 'free', 'succeeded', v_now)
    RETURNING payment_id INTO v_free_payment;

    INSERT INTO sessions(user_id, place_id, tariff_id, duration_minutes,
                         started_at, planned_end_at, base_price, discount_amount, total_price, status)
    VALUES (v_user2, v_standard_place, v_standard_tariff, 60,
            v_now - INTERVAL '5 minutes', v_now + INTERVAL '55 minutes',
            150.00, 0.00, 150.00, 'active')
    RETURNING session_id INTO v_active_session;

    INSERT INTO payments(user_id, session_id, amount, purpose, method, status, paid_at)
    VALUES (v_user2, v_active_session, 150.00, 'session', 'cash', 'succeeded', v_now);

    INSERT INTO reservations(user_id, place_id, starts_at, ends_at, status)
    VALUES (v_user2, v_vip_place, v_now + INTERVAL '1 day',
            v_now + INTERVAL '1 day 1 hour', 'confirmed');
END;
$seed$;

REFRESH MATERIALIZED VIEW public.mv_daily_revenue;

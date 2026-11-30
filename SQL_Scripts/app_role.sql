\set ON_ERROR_STOP on
\getenv app_password APP_DB_PASSWORD
\if :{?app_password}
\else
    \echo Set APP_DB_PASSWORD before provisioning.
    SELECT 1/0;
\endif
BEGIN;
SELECT 'CREATE ROLE pcclub_app LOGIN'
WHERE NOT EXISTS (SELECT FROM pg_roles WHERE rolname='pcclub_app') \gexec
ALTER ROLE pcclub_app WITH LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT PASSWORD :'app_password';
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
REVOKE ALL ON ALL FUNCTIONS IN SCHEMA public FROM PUBLIC;
REVOKE ALL ON ALL TABLES IN SCHEMA public FROM pcclub_app;
REVOKE ALL ON ALL SEQUENCES IN SCHEMA public FROM pcclub_app;
REVOKE ALL ON ALL FUNCTIONS IN SCHEMA public FROM pcclub_app;
GRANT USAGE ON SCHEMA public TO pcclub_app;
GRANT SELECT,INSERT,DELETE ON users,zones,devices,tariffs,products TO pcclub_app;
GRANT UPDATE(username,email,status) ON users TO pcclub_app;
GRANT UPDATE(name,description,is_active) ON zones TO pcclub_app;
GRANT UPDATE(place_id,inventory_code,cpu,gpu,ram_gb,storage_gb,operating_system,status) ON devices TO pcclub_app;
GRANT UPDATE(name,duration_minutes,price,is_active) ON tariffs TO pcclub_app;
GRANT UPDATE(sku,name,category,description,price,is_active) ON products TO pcclub_app;
GRANT SELECT ON places,reservations,sessions,food_orders,order_items,payments,pricing_rules,
    v_order_totals,v_payment_revenue,mv_daily_revenue TO pcclub_app;
GRANT USAGE ON SEQUENCE users_user_id_seq,zones_zone_id_seq,devices_device_id_seq,
    tariffs_tariff_id_seq,products_product_id_seq TO pcclub_app;
GRANT EXECUTE ON FUNCTION
    write_place(bigint,jsonb),book_place(bigint,bigint,timestamptz,timestamptz,text),
    change_booking(bigint,text),start_session(bigint,bigint,bigint,bigint,text),finish_session(bigint),
    create_order(bigint,bigint,text,jsonb),pay_order(bigint,text),cancel_order(bigint),restock_product(bigint,integer),
    find_available_places(timestamptz,timestamptz),calculate_session_price(bigint,bigint,timestamptz),
    report_zone_utilization(timestamptz,timestamptz),report_reservation_trends(timestamptz,timestamptz),
    report_tariff_usage(timestamptz,timestamptz)
TO pcclub_app;
COMMIT;

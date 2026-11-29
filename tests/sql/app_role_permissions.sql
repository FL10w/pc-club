-- Run as pcclub_app ONLY in an isolated pcclub_final_role_<random> test DB.
-- Exercise the same table/trigger privileges required by the API; roll back rows.
\set ON_ERROR_STOP on
BEGIN ISOLATION LEVEL READ COMMITTED;

DO $$
DECLARE
    v_user bigint; v_zone bigint; v_place bigint; v_tariff bigint;
    v_topup bigint; v_session bigint; v_session_payment bigint;
    v_product bigint; v_order bigint;
    v_started timestamptz := clock_timestamp();
    v_balance numeric; v_stock integer;
BEGIN
    IF current_database() !~ '^pcclub_final_role_[a-z0-9_]+$'
       OR current_user <> 'pcclub_app' THEN
        RAISE EXCEPTION 'Use pcclub_app in an isolated pcclub_final_role_* database';
    END IF;
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname=current_user
               AND (rolsuper OR rolcreatedb OR rolcreaterole OR rolreplication OR rolbypassrls))
       OR has_database_privilege(current_database(),'CREATE')
       OR has_database_privilege(current_database(),'TEMPORARY')
       OR has_schema_privilege('public','CREATE')
       OR to_regclass('public.v_financial_audit') IS NOT NULL
       OR has_any_column_privilege('public.audit_log','SELECT, INSERT, UPDATE')
       OR has_table_privilege('audit_log','DELETE')
       OR has_table_privilege('audit_log','TRUNCATE')
       OR has_table_privilege('balance_transactions','UPDATE')
       OR has_table_privilege('balance_transactions','DELETE')
       OR has_column_privilege('users','balance','INSERT')
       OR has_column_privilege('users','balance','UPDATE')
       OR has_sequence_privilege('public.users_user_id_seq','USAGE')
       OR has_function_privilege('public.adjust_user_balance(bigint,numeric,numeric,text,bigint)','EXECUTE') THEN
        RAISE EXCEPTION 'Application role has excessive privileges';
    END IF;

    BEGIN
        EXECUTE 'CREATE TABLE public.must_not_be_created_by_app(id integer)';
        RAISE EXCEPTION 'Application role created a schema object';
    EXCEPTION WHEN insufficient_privilege THEN NULL; END;
    BEGIN
        EXECUTE 'SELECT * FROM public.audit_log LIMIT 0';
        RAISE EXCEPTION 'Application role can read raw audit history';
    EXCEPTION WHEN insufficient_privilege THEN NULL; END;
    BEGIN
        EXECUTE 'UPDATE audit_log SET new_data=''{}''::jsonb WHERE false';
        RAISE EXCEPTION 'Application role can update audit history';
    EXCEPTION WHEN insufficient_privilege THEN NULL; END;
    BEGIN
        EXECUTE 'DELETE FROM audit_log WHERE false';
        RAISE EXCEPTION 'Application role can delete audit history';
    EXCEPTION WHEN insufficient_privilege THEN NULL; END;
    BEGIN
        EXECUTE 'TRUNCATE audit_log';
        RAISE EXCEPTION 'Application role can truncate audit history';
    EXCEPTION WHEN insufficient_privilege THEN NULL; END;

    IF public.calculate_discount_amount(0.29, 'percent', 50, NULL) IS DISTINCT FROM 0.15
       OR public.calculate_discount_amount(150, 'percent', 20, 25) IS DISTINCT FROM 25
       OR public.calculate_discount_amount(200, 'percent', 100, NULL) IS DISTINCT FROM 200 THEN
        RAISE EXCEPTION 'Application role received an incorrect discount amount';
    END IF;

    INSERT INTO users(username,email,password_hash)
    VALUES('role-check-'||pg_backend_pid(),'role-check-'||pg_backend_pid()||'@example.test','test-only-unused')
    RETURNING user_id INTO v_user;
    UPDATE users SET email='updated-role-check-'||pg_backend_pid()||'@example.test' WHERE user_id=v_user;
    BEGIN
        INSERT INTO balance_transactions(user_id,transaction_type,amount,balance_after)
        VALUES(v_user,'adjustment',1,0);
        RAISE EXCEPTION 'Application role can insert an administrative balance adjustment';
    EXCEPTION WHEN insufficient_privilege THEN NULL; END;

    INSERT INTO zones(name) VALUES('Role check '||pg_backend_pid()) RETURNING zone_id INTO v_zone;
    INSERT INTO places(zone_id,place_number) VALUES(v_zone,1) RETURNING place_id INTO v_place;
    INSERT INTO devices(place_id,cpu,gpu,ram_gb) VALUES(v_place,'test CPU','test GPU',16);
    INSERT INTO tariffs(zone_id,name,duration_minutes,price)
    VALUES(v_zone,'Role check hour',60,50) RETURNING tariff_id INTO v_tariff;

    INSERT INTO payments(user_id,amount,purpose,method,status,paid_at)
    VALUES(v_user,100,'topup','card','succeeded',clock_timestamp()) RETURNING payment_id INTO v_topup;
    INSERT INTO balance_transactions(user_id,payment_id,transaction_type,amount,balance_after)
    VALUES(v_user,v_topup,'topup',100,0);
    INSERT INTO sessions(user_id,place_id,tariff_id,duration_minutes,started_at,planned_end_at,
                         base_price,discount_amount,total_price)
    VALUES(v_user,v_place,v_tariff,60,v_started,v_started+interval '1 hour',50,0,50)
    RETURNING session_id INTO v_session;
    INSERT INTO payments(user_id,session_id,amount,purpose,method,status,paid_at)
    VALUES(v_user,v_session,50,'session','balance','succeeded',clock_timestamp())
    RETURNING payment_id INTO v_session_payment;
    INSERT INTO balance_transactions(user_id,payment_id,transaction_type,amount,balance_after)
    VALUES(v_user,v_session_payment,'session_payment',-50,0);
    UPDATE sessions SET status='completed',ended_at=clock_timestamp() WHERE session_id=v_session;

    INSERT INTO products(sku,name,category,price,stock_quantity)
    VALUES('ROLE-'||pg_backend_pid(),'Role check item','test',10,5) RETURNING product_id INTO v_product;
    INSERT INTO food_orders(user_id) VALUES(v_user) RETURNING order_id INTO v_order;
    INSERT INTO order_items(order_id,product_id,quantity,unit_price) VALUES(v_order,v_product,2,10);
    INSERT INTO payments(user_id,order_id,amount,purpose,method,status,paid_at)
    VALUES(v_user,v_order,20,'order','cash','succeeded',clock_timestamp());
    UPDATE food_orders SET status='paid' WHERE order_id=v_order;
    SELECT balance INTO v_balance FROM users WHERE user_id=v_user;
    SELECT stock_quantity INTO v_stock FROM products WHERE product_id=v_product;
    IF v_balance<>50 OR v_stock<>3 THEN
        RAISE EXCEPTION 'Role could not complete atomic wallet/stock operations';
    END IF;
    PERFORM assert_user_balance(v_user);
END;
$$;
SET CONSTRAINTS ALL IMMEDIATE;
ROLLBACK;

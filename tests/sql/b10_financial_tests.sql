-- B10 regression tests. Run only in a disposable database after the schema and
-- b10_integrity.sql / b10_routines.sql. Every fixture is rolled back.
BEGIN;

DO $tests$
DECLARE
    v_user BIGINT;
    v_poor_user BIGINT;
    v_topup BIGINT;
    v_order BIGINT;
    v_cash_order BIGINT;
    v_cash_payment BIGINT;
    v_wallet_order BIGINT;
    v_wallet_payment BIGINT;
    v_payment BIGINT;
    v_product_a BIGINT;
    v_product_b BIGINT;
    v_before_payments BIGINT;
    v_before_ledger BIGINT;
    v_before_audit BIGINT;
    v_invalid NUMERIC;
    v_method TEXT;
    v_gross NUMERIC;
    v_refunds NUMERIC;
    v_net NUMERIC;
    v_count BIGINT;
BEGIN
    INSERT INTO users(username,email,password_hash)
    VALUES ('b10-sql-tests','b10-sql-tests@example.test','unused')
    RETURNING user_id INTO v_user;
    INSERT INTO users(username,email,password_hash)
    VALUES ('b10-poor-tests','b10-poor-tests@example.test','unused')
    RETURNING user_id INTO v_poor_user;

    INSERT INTO payments(user_id,amount,purpose,method,status,paid_at,external_reference)
    VALUES (v_user,1000,'topup','card','succeeded','2026-11-01T00:00:00Z','b10-sql-topup')
    RETURNING payment_id INTO v_topup;
    INSERT INTO balance_transactions(user_id,payment_id,transaction_type,amount,balance_after)
    VALUES (v_user,v_topup,'topup',1000,0);
    SET CONSTRAINTS ALL IMMEDIATE;
    SET CONSTRAINTS ALL DEFERRED;
    PERFORM assert_user_balance(v_user);

    -- A BEFORE INSERT trigger must not leave a wallet change behind when an
    -- INSERT uses ON CONFLICT DO NOTHING and its unique index rejects the row.
    BEGIN
        INSERT INTO balance_transactions(user_id,payment_id,transaction_type,amount,balance_after)
        VALUES (v_user,v_topup,'topup',1000,0);
        RAISE EXCEPTION 'duplicate ledger insert unexpectedly succeeded';
    EXCEPTION WHEN unique_violation THEN NULL;
    END;
    BEGIN
        INSERT INTO balance_transactions(user_id,payment_id,transaction_type,amount,balance_after)
        VALUES (v_user,v_topup,'topup',1000,0) ON CONFLICT DO NOTHING;
        RAISE EXCEPTION 'duplicate ledger ON CONFLICT unexpectedly succeeded';
    EXCEPTION WHEN unique_violation THEN NULL;
    END;
    IF (SELECT balance FROM users WHERE user_id=v_user) <> 1000
       OR (SELECT COUNT(*) FROM balance_transactions WHERE user_id=v_user) <> 1 THEN
        RAISE EXCEPTION 'duplicate top-up changed the wallet';
    END IF;

    SELECT COUNT(*) INTO v_before_payments FROM payments WHERE user_id=v_user;
    BEGIN
        INSERT INTO payments(user_id,amount,purpose,method,status,paid_at)
        VALUES (v_user,1,'topup','cash','succeeded','2026-11-01T00:00:00Z');
        SET CONSTRAINTS ALL IMMEDIATE;
        RAISE EXCEPTION 'payment without ledger unexpectedly succeeded';
    EXCEPTION WHEN check_violation THEN NULL;
    END;
    IF (SELECT COUNT(*) FROM payments WHERE user_id=v_user) <> v_before_payments THEN
        RAISE EXCEPTION 'missing-ledger payment was not rolled back';
    END IF;

    -- Unledgered direct wallet updates and debits below zero are rejected.
    BEGIN
        UPDATE users SET balance=balance+1 WHERE user_id=v_user;
        SET CONSTRAINTS ALL IMMEDIATE;
        RAISE EXCEPTION 'direct unledgered wallet update unexpectedly succeeded';
    EXCEPTION WHEN check_violation THEN NULL;
    END;
    BEGIN
        INSERT INTO balance_transactions(user_id,transaction_type,amount,balance_after)
        VALUES (v_user,'adjustment',-1001,0);
        RAISE EXCEPTION 'negative wallet unexpectedly succeeded';
    EXCEPTION WHEN check_violation THEN NULL;
    END;
    IF (SELECT balance FROM users WHERE user_id=v_user) <> 1000 THEN
        RAISE EXCEPTION 'failed wallet operations changed balance';
    END IF;
    BEGIN
        INSERT INTO balance_transactions(user_id,transaction_type,amount,balance_after)
        VALUES (v_user,'adjustment','NaN'::NUMERIC,0);
        RAISE EXCEPTION 'NaN ledger amount unexpectedly succeeded';
    EXCEPTION WHEN check_violation THEN NULL;
    END;
    BEGIN
        INSERT INTO payments(user_id,amount,purpose,method,status,paid_at)
        VALUES (v_user,'NaN'::NUMERIC,'topup','card','succeeded','2026-11-01T00:00:00Z');
        RAISE EXCEPTION 'NaN payment amount unexpectedly succeeded';
    EXCEPTION WHEN check_violation THEN NULL;
    END;
    INSERT INTO payments(user_id,amount,purpose,method,status)
    VALUES (v_user,1,'topup','cash','pending') RETURNING payment_id INTO v_payment;
    DELETE FROM payments WHERE payment_id=v_payment;
    SET CONSTRAINTS ALL IMMEDIATE;
    SET CONSTRAINTS ALL DEFERRED;

    INSERT INTO products(sku,name,category,price,stock_quantity)
    VALUES ('B10-SQL-A','B10 product A','B10',10,10)
    RETURNING product_id INTO v_product_a;
    INSERT INTO products(sku,name,category,price,stock_quantity)
    VALUES ('B10-SQL-B','B10 product B','B10',20,1)
    RETURNING product_id INTO v_product_b;

    -- All payment methods use the same stock trigger. Only a wallet payment
    -- creates an order_payment ledger entry.
    FOREACH v_method IN ARRAY ARRAY['balance','cash','card'] LOOP
        INSERT INTO food_orders(user_id) VALUES (v_user) RETURNING order_id INTO v_order;
        INSERT INTO order_items(order_id,product_id,quantity,unit_price)
        VALUES (v_order,v_product_a,CASE WHEN v_method='balance' THEN 2 ELSE 1 END,10);
        IF v_method='balance' THEN
            INSERT INTO order_items(order_id,product_id,quantity,unit_price)
            VALUES (v_order,v_product_b,1,20);
        END IF;
        INSERT INTO payments(user_id,order_id,amount,purpose,method,status,paid_at)
        VALUES (v_user,v_order,CASE WHEN v_method='balance' THEN 40 ELSE 10 END,
                'order',v_method,'succeeded','2026-11-01T00:00:00Z')
        RETURNING payment_id INTO v_payment;
        IF v_method='balance' THEN
            INSERT INTO balance_transactions(user_id,payment_id,transaction_type,amount,balance_after)
            VALUES (v_user,v_payment,'order_payment',-40,0);
            v_wallet_order := v_order;
            v_wallet_payment := v_payment;
        ELSIF v_method='cash' THEN
            v_cash_order := v_order;
            v_cash_payment := v_payment;
        END IF;
        UPDATE food_orders SET status='paid' WHERE order_id=v_order;
        -- Updating to the same status must not deduct stock for a second time.
        UPDATE food_orders SET status='paid' WHERE order_id=v_order;
    END LOOP;
    SET CONSTRAINTS ALL IMMEDIATE;
    SET CONSTRAINTS ALL DEFERRED;
    IF (SELECT balance FROM users WHERE user_id=v_user) <> 960
       OR (SELECT stock_quantity FROM products WHERE product_id=v_product_a) <> 6
       OR (SELECT stock_quantity FROM products WHERE product_id=v_product_b) <> 0 THEN
        RAISE EXCEPTION 'successful order payments deducted the wrong amounts';
    END IF;

    BEGIN
        INSERT INTO payments(user_id,order_id,amount,purpose,method,status,paid_at)
        VALUES (v_user,v_cash_order,10,'order','cash','succeeded','2026-11-01T00:00:00Z');
        RAISE EXCEPTION 'second order payment unexpectedly succeeded';
    EXCEPTION WHEN unique_violation THEN NULL;
    END;
    BEGIN
        DELETE FROM payments WHERE payment_id=v_cash_payment;
        RAISE EXCEPTION 'processed cash payment deletion unexpectedly succeeded';
    EXCEPTION WHEN check_violation THEN NULL;
    END;
    BEGIN
        UPDATE payments SET status='failed' WHERE payment_id=v_cash_payment;
        RAISE EXCEPTION 'invalid processed payment transition unexpectedly succeeded';
    EXCEPTION WHEN check_violation THEN NULL;
    END;
    BEGIN
        UPDATE payments SET amount=11 WHERE payment_id=v_cash_payment;
        RAISE EXCEPTION 'processed payment modification unexpectedly succeeded';
    EXCEPTION WHEN check_violation THEN NULL;
    END;

    INSERT INTO food_orders(user_id) VALUES (v_user) RETURNING order_id INTO v_order;
    INSERT INTO order_items(order_id,product_id,quantity,unit_price)
    VALUES (v_order,v_product_a,1,10), (v_order,v_product_b,1,20);
    SELECT COUNT(*) INTO v_before_payments FROM payments WHERE user_id=v_user;
    SELECT COUNT(*) INTO v_before_ledger FROM balance_transactions WHERE user_id=v_user;
    SELECT COUNT(*) INTO v_before_audit FROM audit_log;
    BEGIN
        INSERT INTO payments(user_id,order_id,amount,purpose,method,status,paid_at)
        VALUES (v_user,v_order,30,'order','balance','succeeded','2026-11-01T00:00:00Z')
        RETURNING payment_id INTO v_payment;
        INSERT INTO balance_transactions(user_id,payment_id,transaction_type,amount,balance_after)
        VALUES (v_user,v_payment,'order_payment',-30,0);
        -- Product A is available, product B is not. Both product updates, the
        -- payment, ledger and the product audit must roll back together.
        UPDATE food_orders SET status='paid' WHERE order_id=v_order;
        RAISE EXCEPTION 'insufficient-stock payment unexpectedly succeeded';
    EXCEPTION WHEN check_violation THEN NULL;
    END;
    IF (SELECT balance FROM users WHERE user_id=v_user) <> 960
       OR (SELECT stock_quantity FROM products WHERE product_id=v_product_a) <> 6
       OR (SELECT stock_quantity FROM products WHERE product_id=v_product_b) <> 0
       OR (SELECT status FROM food_orders WHERE order_id=v_order) <> 'new'
       OR (SELECT COUNT(*) FROM payments WHERE user_id=v_user) <> v_before_payments
       OR (SELECT COUNT(*) FROM balance_transactions WHERE user_id=v_user) <> v_before_ledger
       OR (SELECT COUNT(*) FROM audit_log) <> v_before_audit THEN
        RAISE EXCEPTION 'insufficient-stock payment was not fully rolled back';
    END IF;
    BEGIN
        UPDATE products SET stock_quantity=-1 WHERE product_id=v_product_a;
        RAISE EXCEPTION 'negative stock unexpectedly succeeded';
    EXCEPTION WHEN check_violation THEN NULL;
    END;

    INSERT INTO food_orders(user_id) VALUES (v_poor_user) RETURNING order_id INTO v_order;
    INSERT INTO order_items(order_id,product_id,quantity,unit_price)
    VALUES (v_order,v_product_a,1,10);
    BEGIN
        INSERT INTO payments(user_id,order_id,amount,purpose,method,status,paid_at)
        VALUES (v_poor_user,v_order,10,'order','balance','succeeded','2026-11-01T00:00:00Z')
        RETURNING payment_id INTO v_payment;
        INSERT INTO balance_transactions(user_id,payment_id,transaction_type,amount,balance_after)
        VALUES (v_poor_user,v_payment,'order_payment',-10,0);
        UPDATE food_orders SET status='paid' WHERE order_id=v_order;
        RAISE EXCEPTION 'insufficient-wallet payment unexpectedly succeeded';
    EXCEPTION WHEN check_violation THEN NULL;
    END;
    IF (SELECT balance FROM users WHERE user_id=v_poor_user) <> 0
       OR EXISTS (SELECT 1 FROM payments WHERE user_id=v_poor_user)
       OR EXISTS (SELECT 1 FROM balance_transactions WHERE user_id=v_poor_user)
       OR (SELECT stock_quantity FROM products WHERE product_id=v_product_a) <> 6 THEN
        RAISE EXCEPTION 'insufficient-wallet payment was not fully rolled back';
    END IF;

    CALL adjust_user_balance(v_user,2.25,960,'B10 positive correction',v_user);
    CALL adjust_user_balance(v_user,-2.25,962.25,'B10 negative correction',v_user);
    IF (SELECT balance FROM users WHERE user_id=v_user) <> 960
       OR (SELECT COUNT(*) FROM audit_log WHERE entity_name='balance_transactions'
           AND actor_user_id=v_user AND operation='INSERT') <> 2 THEN
        RAISE EXCEPTION 'adjustment procedure did not write wallet and audit atomically';
    END IF;
    BEGIN
        CALL adjust_user_balance(v_user,-2.25,962.25,'B10 repeated correction',v_user);
        RAISE EXCEPTION 'stale expected balance unexpectedly succeeded';
    EXCEPTION WHEN serialization_failure THEN NULL;
    END;
    FOREACH v_invalid IN ARRAY ARRAY[0::NUMERIC,0.001,'NaN'::NUMERIC,'Infinity'::NUMERIC,NULL::NUMERIC] LOOP
        BEGIN
            CALL adjust_user_balance(v_user,v_invalid,960,'B10 invalid correction',v_user);
            RAISE EXCEPTION 'invalid correction amount % unexpectedly succeeded',v_invalid;
        EXCEPTION WHEN invalid_parameter_value THEN NULL;
        END;
    END LOOP;
    BEGIN
        CALL adjust_user_balance(v_user,-961,960,'B10 excessive debit',v_user);
        RAISE EXCEPTION 'adjustment below zero unexpectedly succeeded';
    EXCEPTION WHEN check_violation THEN NULL;
    END;
    SELECT COUNT(*) INTO v_before_ledger FROM balance_transactions WHERE user_id=v_user;
    SELECT COUNT(*) INTO v_before_audit FROM audit_log;
    BEGIN
        CALL adjust_user_balance(v_user,1,960,'B10 audit failure',9223372036854775807);
        RAISE EXCEPTION 'adjustment with nonexistent audit actor unexpectedly succeeded';
    EXCEPTION WHEN foreign_key_violation THEN NULL;
    END;
    IF (SELECT balance FROM users WHERE user_id=v_user) <> 960
       OR (SELECT COUNT(*) FROM balance_transactions WHERE user_id=v_user) <> v_before_ledger
       OR (SELECT COUNT(*) FROM audit_log) <> v_before_audit THEN
        RAISE EXCEPTION 'audit failure did not roll back the adjustment';
    END IF;

    -- A cash refund has no wallet ledger. Financial statistics subtract it
    -- from the original sale period and do not count the 1000 top-up as sales.
    UPDATE payments SET status='refunded' WHERE payment_id=v_cash_payment;
    UPDATE food_orders SET status='refunded' WHERE order_id=v_cash_order;
    IF (SELECT stock_quantity FROM products WHERE product_id=v_product_a) <> 7 THEN
        RAISE EXCEPTION 'cash order refund did not restore stock exactly once';
    END IF;
    SELECT SUM(gross_revenue_amount),SUM(refunded_revenue_amount),SUM(revenue_amount),SUM(gross_payment_count)
      INTO v_gross,v_refunds,v_net,v_count
      FROM get_financial_statistics('2026-11-01T00:00:00Z','2026-11-02T00:00:00Z');
    IF v_gross IS DISTINCT FROM 60 OR v_refunds IS DISTINCT FROM 10
       OR v_net IS DISTINCT FROM 50 OR v_count IS DISTINCT FROM 3 THEN
        RAISE EXCEPTION 'incorrect statistics: gross %, refunds %, net %, count %',v_gross,v_refunds,v_net,v_count;
    END IF;
    BEGIN
        PERFORM * FROM get_financial_statistics('2026-11-02T00:00:00Z','2026-11-01T00:00:00Z');
        RAISE EXCEPTION 'invalid statistics range unexpectedly succeeded';
    EXCEPTION WHEN invalid_parameter_value THEN NULL;
    END;
    BEGIN
        UPDATE payments SET status='refunded' WHERE payment_id=v_wallet_payment;
        SET CONSTRAINTS ALL IMMEDIATE;
        RAISE EXCEPTION 'wallet refund without a refund ledger unexpectedly succeeded';
    EXCEPTION WHEN check_violation THEN NULL;
    END;
    IF (SELECT status FROM payments WHERE payment_id=v_wallet_payment) <> 'succeeded'
       OR (SELECT balance FROM users WHERE user_id=v_user) <> 960 THEN
        RAISE EXCEPTION 'incomplete wallet refund was not rolled back';
    END IF;
    UPDATE payments SET status='refunded' WHERE payment_id=v_wallet_payment;
    INSERT INTO balance_transactions(user_id,payment_id,transaction_type,amount,balance_after)
    VALUES (v_user,v_wallet_payment,'refund',40,0);
    UPDATE food_orders SET status='refunded' WHERE order_id=v_wallet_order;
    BEGIN
        INSERT INTO balance_transactions(user_id,payment_id,transaction_type,amount,balance_after)
        VALUES (v_user,v_wallet_payment,'refund',40,0) ON CONFLICT DO NOTHING;
        RAISE EXCEPTION 'duplicate wallet refund unexpectedly succeeded';
    EXCEPTION WHEN unique_violation THEN NULL;
    END;
    IF (SELECT balance FROM users WHERE user_id=v_user) <> 1000
       OR (SELECT stock_quantity FROM products WHERE product_id=v_product_a) <> 9
       OR (SELECT stock_quantity FROM products WHERE product_id=v_product_b) <> 1 THEN
        RAISE EXCEPTION 'wallet refund did not restore money and stock exactly once';
    END IF;
    PERFORM assert_user_balance(v_user);
    PERFORM assert_user_balance(v_poor_user);
    SET CONSTRAINTS ALL IMMEDIATE;
END;
$tests$;

ROLLBACK;

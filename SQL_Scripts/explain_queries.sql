-- B12: read-only diagnostics for a separately prepared test database.
-- Change the sample IDs/reference to existing values in your test fixture.
-- For reproducible before/after data generation and saved JSON plans, run:
-- go test -tags integration ./internal/service -run TestB12FinancialAuditIndex -v -count=1
-- See docs/postgresql-performance.md. Never disable planner scan methods.
BEGIN READ ONLY;

-- The complete projection used by GET /api/audit (both financial entities).
EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)
SELECT audit_id, entity_name, entity_id, operation,
       financial_audit_data(entity_name, old_data),
       financial_audit_data(entity_name, new_data), actor_user_id, changed_at
FROM audit_log
WHERE entity_name IN ('payments', 'balance_transactions')
  AND ('' = '' OR entity_name = '')
ORDER BY changed_at DESC, audit_id DESC LIMIT 50 OFFSET 0;

-- The same API page with one entity selected.
EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)
SELECT audit_id, entity_name, entity_id, operation,
       financial_audit_data(entity_name, old_data),
       financial_audit_data(entity_name, new_data), actor_user_id, changed_at
FROM audit_log
WHERE entity_name IN ('payments', 'balance_transactions')
  AND ('payments' = '' OR entity_name = 'payments')
ORDER BY changed_at DESC, audit_id DESC LIMIT 50 OFFSET 0;

EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)
SELECT audit_id, entity_name, entity_id, operation,
       financial_audit_data(entity_name, old_data),
       financial_audit_data(entity_name, new_data), actor_user_id, changed_at
FROM audit_log
WHERE entity_name IN ('payments', 'balance_transactions')
  AND ('balance_transactions' = '' OR entity_name = 'balance_transactions')
ORDER BY changed_at DESC, audit_id DESC LIMIT 50 OFFSET 0;

-- Users, payment idempotency, stored wallet history, products and orders.
EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)
SELECT user_id, username, email, balance, status, created_at, updated_at
FROM users WHERE user_id = 1;

EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)
SELECT payment_id, user_id, amount, status FROM payments
WHERE external_reference = 'B12-ref-250';

EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)
SELECT transaction_id, user_id, payment_id, transaction_type,
       amount, balance_after, created_at
FROM balance_transactions WHERE user_id = 1
ORDER BY created_at DESC, transaction_id DESC LIMIT 50 OFFSET 0;

EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)
SELECT product_id, sku, price, stock_quantity FROM products WHERE product_id = 1;

EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)
SELECT order_id, user_id, status FROM food_orders WHERE order_id = 1;

EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)
SELECT product_id, quantity, unit_price FROM order_items
WHERE order_id = 1 ORDER BY product_id;

COMMIT;

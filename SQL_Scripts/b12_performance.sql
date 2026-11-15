-- B12: apply after B10/B11. Supports financial audit pages in timestamp order.
-- Measured before/after with EXPLAIN ANALYZE; see docs/postgresql-performance.md.
-- Keep idx_audit_log_entity: entity-specific forensic lookups still use it.
BEGIN;
CREATE INDEX IF NOT EXISTS idx_audit_financial_changed
    ON public.audit_log (changed_at DESC, audit_id DESC)
    WHERE entity_name IN ('payments', 'balance_transactions');
COMMIT;

package repository

import (
	"context"
	"errors"

	"myproject/internal/database"
)

// AuditRepository verifies that the mandatory database audit writers are ready.
type AuditRepository interface {
	VerifyFinancialAudit(ctx context.Context, db database.DB) error
	VerifyRowAudit(ctx context.Context, db database.DB) error
}

const auditReadiness = `
	SELECT COUNT(*) = 5 FROM (VALUES
		('payments', 'trg_audit_payments', 'write_financial_audit', 29),
		('balance_transactions', 'trg_audit_balance_transactions', 'write_financial_audit', 5),
		('audit_log', 'trg_prepare_audit_entry', 'prepare_audit_entry', 7),
		('audit_log', 'trg_protect_audit_history', 'protect_audit_history', 27),
		('audit_log', 'trg_protect_audit_truncate', 'protect_audit_history', 34)
	) expected(table_name, trigger_name, function_name, event_mask)
	JOIN pg_catalog.pg_class c ON c.relname = expected.table_name
	JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace AND n.nspname = 'public'
	JOIN pg_catalog.pg_trigger t ON t.tgrelid = c.oid AND t.tgname = expected.trigger_name
	JOIN pg_catalog.pg_proc p ON p.oid = t.tgfoid AND p.pronamespace = n.oid
	WHERE t.tgenabled IN ('O', 'A') AND NOT t.tgisinternal
	  AND t.tgtype = expected.event_mask AND p.proname = expected.function_name
	  AND t.tgqual IS NULL AND t.tgattr::text = '' AND t.tgnargs = 0
	  AND (expected.function_name <> 'write_financial_audit' OR (` + trustedAuditWriter + `))
`

const trustedAuditWriter = `
	p.prosecdef AND p.proconfig @> ARRAY['search_path=pg_catalog, pg_temp']
	AND NOT EXISTS (
		SELECT 1 FROM pg_catalog.aclexplode(COALESCE(p.proacl, pg_catalog.acldefault('f',p.proowner))) a
		WHERE a.grantee = 0 AND a.privilege_type = 'EXECUTE'
	)
`

const rowAuditReadiness = `
	SELECT COUNT(*) = 5 FROM (VALUES
		('reservations', 'trg_audit_reservations', 'reservation_id'),
		('users', 'trg_audit_users', 'user_id'),
		('sessions', 'trg_audit_sessions', 'session_id'),
		('food_orders', 'trg_audit_food_orders', 'order_id'),
		('order_items', 'trg_audit_order_items', 'order_item_id')
	) expected(table_name, trigger_name, id_column)
	JOIN pg_catalog.pg_class c ON c.relname = expected.table_name
	JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace AND n.nspname = 'public'
	JOIN pg_catalog.pg_trigger t ON t.tgrelid = c.oid AND t.tgname = expected.trigger_name
	JOIN pg_catalog.pg_proc p ON p.oid = t.tgfoid AND p.pronamespace = n.oid
	WHERE NOT t.tgisinternal AND t.tgenabled IN ('O','A') AND t.tgtype = 29
	  AND t.tgqual IS NULL AND t.tgattr::text = ''
	  AND p.proname = 'write_audit_log' AND t.tgnargs = 1
	  AND t.tgargs = convert_to(expected.id_column,'UTF8') || decode('00','hex')
	  AND ` + trustedAuditWriter

type pgAuditRepository struct{}

func NewAuditRepository() AuditRepository {
	return &pgAuditRepository{}
}

// VerifyFinancialAudit prevents starting the new binary against an unmigrated
// database, where financial row events would otherwise have no audit writer.
func (r *pgAuditRepository) VerifyFinancialAudit(ctx context.Context, db database.DB) error {
	var ready bool
	if err := db.QueryRow(ctx, auditReadiness).Scan(&ready); err != nil {
		return err
	}
	if !ready {
		return errors.New("financial audit triggers or writer are missing or incorrectly configured; apply SQL_Scripts/b11_financial_audit.sql")
	}
	return nil
}

// VerifyRowAudit rejects databases missing the A10 row audit bindings.
func (r *pgAuditRepository) VerifyRowAudit(ctx context.Context, db database.DB) error {
	var ready bool
	if err := db.QueryRow(ctx, rowAuditReadiness).Scan(&ready); err != nil {
		return err
	}
	if !ready {
		return errors.New("row audit triggers or writer are missing or incorrectly configured; apply SQL_Scripts/upgrade.sql")
	}
	return nil
}

package repository

import (
	"context"
	"errors"

	"myproject/internal/database"
	"myproject/internal/model"
)

// AuditRepository abstracts audit_log access.
type AuditRepository interface {
	Log(ctx context.Context, db database.DB, log *model.AuditLog) error
	ListFinancial(ctx context.Context, db database.DB, entity string, limit, offset int) ([]model.AuditLog, error)
	VerifyFinancialAudit(ctx context.Context, db database.DB) error
	VerifyReservationAudit(ctx context.Context, db database.DB) error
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
`

const auditListFinancial = `
	SELECT audit_id, entity_name, entity_id, operation,
	       financial_audit_data(entity_name, old_data),
	       financial_audit_data(entity_name, new_data), actor_user_id, changed_at
	FROM audit_log
	WHERE entity_name IN ('payments', 'balance_transactions')
	  AND ($1 = '' OR entity_name = $1)
	ORDER BY changed_at DESC, audit_id DESC
	LIMIT $2 OFFSET $3
`

const reservationAuditReadiness = `
	SELECT COUNT(*) = 1
	FROM pg_catalog.pg_trigger t
	JOIN pg_catalog.pg_class c ON c.oid=t.tgrelid
	JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
	JOIN pg_catalog.pg_proc p ON p.oid=t.tgfoid AND p.pronamespace=n.oid
	WHERE n.nspname='public' AND c.relname='reservations'
	  AND t.tgname='trg_audit_reservations' AND NOT t.tgisinternal
	  AND t.tgenabled IN ('O','A') AND t.tgtype=29
	  AND t.tgqual IS NULL AND t.tgattr::text=''
	  AND p.proname='write_audit_log' AND t.tgnargs=1
	  AND t.tgargs=convert_to('reservation_id','UTF8') || decode('00','hex')
`

const auditInsert = `
	INSERT INTO audit_log (entity_name, entity_id, operation, old_data, new_data, actor_user_id, changed_at)
	VALUES ($1, $2, $3, $4, $5, $6, $7)
`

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
		return errors.New("financial audit triggers are missing or disabled; apply SQL_Scripts/b11_financial_audit.sql")
	}
	return nil
}

// VerifyReservationAudit prevents silently accepting booking writes when their
// mandatory row audit trigger is missing, disabled or bound to the wrong key.
// The existing financial readiness check verifies the common history guards.
func (r *pgAuditRepository) VerifyReservationAudit(ctx context.Context, db database.DB) error {
	var ready bool
	if err := db.QueryRow(ctx, reservationAuditReadiness).Scan(&ready); err != nil {
		return err
	}
	if !ready {
		return errors.New("reservation audit trigger is missing, disabled or incorrectly configured; apply SQL_Scripts/upgrade.sql")
	}
	return nil
}

// Log writes one audit row. JSONB columns accept raw JSON bytes; an empty
// string is stored as NULL.
func (r *pgAuditRepository) Log(ctx context.Context, db database.DB, log *model.AuditLog) error {
	var oldData, newData interface{}
	if log.OldData != "" {
		oldData = []byte(log.OldData)
	}
	if log.NewData != "" {
		newData = []byte(log.NewData)
	}
	_, err := db.Exec(ctx, auditInsert,
		log.EntityName, log.EntityID, log.Operation,
		oldData, newData, log.ActorUserID, log.ChangedAt,
	)
	return err
}

// ListFinancial also projects legacy payloads through the SQL allowlist, so old
// payment references or accidentally recorded secrets are not exposed by the API.
func (r *pgAuditRepository) ListFinancial(ctx context.Context, db database.DB, entity string, limit, offset int) ([]model.AuditLog, error) {
	rows, err := db.Query(ctx, auditListFinancial, entity, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	entries := make([]model.AuditLog, 0)
	for rows.Next() {
		var entry model.AuditLog
		var oldData, newData []byte
		if err := rows.Scan(&entry.AuditID, &entry.EntityName, &entry.EntityID, &entry.Operation,
			&oldData, &newData, &entry.ActorUserID, &entry.ChangedAt); err != nil {
			return nil, err
		}
		entry.OldData, entry.NewData = string(oldData), string(newData)
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}

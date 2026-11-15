package repository

import (
	"context"

	"myproject/internal/database"
	"myproject/internal/model"
)

// AuditRepository abstracts audit_log access.
type AuditRepository interface {
	Log(ctx context.Context, db database.DB, log *model.AuditLog) error
	ListFinancial(ctx context.Context, db database.DB, entity string, limit, offset int) ([]model.AuditLog, error)
}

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

const auditInsert = `
	INSERT INTO audit_log (entity_name, entity_id, operation, old_data, new_data, actor_user_id, changed_at)
	VALUES ($1, $2, $3, $4, $5, $6, $7)
`

type pgAuditRepository struct{}

func NewAuditRepository() AuditRepository {
	return &pgAuditRepository{}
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

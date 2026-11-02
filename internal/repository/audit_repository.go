package repository

import (
	"context"

	"myproject/internal/database"
	"myproject/internal/model"
)

// AuditRepository abstracts audit_log access.
type AuditRepository interface {
	Log(ctx context.Context, db database.DB, log *model.AuditLog) error
}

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

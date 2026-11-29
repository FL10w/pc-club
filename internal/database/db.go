package database

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// DB is implemented by both *pgxpool.Pool and pgx.Tx.
type DB interface {
	Query(ctx context.Context, sql string, args ...interface{}) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...interface{}) pgx.Row
	Exec(ctx context.Context, sql string, args ...interface{}) (pgconn.CommandTag, error)
	Begin(ctx context.Context) (pgx.Tx, error)
}

// BeginReadCommitted gives every statement fresh visibility after a parent row
// lock wait. Cross-table reservation/session checks depend on this property.
func BeginReadCommitted(ctx context.Context, db DB) (pgx.Tx, error) {
	if starter, ok := db.(interface {
		BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error)
	}); ok {
		return starter.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	}
	// Keep DB implementations and nested transactions compatible. SQL A09
	// rejects writes if an existing caller transaction has an unsafe snapshot.
	return db.Begin(ctx)
}

package database

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// DB abstracts anything that can execute SQL: a pgx pool or a transaction.
// pgconn.CommandTag is returned by both pool.Exec and tx.Exec, so pgx.Tx
// satisfies this interface directly and can be passed to repositories
// inside a transaction.
type DB interface {
	Query(ctx context.Context, sql string, args ...interface{}) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...interface{}) pgx.Row
	Exec(ctx context.Context, sql string, args ...interface{}) (pgconn.CommandTag, error)
	Begin(ctx context.Context) (pgx.Tx, error)
}

// PgxPoolDB wraps a pgxpool.Pool implementing the DB interface.
type PgxPoolDB struct {
	pool *pgxpool.Pool
}

// New creates a new PgxPoolDB from a pool.
func New(pool *pgxpool.Pool) DB {
	return &PgxPoolDB{pool: pool}
}

func (d *PgxPoolDB) Query(ctx context.Context, sql string, args ...interface{}) (pgx.Rows, error) {
	return d.pool.Query(ctx, sql, args...)
}

func (d *PgxPoolDB) QueryRow(ctx context.Context, sql string, args ...interface{}) pgx.Row {
	return d.pool.QueryRow(ctx, sql, args...)
}

func (d *PgxPoolDB) Exec(ctx context.Context, sql string, args ...interface{}) (pgconn.CommandTag, error) {
	return d.pool.Exec(ctx, sql, args...)
}

func (d *PgxPoolDB) Begin(ctx context.Context) (pgx.Tx, error) {
	return d.pool.Begin(ctx)
}

// BeginTx lets concurrency-sensitive use cases select their isolation without
// changing the default used by existing financial and management modules.
func (d *PgxPoolDB) BeginTx(ctx context.Context, options pgx.TxOptions) (pgx.Tx, error) {
	return d.pool.BeginTx(ctx, options)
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

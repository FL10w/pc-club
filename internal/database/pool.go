package database

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// NewPool creates a connection pool and waits until the database is reachable.
func NewPool(ctx context.Context, url string) (*pgxpool.Pool, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}

	// Wait for DB to be ready.
	for i := 0; i < 60; i++ {
		select {
		case <-ctx.Done():
			pool.Close()
			return nil, ctx.Err()
		default:
		}
		if err := pool.Ping(ctx); err == nil {
			return pool, nil
		}
		time.Sleep(time.Second)
	}
	pool.Close()
	return nil, ctx.Err()
}

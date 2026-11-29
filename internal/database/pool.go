package database

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// StartupTimeout bounds connection readiness and startup metadata checks.
const StartupTimeout = 20 * time.Second

const connectionTimeout = 5 * time.Second

// NewPool creates a connection pool and waits until the database is reachable.
func NewPool(ctx context.Context, url string) (*pgxpool.Pool, error) {
	poolConfig, err := BoundedPoolConfig(url)
	if err != nil {
		return nil, err
	}
	startupCtx, cancel := context.WithTimeout(ctx, StartupTimeout)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(startupCtx, poolConfig)
	if err != nil {
		return nil, err
	}

	if err := AwaitDatabase(startupCtx, pool.Ping, 60, time.Second); err != nil {
		pool.Close()
		return nil, fmt.Errorf("database startup failed (maximum wait %s): %w", StartupTimeout, err)
	}
	return pool, nil
}

func BoundedPoolConfig(url string) (*pgxpool.Config, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, err
	}
	// Pool constructors can outlive Acquire's context. Bound the actual network
	// connection as well, including TLS negotiation and authentication.
	if cfg.ConnConfig.ConnectTimeout <= 0 || cfg.ConnConfig.ConnectTimeout > connectionTimeout {
		cfg.ConnConfig.ConnectTimeout = connectionTimeout
	}
	return cfg, nil
}

// Retry exhaustion must return an error even when the caller's context is alive.
// Waiting also observes cancellation instead of blocking startup for a second.
func AwaitDatabase(ctx context.Context, ping func(context.Context) error, attempts int, interval time.Duration) error {
	var lastErr error
	for i := 0; i < attempts; i++ {
		if err := ctx.Err(); err != nil {
			return errors.Join(err, lastErr)
		}
		lastErr = ping(ctx)
		if lastErr == nil {
			return nil
		}
		var pgErr *pgconn.PgError
		if errors.As(lastErr, &pgErr) && (strings.HasPrefix(pgErr.Code, "28") || pgErr.Code == "3D000" || pgErr.Code == "42501") {
			// Invalid credentials/database/permissions do not recover by waiting.
			return lastErr
		}
		if i+1 < attempts {
			timer := time.NewTimer(interval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return errors.Join(ctx.Err(), lastErr)
			case <-timer.C:
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return errors.Join(err, lastErr)
	}
	return fmt.Errorf("database unavailable after %d connection attempts: %w", attempts, lastErr)
}

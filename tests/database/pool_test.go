package database_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"myproject/internal/database"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestDatabaseRetryExhaustionReturnsErrorWithLiveContext(t *testing.T) {
	failure := errors.New("connection refused")
	ctx := context.Background()
	calls := 0
	err := database.AwaitDatabase(ctx, func(context.Context) error { calls++; return failure }, 3, 0)
	if ctx.Err() != nil || !errors.Is(err, failure) || calls != 3 {
		t.Fatalf("retry exhaustion lost failure: calls=%d error=%v", calls, err)
	}
}

func TestConnectionTimeoutIsBoundedBeforePoolConstruction(t *testing.T) {
	for _, tc := range []struct {
		query string
		want  time.Duration
	}{
		{"", 5 * time.Second},
		{"?connect_timeout=1", time.Second},
		{"?connect_timeout=99", 5 * time.Second},
	} {
		cfg, err := database.BoundedPoolConfig("postgres://test@localhost/test" + tc.query)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.ConnConfig.ConnectTimeout != tc.want {
			t.Fatalf("%s: timeout=%v, want %v", tc.query, cfg.ConnConfig.ConnectTimeout, tc.want)
		}
	}
}

func TestPermanentDatabaseErrorsFailWithoutRetrying(t *testing.T) {
	for _, code := range []string{"28P01", "28000", "3D000", "42501"} {
		failure := &pgconn.PgError{Code: code, Message: "permanent connection failure"}
		calls := 0
		err := database.AwaitDatabase(context.Background(), func(context.Context) error { calls++; return failure }, 60, time.Hour)
		if !errors.Is(err, failure) || calls != 1 {
			t.Fatalf("%s: calls=%d error=%v", code, calls, err)
		}
	}
}

func TestDatabaseDeadlineKeepsLastNetworkError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	failure := errors.New("network timeout")
	err := database.AwaitDatabase(ctx, func(context.Context) error { cancel(); return failure }, 60, time.Hour)
	if !errors.Is(err, context.Canceled) || !errors.Is(err, failure) {
		t.Fatalf("lost context or connection cause: %v", err)
	}
}

func TestDatabaseRetryCanRecover(t *testing.T) {
	calls := 0
	err := database.AwaitDatabase(context.Background(), func(context.Context) error {
		calls++
		if calls < 3 {
			return errors.New("server starting")
		}
		return nil
	}, 5, 0)
	if err != nil || calls != 3 {
		t.Fatalf("recovery: calls=%d error=%v", calls, err)
	}
}

func TestDatabaseRetryObservesCancellationWhileWaiting(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	err := database.AwaitDatabase(ctx, func(context.Context) error {
		calls++
		cancel()
		return errors.New("connection refused")
	}, 60, time.Hour)
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("cancellation: calls=%d error=%v", calls, err)
	}
}

//go:build integration

package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestConcurrencySQLPGSnapshotIsolationCannotHideCommittedSession(t *testing.T) {
	for _, isolation := range []pgx.TxIsoLevel{pgx.RepeatableRead, pgx.Serializable} {
		t.Run(string(isolation), func(t *testing.T) {
			f := newSessionPGFixture(t, "75", "0")
			other := newFixtureUser(t, f, "a09-snapshot")
			tx, err := f.pool.BeginTx(f.ctx, pgx.TxOptions{IsoLevel: isolation})
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(f.ctx)
			var before int
			if err := tx.QueryRow(f.ctx, "SELECT count(*) FROM sessions").Scan(&before); err != nil || before != 0 {
				t.Fatalf("initial snapshot=%d %v", before, err)
			}
			if _, err := f.start("cash", "", 0); err != nil {
				t.Fatal(err)
			}
			from := time.Now().UTC().Add(5 * time.Minute)
			_, err = tx.Exec(f.ctx, `INSERT INTO reservations(user_id,place_id,starts_at,ends_at,status) VALUES($1,$2,$3,$4,'pending')`, other, f.places[0], from, from.Add(time.Hour))
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "0A000" || pgErr.ConstraintName != "a09_claim_isolation" {
				t.Fatalf("stale %s snapshot accepted overlapping booking: %v", isolation, err)
			}
			_ = tx.Rollback(f.ctx)
			var bookings, sessions, payments int
			if err := f.pool.QueryRow(f.ctx, `SELECT (SELECT count(*) FROM reservations),(SELECT count(*) FROM sessions),(SELECT count(*) FROM payments WHERE purpose='session')`).Scan(&bookings, &sessions, &payments); err != nil || bookings != 0 || sessions != 1 || payments != 1 {
				t.Fatalf("after conflict bookings/sessions/payments=%d/%d/%d %v", bookings, sessions, payments, err)
			}
		})
	}
}

func awaitCompetingTransaction(t *testing.T, ctx context.Context, result <-chan error) error {
	t.Helper()
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for competing operation")
	}
	return nil
}

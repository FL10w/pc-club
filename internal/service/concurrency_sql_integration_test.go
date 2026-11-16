//go:build integration

package service

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"myproject/internal/database"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestConcurrencySQLPGSnapshotIsolationCannotHideCommittedSession(t *testing.T) {
	for _, isolation := range []pgx.TxIsoLevel{pgx.RepeatableRead, pgx.Serializable} {
		t.Run(string(isolation), func(t *testing.T) {
			f := newSessionPGFixture(t, "75", "0")
			other := reservationPGOtherUser(t, f, "a09-snapshot")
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

func TestConcurrencySQLPGSnapshotIsolationCannotHideCommittedReservation(t *testing.T) {
	for _, isolation := range []pgx.TxIsoLevel{pgx.RepeatableRead, pgx.Serializable} {
		t.Run(string(isolation), func(t *testing.T) {
			f, reservations := newReservationPGFixture(t)
			other := reservationPGOtherUser(t, f, "a09-booking-snapshot")
			tx, err := f.pool.BeginTx(f.ctx, pgx.TxOptions{IsoLevel: isolation})
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(f.ctx)
			var before int
			if err := tx.QueryRow(f.ctx, "SELECT count(*) FROM reservations").Scan(&before); err != nil || before != 0 {
				t.Fatalf("initial snapshot=%d %v", before, err)
			}
			from := time.Now().UTC().Add(5 * time.Minute)
			if _, err := reservations.CreateReservation(f.ctx, f.db, CreateReservationInput{UserID: other, PlaceID: f.places[0], StartsAt: from, EndsAt: from.Add(time.Hour)}); err != nil {
				t.Fatal(err)
			}
			_, err = tx.Exec(f.ctx, `WITH moment AS (SELECT clock_timestamp() AS t)
				INSERT INTO sessions(user_id,place_id,tariff_id,duration_minutes,started_at,planned_end_at,base_price,discount_amount,total_price,status)
				SELECT $1,$2,$3,60,t,t+INTERVAL '60 minutes',75,0,75,'active' FROM moment`, f.userID, f.places[0], f.tariff)
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "0A000" || pgErr.ConstraintName != "a09_claim_isolation" {
				t.Fatalf("stale %s snapshot accepted session over booking: %v", isolation, err)
			}
			_ = tx.Rollback(f.ctx)
			var bookings, sessions, payments int
			if err := f.pool.QueryRow(f.ctx, `SELECT (SELECT count(*) FROM reservations),(SELECT count(*) FROM sessions),(SELECT count(*) FROM payments WHERE purpose='session')`).Scan(&bookings, &sessions, &payments); err != nil || bookings != 1 || sessions != 0 || payments != 0 {
				t.Fatalf("after conflict bookings/sessions/payments=%d/%d/%d %v", bookings, sessions, payments, err)
			}
		})
	}
}

func TestConcurrencySQLPGReadCommittedAndUncommittedRemainSupported(t *testing.T) {
	for _, isolation := range []pgx.TxIsoLevel{pgx.ReadCommitted, pgx.ReadUncommitted} {
		t.Run(string(isolation), func(t *testing.T) {
			f := newSessionPGFixture(t, "75", "0")
			tx, err := f.pool.BeginTx(f.ctx, pgx.TxOptions{IsoLevel: isolation})
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(f.ctx)
			from := time.Now().UTC().Add(time.Hour)
			var id int64
			if err := tx.QueryRow(f.ctx, `INSERT INTO reservations(user_id,place_id,starts_at,ends_at,status) VALUES($1,$2,$3,$4,'pending') RETURNING reservation_id`, f.userID, f.places[0], from, from.Add(time.Hour)).Scan(&id); err != nil {
				t.Fatal(err)
			}
			if _, err := tx.Exec(f.ctx, "UPDATE reservations SET note='safe isolation' WHERE reservation_id=$1", id); err != nil {
				t.Fatal(err)
			}
			if err := tx.Commit(f.ctx); err != nil {
				t.Fatal(err)
			}
			var count int
			if err := f.pool.QueryRow(f.ctx, "SELECT count(*) FROM reservations WHERE reservation_id=$1 AND note='safe isolation'", id).Scan(&count); err != nil || count != 1 {
				t.Fatalf("safe isolation failed to persist booking: %d %v", count, err)
			}
		})
	}
}

func TestConcurrencySQLPGMigrationPreservesHistoryAndConstraints(t *testing.T) {
	f := newSessionPGFixture(t, "75", "200")
	if _, err := f.start("balance", "", 0); err != nil {
		t.Fatal(err)
	}
	snapshot := func() string {
		t.Helper()
		var data string
		if err := f.pool.QueryRow(f.ctx, `SELECT jsonb_build_object(
			'users',(SELECT jsonb_agg(to_jsonb(u) ORDER BY user_id) FROM users u),
			'reservations',(SELECT jsonb_agg(to_jsonb(r) ORDER BY reservation_id) FROM reservations r),
			'sessions',(SELECT jsonb_agg(to_jsonb(s) ORDER BY session_id) FROM sessions s),
			'payments',(SELECT jsonb_agg(to_jsonb(p) ORDER BY payment_id) FROM payments p),
			'ledger',(SELECT jsonb_agg(to_jsonb(b) ORDER BY transaction_id) FROM balance_transactions b),
			'audit',(SELECT jsonb_agg(to_jsonb(a) ORDER BY audit_id) FROM audit_log a))::text`).Scan(&data); err != nil {
			t.Fatal(err)
		}
		return data
	}
	before := snapshot()
	script, err := os.ReadFile(filepath.Join("..", "..", "SQL_Scripts", "a09_concurrency.sql"))
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := f.pool.Exec(f.ctx, string(script), pgx.QueryExecModeSimpleProtocol); err != nil {
			t.Fatal(err)
		}
	}
	if after := snapshot(); after != before {
		t.Fatal("repeat migration changed session/payment/balance/audit history")
	}
	var guards, exclusions, indexes int
	if err := f.pool.QueryRow(f.ctx, `SELECT
		(SELECT count(*) FROM pg_trigger WHERE tgname='trg_a09_claim_isolation' AND tgenabled='O' AND tgrelid IN ('reservations'::regclass,'sessions'::regclass)),
		(SELECT count(*) FROM pg_constraint WHERE conname='ex_reservations_no_overlap' AND contype='x'),
		(SELECT count(*) FROM pg_index WHERE indisunique AND indrelid='sessions'::regclass AND indexrelid IN ('uq_sessions_one_active_per_user'::regclass,'uq_sessions_one_active_per_place'::regclass))`).Scan(&guards, &exclusions, &indexes); err != nil || guards != 2 || exclusions != 1 || indexes != 2 {
		t.Fatalf("missing guard/EXCLUDE/UNIQUE: %d/%d/%d %v", guards, exclusions, indexes, err)
	}
}

func TestConcurrencySQLPGAPIServicesOverrideUnsafePoolDefault(t *testing.T) {
	for _, isolation := range []pgx.TxIsoLevel{pgx.RepeatableRead, pgx.Serializable} {
		t.Run(string(isolation), func(t *testing.T) {
			f := newSessionPGFixture(t, "75", "0")
			config := f.pool.Config()
			config.ConnConfig.RuntimeParams["default_transaction_isolation"] = string(isolation)
			config.MaxConns = 2
			pool, err := pgxpool.NewWithConfig(f.ctx, config)
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			var configured string
			if err := pool.QueryRow(f.ctx, "SHOW default_transaction_isolation").Scan(&configured); err != nil || configured != string(isolation) {
				t.Fatalf("default isolation=%q %v", configured, err)
			}
			db := database.New(pool)
			session, err := f.svc.StartSession(f.ctx, db, f.userID, f.places[0], f.tariff, 60, "", "cash")
			if err != nil {
				t.Fatalf("start did not choose READ COMMITTED: %v", err)
			}
			if err := f.svc.CompleteSession(f.ctx, db, session.SessionID); err != nil {
				t.Fatalf("complete did not choose READ COMMITTED: %v", err)
			}
			bookings := NewReservationUseCase(repository.NewReservationRepository(repository.NewSessionRepository()), repository.NewUserRepository(), repository.NewZoneRepository(), time.Now)
			from := time.Now().UTC().Add(time.Hour)
			booking, err := bookings.CreateReservation(f.ctx, db, CreateReservationInput{UserID: f.userID, PlaceID: f.places[0], StartsAt: from, EndsAt: from.Add(time.Hour)})
			if err != nil {
				t.Fatalf("create did not choose READ COMMITTED: %v", err)
			}
			note := "safe isolation"
			if _, err := bookings.UpdateReservation(f.ctx, db, booking.ReservationID, UpdateReservationInput{Note: &note}); err != nil {
				t.Fatalf("update did not choose READ COMMITTED: %v", err)
			}
			if _, err := bookings.ConfirmReservation(f.ctx, db, booking.ReservationID); err != nil {
				t.Fatalf("confirm did not choose READ COMMITTED: %v", err)
			}
			if _, err := bookings.CancelReservation(f.ctx, db, booking.ReservationID); err != nil {
				t.Fatalf("cancel did not choose READ COMMITTED: %v", err)
			}
			var sessions, payments, cancelled int
			if err := f.pool.QueryRow(f.ctx, `SELECT (SELECT count(*) FROM sessions WHERE status='completed'),(SELECT count(*) FROM payments WHERE purpose='session'),(SELECT count(*) FROM reservations WHERE status='cancelled')`).Scan(&sessions, &payments, &cancelled); err != nil || sessions != 1 || payments != 1 || cancelled != 1 {
				t.Fatalf("final services state=%d/%d/%d %v", sessions, payments, cancelled, err)
			}
		})
	}
}

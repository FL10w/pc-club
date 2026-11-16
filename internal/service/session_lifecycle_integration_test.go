//go:build integration

package service

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"myproject/internal/model"
	"myproject/internal/money"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func sessionLifecycleBooking(t *testing.T, f *sessionPGFixture, owner, place int64, status string, from, to time.Time) int64 {
	t.Helper()
	return f.insertID(`INSERT INTO reservations(user_id,place_id,starts_at,ends_at,status)
		VALUES ($1,$2,$3,$4,$5) RETURNING reservation_id`, owner, place, from, to, status)
}

func sessionLifecycleFinancialSnapshot(t *testing.T, f *sessionPGFixture) string {
	t.Helper()
	var snapshot string
	if err := f.pool.QueryRow(f.ctx, `SELECT jsonb_build_object(
		'payments',(SELECT coalesce(jsonb_agg(to_jsonb(p) ORDER BY payment_id),'[]') FROM payments p),
		'ledger',(SELECT coalesce(jsonb_agg(to_jsonb(bt) ORDER BY transaction_id),'[]') FROM balance_transactions bt),
		'audit',(SELECT coalesce(jsonb_agg(to_jsonb(a) ORDER BY audit_id),'[]') FROM audit_log a WHERE entity_name IN ('payments','balance_transactions'))
	)::text`).Scan(&snapshot); err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func TestSessionLifecyclePGReservationStartsAndCompletesOnlyWithSession(t *testing.T) {
	for _, initial := range []string{"pending", "confirmed"} {
		t.Run(initial, func(t *testing.T) {
			f := newSessionPGFixture(t, "75", "200")
			now := time.Now().UTC()
			booking := sessionLifecycleBooking(t, f, f.userID, f.places[0], initial, now.Add(-time.Minute), now.Add(2*time.Hour))
			session, err := f.svc.StartSessionWithReservation(f.ctx, f.db, f.userID, f.places[0], f.tariff, 60, "", "balance", booking)
			if err != nil {
				t.Fatal(err)
			}
			if !session.ReservationID.Valid || session.ReservationID.Int64 != booking || session.Status != "active" {
				t.Fatalf("created session=%+v", session)
			}
			var status string
			if err := f.pool.QueryRow(f.ctx, "SELECT status FROM reservations WHERE reservation_id=$1", booking).Scan(&status); err != nil || status != initial {
				t.Fatalf("booking completed before play ended: status=%q err=%v", status, err)
			}
			var pgErr *pgconn.PgError
			if _, err := f.pool.Exec(f.ctx, "UPDATE reservations SET status='completed' WHERE reservation_id=$1", booking); !errors.As(err, &pgErr) || pgErr.ConstraintName != "a07_reservation_state" {
				t.Fatalf("manual premature completion=%v", err)
			}
			before := sessionLifecycleFinancialSnapshot(t, f)
			if err := f.svc.CompleteSession(f.ctx, f.db, session.SessionID); err != nil {
				t.Fatal(err)
			}
			stored, err := f.svc.GetSession(f.ctx, f.db, session.SessionID)
			if err != nil || stored.Status != "completed" || !stored.EndedAt.Valid || stored.EndedAt.Time.Before(stored.StartedAt) || !stored.EndedAt.Time.Before(now.Add(2*time.Hour)) {
				t.Fatalf("completed session=%+v err=%v", stored, err)
			}
			if err := f.pool.QueryRow(f.ctx, "SELECT status FROM reservations WHERE reservation_id=$1", booking).Scan(&status); err != nil || status != "completed" {
				t.Fatalf("linked booking status=%q err=%v", status, err)
			}
			if count := reservationPGAuditCount(t, f, booking); count != 2 {
				t.Fatalf("booking audit has %d records; want INSERT plus completion UPDATE", count)
			}
			if after := sessionLifecycleFinancialSnapshot(t, f); after != before {
				t.Fatal("completion changed payment, ledger, or financial audit history")
			}
			if err := f.svc.CompleteSession(f.ctx, f.db, session.SessionID); err != nil {
				t.Fatalf("repeated completion=%v", err)
			}
			if count := reservationPGAuditCount(t, f, booking); count != 2 {
				t.Fatalf("repeated completion duplicated booking audit: %d", count)
			}
			// Completing releases both the active-session unique indexes and
			// the reservation's interval claim, without deleting either history.
			if _, err := f.start("cash", "", 0); err != nil {
				t.Fatalf("completed place was not released: %v", err)
			}
			f.assertState("125.00", 2, 2, 1, 2)
		})
	}
}

func TestSessionLifecyclePGRejectsMismatchedReservationWithoutFinancialWrites(t *testing.T) {
	f := newSessionPGFixture(t, "75", "200")
	other := reservationPGOtherUser(t, f, "a08-owner")
	now := time.Now().UTC()
	for i, tc := range []struct {
		name, status string
		owner        int64
		start, end   time.Duration
		wrongPlace   bool
	}{
		{"wrong owner", "confirmed", other, -time.Minute, 2 * time.Hour, false},
		{"wrong place", "confirmed", f.userID, -time.Minute, 2 * time.Hour, true},
		{"before start", "confirmed", f.userID, time.Hour, 2 * time.Hour, false},
		{"does not fit", "confirmed", f.userID, -time.Minute, 30 * time.Minute, false},
		{"cancelled", "cancelled", f.userID, -time.Minute, 2 * time.Hour, false},
		{"completed", "completed", f.userID, -time.Minute, 2 * time.Hour, false},
		{"no show", "no_show", f.userID, -time.Minute, 2 * time.Hour, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			place := f.places[i]
			booking := sessionLifecycleBooking(t, f, tc.owner, place, tc.status, now.Add(tc.start), now.Add(tc.end))
			if tc.wrongPlace {
				place = f.places[9]
			}
			if _, err := f.svc.StartSessionWithReservation(f.ctx, f.db, f.userID, place, f.tariff, 60, "", "balance", booking); !errors.Is(err, ErrReservationNotApplicable) {
				t.Fatalf("invalid reservation start=%v", err)
			}
		})
	}
	if _, err := f.svc.StartSessionWithReservation(f.ctx, f.db, f.userID, f.places[9], f.tariff, 60, "", "balance", 9223372036854775807); !errors.Is(err, ErrReservationNotFound) {
		t.Fatalf("missing booking=%v", err)
	}
	f.assertState("200.00", 0, 0, 0, 0)
}

func TestSessionLifecyclePGInsufficientBalanceKeepsReservationOpen(t *testing.T) {
	f := newSessionPGFixture(t, "75", "74.99")
	now := time.Now().UTC()
	booking := sessionLifecycleBooking(t, f, f.userID, f.places[0], "confirmed", now.Add(-time.Minute), now.Add(2*time.Hour))
	if _, err := f.svc.StartSessionWithReservation(f.ctx, f.db, f.userID, f.places[0], f.tariff, 60, "", "balance", booking); !errors.Is(err, ErrInsufficientBalance) {
		t.Fatalf("insufficient balance=%v", err)
	}
	var status string
	if err := f.pool.QueryRow(f.ctx, "SELECT status FROM reservations WHERE reservation_id=$1", booking).Scan(&status); err != nil || status != "confirmed" {
		t.Fatalf("failed start changed booking: %q %v", status, err)
	}
	if count := reservationPGAuditCount(t, f, booking); count != 1 {
		t.Fatalf("failed start added booking audit: %d", count)
	}
	f.assertState("74.99", 0, 0, 0, 0)
}

func TestSessionLifecyclePGConcurrentReservationStartsAndCompletions(t *testing.T) {
	f := newSessionPGFixture(t, "75", "200")
	now := time.Now().UTC()
	booking := sessionLifecycleBooking(t, f, f.userID, f.places[0], "pending", now.Add(-time.Minute), now.Add(2*time.Hour))
	const requests = 6
	gate := make(chan struct{})
	type result struct {
		session *model.Session
		err     error
	}
	results := make(chan result, requests)
	for range requests {
		go func() {
			<-gate
			session, err := f.svc.StartSessionWithReservation(f.ctx, f.db, f.userID, f.places[0], f.tariff, 60, "", "balance", booking)
			results <- result{session, err}
		}()
	}
	close(gate)
	var session *model.Session
	for range requests {
		got := <-results
		if got.err == nil {
			if session != nil {
				t.Fatal("two starts committed for one booking")
			}
			session = got.session
		} else if !errors.Is(got.err, ErrAlreadyActiveSession) {
			t.Errorf("unexpected concurrent start=%v", got.err)
		}
	}
	if session == nil {
		t.Fatal("all concurrent starts failed")
	}
	before := sessionLifecycleFinancialSnapshot(t, f)
	completed := make(chan error, requests)
	gate = make(chan struct{})
	for range requests {
		go func() { <-gate; completed <- f.svc.CompleteSession(f.ctx, f.db, session.SessionID) }()
	}
	close(gate)
	for range requests {
		if err := <-completed; err != nil {
			t.Errorf("unexpected concurrent completion=%v", err)
		}
	}
	var completionAudit int
	if err := f.pool.QueryRow(f.ctx, "SELECT count(*) FROM audit_log WHERE entity_name='sessions' AND entity_id=$1 AND operation='UPDATE'", session.SessionID).Scan(&completionAudit); err != nil || completionAudit != 1 || reservationPGAuditCount(t, f, booking) != 2 {
		t.Fatalf("completion audit=%d bookingaudit=%d err=%v", completionAudit, reservationPGAuditCount(t, f, booking), err)
	}
	if after := sessionLifecycleFinancialSnapshot(t, f); after != before {
		t.Fatal("concurrent completion changed financial history")
	}
	f.assertState("125.00", 1, 1, 1, 1)
}

func TestSessionLifecyclePGDifferentUsersCannotStartOnSamePlace(t *testing.T) {
	f := newSessionPGFixture(t, "75", "0")
	other := reservationPGOtherUser(t, f, "a08-place")
	gate := make(chan struct{})
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for _, owner := range []int64{f.userID, other} {
		wg.Add(1)
		go func(owner int64) {
			defer wg.Done()
			<-gate
			_, err := f.svc.StartSession(f.ctx, f.db, owner, f.places[0], f.tariff, 60, "", "cash")
			results <- err
		}(owner)
	}
	close(gate)
	wg.Wait()
	winners := 0
	for range 2 {
		if err := <-results; err == nil {
			winners++
		} else if !errors.Is(err, ErrPlaceUnavailable) {
			t.Errorf("same-place start=%v", err)
		}
	}
	var sessions, payments int
	if err := f.pool.QueryRow(f.ctx, `SELECT (SELECT count(*) FROM sessions),(SELECT count(*) FROM payments WHERE purpose='session')`).Scan(&sessions, &payments); err != nil || winners != 1 || sessions != 1 || payments != 1 {
		t.Fatalf("same-place winners=%d sessions/payments=%d/%d err=%v", winners, sessions, payments, err)
	}
}

func TestSessionLifecyclePGRawSessionAndA07CancellationSerializeBothOrders(t *testing.T) {
	for _, cancellationFirst := range []bool{false, true} {
		name := "session first"
		if cancellationFirst {
			name = "cancellation first"
		}
		t.Run(name, func(t *testing.T) {
			f := newSessionPGFixture(t, "75", "0")
			now := time.Now().UTC()
			booking := sessionLifecycleBooking(t, f, f.userID, f.places[0], "confirmed", now.Add(-time.Minute), now.Add(2*time.Hour))
			controller, err := f.pool.Begin(f.ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer controller.Rollback(f.ctx)
			result := make(chan error, 1)
			if cancellationFirst {
				// Match A07's lock order but hold the transaction at commit so
				// the competing start must recheck the cancelled status.
				if _, err := controller.Exec(f.ctx, "SELECT 1 FROM users WHERE user_id=$1 FOR UPDATE", f.userID); err != nil {
					t.Fatal(err)
				}
				if _, err := controller.Exec(f.ctx, "UPDATE reservations SET status='cancelled' WHERE reservation_id=$1", booking); err != nil {
					t.Fatal(err)
				}
				go func() {
					_, err := f.svc.StartSessionWithReservation(f.ctx, f.db, f.userID, f.places[0], f.tariff, 60, "", "cash", booking)
					result <- err
				}()
			} else {
				// A raw SQL INSERT must take the same user/place/reservation
				// claim locks as Go; no application hook supplies these locks.
				if _, err := reservationPGInsertSession(f, controller, f.places[0], booking, now); err != nil {
					t.Fatal(err)
				}
				reservations := NewReservationUseCase(repository.NewReservationRepository(repository.NewSessionRepository()), repository.NewUserRepository(), repository.NewZoneRepository(), time.Now)
				go func() {
					_, err := reservations.CancelReservation(f.ctx, f.db, booking)
					result <- err
				}()
			}
			waitPlacePGBlockedRequest(t, f)
			if err := controller.Commit(f.ctx); err != nil {
				t.Fatal(err)
			}
			got := waitPlacePGResult(t, f.ctx, result)
			wantStatus, wantCount := "confirmed", 1
			if cancellationFirst {
				wantStatus, wantCount = "cancelled", 0
				if !errors.Is(got, ErrReservationNotApplicable) {
					t.Fatalf("start after cancelled booking=%v", got)
				}
			} else if !errors.Is(got, ErrReservationStateConflict) {
				t.Fatalf("cancel after linked session=%v", got)
			}
			var status string
			var sessions, payments int
			if err := f.pool.QueryRow(f.ctx, `SELECT status,(SELECT count(*) FROM sessions),(SELECT count(*) FROM payments WHERE purpose='session') FROM reservations WHERE reservation_id=$1`, booking).Scan(&status, &sessions, &payments); err != nil || status != wantStatus || sessions != wantCount || payments != wantCount {
				t.Fatalf("serialized status=%q sessions/payments=%d/%d err=%v", status, sessions, payments, err)
			}
		})
	}
}

func TestSessionLifecyclePGCompletionAuditFailureRollsBackSessionAndBooking(t *testing.T) {
	f := newSessionPGFixture(t, "75", "200")
	now := time.Now().UTC()
	booking := sessionLifecycleBooking(t, f, f.userID, f.places[0], "confirmed", now.Add(-time.Minute), now.Add(2*time.Hour))
	session, err := f.svc.StartSessionWithReservation(f.ctx, f.db, f.userID, f.places[0], f.tariff, 60, "", "balance", booking)
	if err != nil {
		t.Fatal(err)
	}
	before := sessionLifecycleFinancialSnapshot(t, f)
	f.exec(`CREATE FUNCTION a08_fail_completion_audit() RETURNS TRIGGER LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'A08 injected mandatory audit failure'; END $$;
		CREATE TRIGGER a08_fail_completion_audit BEFORE INSERT ON audit_log FOR EACH ROW
		WHEN (NEW.entity_name='reservations' AND NEW.operation='UPDATE') EXECUTE FUNCTION a08_fail_completion_audit()`)
	if err := f.svc.CompleteSession(f.ctx, f.db, session.SessionID); err == nil {
		t.Fatal("completion committed despite mandatory reservation audit failure")
	}
	stored, err := f.svc.GetSession(f.ctx, f.db, session.SessionID)
	if err != nil || stored.Status != "active" || stored.EndedAt.Valid {
		t.Fatalf("failed completion left session=%+v err=%v", stored, err)
	}
	var status string
	if err := f.pool.QueryRow(f.ctx, "SELECT status FROM reservations WHERE reservation_id=$1", booking).Scan(&status); err != nil || status != "confirmed" || reservationPGAuditCount(t, f, booking) != 1 {
		t.Fatalf("failed completion left reservation=%q err=%v", status, err)
	}
	if after := sessionLifecycleFinancialSnapshot(t, f); after != before {
		t.Fatal("failed completion changed financial history")
	}
	f.exec("DROP TRIGGER a08_fail_completion_audit ON audit_log")
	if err := f.svc.CompleteSession(f.ctx, f.db, session.SessionID); err != nil {
		t.Fatal(err)
	}
}

func TestSessionLifecyclePGReadHistoryAndPriceSnapshotsRemainStable(t *testing.T) {
	f := newSessionPGFixture(t, "125.50", "200")
	f.discount("percent", "20", "")
	first, err := f.start("balance", "B04", 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.CompleteSession(f.ctx, f.db, first.SessionID); err != nil {
		t.Fatal(err)
	}
	f.exec("UPDATE tariffs SET price=500 WHERE tariff_id=$1", f.tariff)
	f.exec("UPDATE discounts SET value=50 WHERE code='B04'")
	second, err := f.start("cash", "", 1)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := f.svc.GetSession(f.ctx, f.db, first.SessionID)
	if err != nil || money.Format(stored.BasePrice) != "125.50" || money.Format(stored.DiscountAmount) != "25.10" || money.Format(stored.TotalPrice) != "100.40" {
		t.Fatalf("stored snapshot changed: %+v err=%v", stored, err)
	}
	rows, err := f.svc.ListSessions(f.ctx, f.db, SessionFilter{UserID: &f.userID, Limit: 1})
	if err != nil || len(rows) != 1 || rows[0].SessionID != second.SessionID {
		t.Fatalf("newest first page=%+v err=%v", rows, err)
	}
	rows, err = f.svc.ListSessions(f.ctx, f.db, SessionFilter{UserID: &f.userID, Limit: 1, Offset: 1})
	if err != nil || len(rows) != 1 || rows[0].SessionID != first.SessionID {
		t.Fatalf("second page=%+v err=%v", rows, err)
	}
	completed := "completed"
	rows, err = f.svc.ListSessions(f.ctx, f.db, SessionFilter{PlaceID: &first.PlaceID, TariffID: &f.tariff, Status: &completed, Limit: 50})
	if err != nil || len(rows) != 1 || rows[0].SessionID != first.SessionID {
		t.Fatalf("filtered history=%+v err=%v", rows, err)
	}
	missing := int64(9223372036854775807)
	rows, err = f.svc.ListSessions(f.ctx, f.db, SessionFilter{UserID: &missing, Limit: 50})
	if err != nil || rows == nil || len(rows) != 0 {
		t.Fatalf("empty history=%#v err=%v", rows, err)
	}
	if _, err := f.svc.GetSession(f.ctx, f.db, missing); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("missing session=%v", err)
	}
	if err := f.svc.CompleteSession(f.ctx, f.db, missing); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("missing completion=%v", err)
	}
	// Snapshot and the terminal end time remain protected even for direct SQL.
	for _, query := range []string{
		"UPDATE sessions SET base_price=0,total_price=0,discount_amount=0 WHERE session_id=$1",
		"UPDATE sessions SET ended_at=ended_at+INTERVAL '1 minute' WHERE session_id=$1",
		"UPDATE sessions SET status='active',ended_at=NULL WHERE session_id=$1",
	} {
		if _, err := f.pool.Exec(f.ctx, query, first.SessionID); err == nil {
			t.Fatalf("protected history modified: %s", query)
		}
	}
}

func TestSessionLifecyclePGMigrationIsRepeatableAndPreservesHistory(t *testing.T) {
	f := newSessionPGFixture(t, "75", "200")
	now := time.Now().UTC()
	booking := sessionLifecycleBooking(t, f, f.userID, f.places[0], "pending", now.Add(-time.Minute), now.Add(2*time.Hour))
	session, err := f.svc.StartSessionWithReservation(f.ctx, f.db, f.userID, f.places[0], f.tariff, 60, "", "balance", booking)
	if err != nil {
		t.Fatal(err)
	}
	before := sessionLifecycleFinancialSnapshot(t, f)
	script, err := os.ReadFile(filepath.Join("..", "..", "SQL_Scripts", "a08_sessions.sql"))
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := f.pool.Exec(f.ctx, string(script), pgx.QueryExecModeSimpleProtocol); err != nil {
			t.Fatal(err)
		}
	}
	if after := sessionLifecycleFinancialSnapshot(t, f); after != before || reservationPGAuditCount(t, f, booking) != 1 {
		t.Fatal("migration changed history or duplicated audit")
	}
	if err := f.svc.CompleteSession(f.ctx, f.db, session.SessionID); err != nil {
		t.Fatal(err)
	}
	if count := reservationPGAuditCount(t, f, booking); count != 2 {
		t.Fatalf("repeat installation duplicated completion trigger: audit=%d", count)
	}
}

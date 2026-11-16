package service

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"testing"
	"time"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type lifecycleUnitSessions struct {
	sessionUnitSessionRepo
	current                               model.Session
	getErr, lockErr, completeErr, listErr error
	rows                                  []model.Session
	filter                                repository.SessionFilter
	completed                             int
	endedAt                               time.Time
}

func (r *lifecycleUnitSessions) GetSessionByID(_ context.Context, _ database.DB, _ int64) (*model.Session, error) {
	if r.getErr != nil {
		return nil, r.getErr
	}
	copy := r.current
	return &copy, nil
}

func (r *lifecycleUnitSessions) GetSessionByIDForUpdate(_ context.Context, db database.DB, _ int64) (*model.Session, error) {
	r.h.record(db, "lock session")
	if r.lockErr != nil {
		return nil, r.lockErr
	}
	copy := r.current
	return &copy, nil
}

func (r *lifecycleUnitSessions) CompleteSession(_ context.Context, db database.DB, _ int64, endedAt time.Time) (int64, error) {
	r.h.record(db, "complete session")
	r.completed++
	r.endedAt = endedAt
	return r.current.UserID, r.completeErr
}

func (r *lifecycleUnitSessions) ListSessions(_ context.Context, _ database.DB, filter repository.SessionFilter) ([]model.Session, error) {
	r.filter = filter
	return r.rows, r.listErr
}

type lifecycleUnitReservations struct {
	repository.ReservationRepository
	h           *sessionUnitHarness
	reservation model.Reservation
	err         error
	locks       int
}

func (r *lifecycleUnitReservations) GetReservationByIDForUpdate(_ context.Context, db database.DB, _ int64) (*model.Reservation, error) {
	r.h.record(db, "lock reservation")
	r.locks++
	if r.err != nil {
		return nil, r.err
	}
	copy := r.reservation
	return &copy, nil
}

func newLifecycleUnitHarness(t *testing.T) (*sessionUnitHarness, *lifecycleUnitSessions, *lifecycleUnitReservations) {
	t.Helper()
	h := newSessionUnitHarness(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	sessions := &lifecycleUnitSessions{sessionUnitSessionRepo: sessionUnitSessionRepo{h: h}, current: model.Session{SessionID: 10, UserID: 1, PlaceID: 2, TariffID: 4, StartedAt: now.Add(-time.Minute), Status: "active"}}
	reservations := &lifecycleUnitReservations{h: h, reservation: model.Reservation{ReservationID: 9, UserID: 1, PlaceID: 2, StartsAt: now.Add(-time.Minute), EndsAt: now.Add(2 * time.Hour), Status: "confirmed"}}
	svc := h.svc.(*sessionUseCase)
	svc.sessionRepo, svc.reservationRepo = sessions, reservations
	return h, sessions, reservations
}

func TestSessionLifecycleReservedStartUsesExistingFinancialFlow(t *testing.T) {
	h, _, reservations := newLifecycleUnitHarness(t)
	session, err := h.svc.StartSessionWithReservation(t.Context(), h.db, 1, 2, 4, 60, "VIP25", "balance", 9)
	if err != nil {
		t.Fatal(err)
	}
	if session.ReservationID != (sql.NullInt64{Int64: 9, Valid: true}) || session.TotalPrice != 45 || reservations.locks != 1 {
		t.Fatalf("incorrect reserved session: %+v", session)
	}
	if len(h.payments) != 1 || len(h.ledger) != 1 || h.ledger[0].Amount != -45 || len(h.audit) != 1 || h.tx.commits != 1 {
		t.Fatal("booking must use exactly one existing session/payment/ledger/audit transaction")
	}
	if !reflect.DeepEqual(h.events[:6], []string{"begin", "lock user", "active session", "place", "zone", "device"}) || h.events[6] != "lock reservation" {
		t.Fatalf("incorrect lock order: %v", h.events)
	}
}

func TestSessionLifecycleRejectsInvalidReservationBeforeFinancialWrites(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*lifecycleUnitReservations)
		want   error
	}{
		{"missing", func(r *lifecycleUnitReservations) { r.err = pgx.ErrNoRows }, ErrReservationNotFound},
		{"owner", func(r *lifecycleUnitReservations) { r.reservation.UserID = 99 }, ErrReservationNotApplicable},
		{"place", func(r *lifecycleUnitReservations) { r.reservation.PlaceID = 99 }, ErrReservationNotApplicable},
		{"cancelled", func(r *lifecycleUnitReservations) { r.reservation.Status = "cancelled" }, ErrReservationNotApplicable},
		{"future", func(r *lifecycleUnitReservations) { r.reservation.StartsAt = time.Now().Add(time.Hour) }, ErrReservationNotApplicable},
		{"short interval", func(r *lifecycleUnitReservations) { r.reservation.EndsAt = time.Now().Add(time.Minute) }, ErrReservationNotApplicable},
		{"database", func(r *lifecycleUnitReservations) { r.err = errors.New("booking database offline") }, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _, reservations := newLifecycleUnitHarness(t)
			tc.change(reservations)
			_, err := h.svc.StartSessionWithReservation(t.Context(), h.db, 1, 2, 4, 60, "", "cash", 9)
			want := tc.want
			if want == nil {
				want = reservations.err
			}
			if !errors.Is(err, want) {
				t.Fatalf("want %v, got %v", want, err)
			}
			if len(h.sessions) != 0 || len(h.payments) != 0 || len(h.audit) != 0 || h.tx.commits != 0 || h.tx.rollbacks != 1 {
				t.Fatal("invalid booking wrote financial data or failed to roll back")
			}
		})
	}
	h, _, _ := newLifecycleUnitHarness(t)
	if _, err := h.svc.StartSessionWithReservation(t.Context(), h.db, 1, 2, 4, 60, "", "cash", 0); !errors.Is(err, ErrInvalidReservationID) || h.db.begins != 0 {
		t.Fatalf("invalid booking ID: %v", err)
	}
}

func TestSessionLifecycleCompletionLocksParentsAndDoesNotCharge(t *testing.T) {
	h, sessions, reservations := newLifecycleUnitHarness(t)
	sessions.current.ReservationID = sql.NullInt64{Int64: 9, Valid: true}
	if err := h.svc.CompleteSession(t.Context(), h.db, 10); err != nil {
		t.Fatal(err)
	}
	if sessions.completed != 1 || reservations.locks != 1 || h.tx.commits != 1 || len(h.audit) != 1 {
		t.Fatal("completion must update and audit once in one transaction")
	}
	if !reflect.DeepEqual(h.events, []string{"begin", "lock user", "place", "lock reservation", "lock session", "complete session", "audit"}) {
		t.Fatalf("incorrect completion order: %v", h.events)
	}
	if sessions.endedAt.Before(sessions.current.StartedAt) || sessions.endedAt.Nanosecond()%1000 != 0 {
		t.Fatal("invalid ended_at")
	}
	if len(h.payments) != 0 || len(h.ledger) != 0 || len(h.sessions) != 0 {
		t.Fatal("completion must not create payments, ledger entries or sessions")
	}
}

func TestSessionLifecycleCompletionIsIdempotentAndPreservesTerminalState(t *testing.T) {
	for _, status := range []string{"completed", "cancelled"} {
		t.Run(status, func(t *testing.T) {
			h, sessions, _ := newLifecycleUnitHarness(t)
			sessions.current.Status = status
			err := h.svc.CompleteSession(t.Context(), h.db, 10)
			if status == "completed" && err != nil {
				t.Fatal(err)
			}
			if status == "cancelled" && !errors.Is(err, ErrSessionNotActive) {
				t.Fatalf("want state conflict, got %v", err)
			}
			if sessions.completed != 0 || len(h.audit) != 0 || len(h.payments) != 0 || h.tx.commits != 0 {
				t.Fatal("terminal session was modified")
			}
		})
	}
}

func TestSessionLifecycleCompletionFailuresRollBack(t *testing.T) {
	for _, stage := range []string{"missing", "user", "place", "session lock", "update", "audit", "commit"} {
		t.Run(stage, func(t *testing.T) {
			h, sessions, _ := newLifecycleUnitHarness(t)
			failure := errors.New(stage + " failed")
			want := failure
			switch stage {
			case "missing":
				sessions.getErr = pgx.ErrNoRows
				want = ErrSessionNotFound
			case "user":
				h.userErr = failure
			case "place":
				h.placeErr = failure
			case "session lock":
				sessions.lockErr = failure
			case "update":
				sessions.completeErr = failure
			case "audit":
				h.auditErr = failure
			case "commit":
				h.tx.commitErr = failure
			}
			if err := h.svc.CompleteSession(t.Context(), h.db, 10); !errors.Is(err, want) {
				t.Fatalf("want %v, got %v", want, err)
			}
			if stage != "commit" && h.tx.commits != 0 {
				t.Fatal("failed completion committed")
			}
			if h.tx.rollbacks != 1 {
				t.Fatal("failed completion did not roll back")
			}
		})
	}
	h, _, _ := newLifecycleUnitHarness(t)
	if err := h.svc.CompleteSession(t.Context(), h.db, 0); !errors.Is(err, ErrInvalidSessionID) || h.db.begins != 0 {
		t.Fatalf("invalid ID: %v", err)
	}
}

func TestSessionLifecycleReadsValidateAndNormalizeWithoutTransactions(t *testing.T) {
	h, sessions, _ := newLifecycleUnitHarness(t)
	if _, err := h.svc.GetSession(t.Context(), h.db, 0); !errors.Is(err, ErrInvalidSessionID) {
		t.Fatal(err)
	}
	sessions.getErr = pgx.ErrNoRows
	if _, err := h.svc.GetSession(t.Context(), h.db, 10); !errors.Is(err, ErrSessionNotFound) {
		t.Fatal(err)
	}
	sessions.getErr = nil
	got, err := h.svc.GetSession(t.Context(), h.db, 10)
	if err != nil || got.SessionID != 10 {
		t.Fatalf("get: %+v %v", got, err)
	}
	user, place, tariff, reservation, status := int64(1), int64(2), int64(4), int64(9), "completed"
	filter := SessionFilter{Limit: 25, Offset: 5, UserID: &user, PlaceID: &place, TariffID: &tariff, ReservationID: &reservation, Status: &status}
	rows, err := h.svc.ListSessions(t.Context(), h.db, filter)
	if err != nil || rows == nil || len(rows) != 0 {
		t.Fatalf("empty list: %#v %v", rows, err)
	}
	if sessions.filter.Limit != 25 || sessions.filter.Offset != 5 || sessions.filter.UserID != &user || sessions.filter.ReservationID != &reservation || sessions.filter.Status != &status {
		t.Fatalf("filter lost: %+v", sessions.filter)
	}
	invalidStatus := "pending"
	for _, bad := range []SessionFilter{{Limit: 0}, {Limit: 101}, {Limit: 1, Offset: -1}, {Limit: 1, UserID: new(int64)}, {Limit: 1, Status: &invalidStatus}} {
		if _, err := h.svc.ListSessions(t.Context(), h.db, bad); err == nil {
			t.Fatalf("accepted invalid filter %+v", bad)
		}
	}
	if h.db.begins != 0 || len(h.audit) != 0 || len(h.payments) != 0 {
		t.Fatal("read endpoint performed mutations")
	}
}

func TestSessionLifecycleTranslatesConcurrentLockErrorsOnReads(t *testing.T) {
	for _, stage := range []string{"user", "active", "place", "tariff", "discount"} {
		t.Run(stage, func(t *testing.T) {
			h := newSessionUnitHarness(t)
			failure := &pgconn.PgError{Code: "40P01", Message: "deadlock details must not escape"}
			code := ""
			switch stage {
			case "user":
				h.userErr = failure
			case "active":
				h.activeErr = failure
			case "place":
				h.placeErr = failure
			case "tariff":
				h.tariffErr = failure
			case "discount":
				h.discountErr = failure
				code = "VIP25"
			}
			if _, err := h.start("cash", code); !errors.Is(err, ErrTransactionRetryable) {
				t.Fatalf("lock conflict became %v", err)
			}
			if h.tx.commits != 0 || h.tx.rollbacks != transactionMaxAttempts || len(h.payments) != 0 {
				t.Fatal("lock conflict must roll back before charging")
			}
		})
	}
}

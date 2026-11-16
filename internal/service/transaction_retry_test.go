package service

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestTransactionRetryRepeatsAbortedOperationsOnly(t *testing.T) {
	for _, code := range []string{"40P01", "40001", "55P03"} {
		t.Run(code, func(t *testing.T) {
			attempts := 0
			got, err := retryTransaction(t.Context(), func() (int, error) {
				attempts++
				if attempts < 3 {
					return 99, fmt.Errorf("wrapped: %w", &pgconn.PgError{Code: code})
				}
				return 7, nil
			})
			if err != nil || got != 7 || attempts != 3 {
				t.Fatalf("result=%d attempts=%d err=%v", got, attempts, err)
			}
		})
	}
}

func TestTransactionRetryStopsAfterThreeAbortsAndRetainsSQLState(t *testing.T) {
	attempts := 0
	got, err := retryTransaction(t.Context(), func() (int, error) {
		attempts++
		return 99, &pgconn.PgError{Code: "40001", Message: "private diagnostics"}
	})
	var pgErr *pgconn.PgError
	if got != 0 || attempts != 3 || !errors.Is(err, ErrTransactionRetryable) || !errors.As(err, &pgErr) || pgErr.Code != "40001" {
		t.Fatalf("result=%d attempts=%d err=%v", got, attempts, err)
	}
}

func TestTransactionRetryDoesNotReplayConflictsOrAmbiguousFailures(t *testing.T) {
	for _, failure := range []error{
		ErrReservationConflict, ErrSessionConflict, ErrAlreadyActiveSession,
		&pgconn.PgError{Code: "23P01", ConstraintName: "ex_reservations_no_overlap"},
		&pgconn.PgError{Code: "23505", ConstraintName: "uq_sessions_one_active_per_user"},
		&pgconn.PgError{Code: "08006"}, &pgconn.PgError{Code: "57014"}, &pgconn.PgError{Code: "0A000"},
		context.DeadlineExceeded, errors.New("network failure during commit"),
	} {
		attempts := 0
		_, err := retryTransaction(t.Context(), func() (int, error) { attempts++; return 0, failure })
		if attempts != 1 || !errors.Is(err, failure) || errors.Is(err, ErrTransactionRetryable) {
			t.Fatalf("ambiguous/business failure retried: attempts=%d err=%v", attempts, err)
		}
	}
}

func TestTransactionRetryRespectsCancellationBetweenAttempts(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	attempts := 0
	_, err := retryTransaction(ctx, func() (int, error) { attempts++; cancel(); return 0, &pgconn.PgError{Code: "40P01"} })
	if attempts != 1 || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled operation repeated: attempts=%d err=%v", attempts, err)
	}
}

func TestTransactionRetryServiceAttemptsBeginFreshAndStopsBeforeMoneyWrites(t *testing.T) {
	h := newSessionUnitHarness(t)
	h.userErr = &pgconn.PgError{Code: "40001"}
	if _, err := h.start("balance", ""); !errors.Is(err, ErrTransactionRetryable) {
		t.Fatal(err)
	}
	if h.db.begins != 3 || h.tx.rollbacks != 3 || h.tx.commits != 0 || len(h.payments) != 0 {
		t.Fatalf("incorrect retries: begin=%d rollback=%d commit=%d payments=%d", h.db.begins, h.tx.rollbacks, h.tx.commits, len(h.payments))
	}
	h2 := newReservationUnitHarness()
	h2.db.beginErr = &pgconn.PgError{Code: "40P01"}
	if _, err := h2.service().CreateReservation(t.Context(), h2.db, h2.input()); !errors.Is(err, ErrTransactionRetryable) || h2.db.begins != 3 || h2.writes != 0 {
		t.Fatalf("reservation retries=%d writes=%d err=%v", h2.db.begins, h2.writes, err)
	}
}

func TestTransactionBusinessAndTemporaryErrorsRemainDistinct(t *testing.T) {
	for _, tc := range []struct {
		code, constraint string
		want             error
	}{
		{"23505", "uq_sessions_one_active_per_user", ErrAlreadyActiveSession},
		{"23505", "uq_sessions_one_active_per_place", ErrPlaceUnavailable},
		{"23505", "sessions_reservation_id_key", ErrReservationNotApplicable},
		{"23505", "uq_payments_successful_session", ErrSessionPaymentConflict},
		{"23505", "uq_balance_transaction_once_per_payment_type", ErrSessionPaymentConflict},
		{"40P01", "", ErrTransactionRetryable}, {"40001", "", ErrTransactionRetryable},
	} {
		if got := sessionStartError(&pgconn.PgError{Code: tc.code, ConstraintName: tc.constraint}); !errors.Is(got, tc.want) {
			t.Fatalf("%s/%s: got %v", tc.code, tc.constraint, got)
		}
	}
	unknown := &pgconn.PgError{Code: "23505", ConstraintName: "unrelated_private_constraint"}
	if sessionStartError(unknown) != unknown || reservationError(unknown) != unknown {
		t.Fatal("unrelated uniqueness errors must stay internal")
	}
	overlap := &pgconn.PgError{Code: "23P01", ConstraintName: "ex_reservations_no_overlap"}
	if !errors.Is(reservationError(overlap), ErrReservationConflict) {
		t.Fatal("overlap must stay a business conflict")
	}
}

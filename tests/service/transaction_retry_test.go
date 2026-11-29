package service_test

import (
	"context"
	"errors"
	"testing"

	"myproject/internal/service"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestTransactionRetryDoesNotReplayConflictsOrAmbiguousFailures(t *testing.T) {
	for _, failure := range []error{
		service.ErrReservationConflict, service.ErrSessionConflict, service.ErrAlreadyActiveSession,
		&pgconn.PgError{Code: "23P01", ConstraintName: "ex_reservations_no_overlap"},
		&pgconn.PgError{Code: "23505", ConstraintName: "uq_sessions_one_active_per_user"},
		&pgconn.PgError{Code: "08006"}, &pgconn.PgError{Code: "57014"}, &pgconn.PgError{Code: "0A000"},
		context.DeadlineExceeded, errors.New("network failure during commit"),
	} {
		attempts := 0
		_, err := service.RetryTransaction(t.Context(), func() (int, error) { attempts++; return 0, failure })
		if attempts != 1 || !errors.Is(err, failure) || errors.Is(err, service.ErrTransactionRetryable) {
			t.Fatalf("ambiguous/business failure retried: attempts=%d err=%v", attempts, err)
		}
	}
}

func TestTransactionRetryRespectsCancellationBetweenAttempts(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	attempts := 0
	_, err := service.RetryTransaction(ctx, func() (int, error) { attempts++; cancel(); return 0, &pgconn.PgError{Code: "40P01"} })
	if attempts != 1 || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled operation repeated: attempts=%d err=%v", attempts, err)
	}
}

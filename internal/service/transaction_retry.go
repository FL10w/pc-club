package service

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

var ErrTransactionRetryable = errors.New("временный конфликт транзакций, повторите запрос")

const transactionMaxAttempts = 3

// Only errors which guarantee that PostgreSQL aborted the transaction are
// retried. Network errors, timeouts, business conflicts and uncertain commit
// results must never cause a second financial operation.
func transactionRetryError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "40P01", "40001", "55P03":
			if errors.Is(err, ErrTransactionRetryable) {
				return err
			}
			return errors.Join(ErrTransactionRetryable, err)
		}
	}
	return err
}

// Each callback owns its transaction, including rollback before it returns.
// A retry starts from fresh reads; a single SQL statement is never replayed
// inside an aborted transaction. The callback must not send external payments.
func retryTransaction[T any](ctx context.Context, operation func() (T, error)) (T, error) {
	var zero T
	for attempt := 0; attempt < transactionMaxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		result, err := operation()
		err = transactionRetryError(err)
		if err == nil {
			return result, nil
		}
		if !errors.Is(err, ErrTransactionRetryable) || attempt == transactionMaxAttempts-1 {
			return zero, err
		}
		timer := time.NewTimer(time.Duration(10*(attempt+1)) * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return zero, ctx.Err()
		case <-timer.C:
		}
	}
	return zero, ErrTransactionRetryable
}

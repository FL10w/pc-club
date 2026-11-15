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
)

// Only the read methods exist on these stubs. An accidental write or a locking
// user lookup would fail instead of silently passing a read-only history test.
type historyUserRepo struct {
	repository.UserRepository
	get   func(int64) (*model.User, error)
	calls int
}

func (r *historyUserRepo) GetByID(_ context.Context, _ database.DB, id int64) (*model.User, error) {
	r.calls++
	return r.get(id)
}

type historyMoneyRepo struct {
	repository.MoneyRepository
	list  func(int64, int, int) ([]model.BalanceTransaction, error)
	calls int
}

func (r *historyMoneyRepo) ListBalanceTransactionsByUser(_ context.Context, _ database.DB, id int64, limit, offset int) ([]model.BalanceTransaction, error) {
	r.calls++
	return r.list(id, limit, offset)
}

func TestBalanceHistoryPreservesStoredAmountsAndAllOperationTypes(t *testing.T) {
	created := time.Date(2026, time.November, 15, 12, 0, 0, 0, time.UTC)
	entries := []model.BalanceTransaction{
		{TransactionID: 5, UserID: 7, TransactionType: "adjustment", Amount: -0.29, BalanceAfter: 249.71, CreatedAt: created},
		{TransactionID: 4, UserID: 7, PaymentID: sql.NullInt64{Int64: 12, Valid: true}, TransactionType: "refund", Amount: 50, BalanceAfter: 250, CreatedAt: created},
		{TransactionID: 3, UserID: 7, PaymentID: sql.NullInt64{Int64: 12, Valid: true}, TransactionType: "order_payment", Amount: -100, BalanceAfter: 200, CreatedAt: created},
		{TransactionID: 2, UserID: 7, PaymentID: sql.NullInt64{Int64: 11, Valid: true}, TransactionType: "session_payment", Amount: -200, BalanceAfter: 300, CreatedAt: created},
		{TransactionID: 1, UserID: 7, PaymentID: sql.NullInt64{Int64: 10, Valid: true}, TransactionType: "topup", Amount: 500, BalanceAfter: 500, CreatedAt: created},
	}
	users := &historyUserRepo{get: func(id int64) (*model.User, error) {
		if id != 7 {
			t.Fatalf("user lookup used ID %d, want 7", id)
		}
		return &model.User{UserID: 7, Balance: 249.71}, nil
	}}
	payments := &historyMoneyRepo{list: func(id int64, limit, offset int) ([]model.BalanceTransaction, error) {
		if id != 7 || limit != 10 || offset != 20 {
			t.Fatalf("wrong history scope/page: user=%d limit=%d offset=%d", id, limit, offset)
		}
		return entries, nil
	}}
	result, err := NewBalanceUseCase(users, payments, nil).ListTransactions(context.Background(), nil, 7, 10, 20)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(result, entries) {
		t.Fatal("history changed the stored order, signed amounts, nullable payment IDs or historical balances")
	}
	if users.calls != 1 || payments.calls != 1 {
		t.Fatal("history must check the user and read one page")
	}
}

func TestBalanceHistoryRejectsInvalidArgumentsBeforeReading(t *testing.T) {
	for _, tc := range []struct {
		name          string
		id            int64
		limit, offset int
		want          error
	}{
		{"zero ID", 0, 50, 0, ErrInvalidUserID},
		{"negative ID", -1, 50, 0, ErrInvalidUserID},
		{"zero limit", 7, 0, 0, ErrInvalidPagination},
		{"negative limit", 7, -1, 0, ErrInvalidPagination},
		{"limit above maximum", 7, 101, 0, ErrInvalidPagination},
		{"negative offset", 7, 50, -1, ErrInvalidPagination},
	} {
		t.Run(tc.name, func(t *testing.T) {
			users := &historyUserRepo{}
			payments := &historyMoneyRepo{}
			_, err := NewBalanceUseCase(users, payments, nil).ListTransactions(context.Background(), nil, tc.id, tc.limit, tc.offset)
			if !errors.Is(err, tc.want) || users.calls != 0 || payments.calls != 0 {
				t.Fatalf("invalid arguments used repositories or returned wrong error: %v", err)
			}
		})
	}
}

func TestBalanceHistoryDistinguishesMissingUserFromDatabaseFailure(t *testing.T) {
	storageFailure := errors.New("database read failed")
	for _, tc := range []struct {
		name               string
		userErr, ledgerErr error
		want               error
		listCalls          int
	}{
		{"missing user", pgx.ErrNoRows, nil, ErrUserNotFound, 0},
		{"failed user lookup", storageFailure, nil, storageFailure, 0},
		{"failed ledger read", nil, storageFailure, storageFailure, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			users := &historyUserRepo{get: func(int64) (*model.User, error) {
				return &model.User{UserID: 7}, tc.userErr
			}}
			payments := &historyMoneyRepo{list: func(int64, int, int) ([]model.BalanceTransaction, error) {
				return nil, tc.ledgerErr
			}}
			_, err := NewBalanceUseCase(users, payments, nil).ListTransactions(context.Background(), nil, 7, 50, 0)
			if !errors.Is(err, tc.want) || payments.calls != tc.listCalls {
				t.Fatalf("want error %v/list calls %d, got %v/%d", tc.want, tc.listCalls, err, payments.calls)
			}
		})
	}
}

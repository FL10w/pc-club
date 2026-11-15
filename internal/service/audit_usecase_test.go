package service

import (
	"context"
	"errors"
	"testing"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/repository"
)

type auditListStub struct {
	repository.AuditRepository
	list func(string, int, int) ([]model.AuditLog, error)
}

func (s auditListStub) ListFinancial(_ context.Context, _ database.DB, entity string, limit, offset int) ([]model.AuditLog, error) {
	return s.list(entity, limit, offset)
}

func TestAuditHistoryLimitsScopeAndValidatesBeforeRepository(t *testing.T) {
	for _, tc := range []struct {
		entity        string
		limit, offset int
		want          error
	}{
		{"users", 50, 0, ErrInvalidAuditEntity}, {"payments OR 1=1", 50, 0, ErrInvalidAuditEntity},
		{"payments", 0, 0, ErrInvalidPagination}, {"payments", 101, 0, ErrInvalidPagination},
		{"balance_transactions", 50, -1, ErrInvalidPagination},
	} {
		svc := NewAuditUseCase(auditListStub{list: func(string, int, int) ([]model.AuditLog, error) {
			t.Fatal("invalid arguments reached repository")
			return nil, nil
		}})
		if _, err := svc.ListFinancial(context.Background(), nil, tc.entity, tc.limit, tc.offset); !errors.Is(err, tc.want) {
			t.Fatalf("want %v, got %v", tc.want, err)
		}
	}
	for _, entity := range []string{"", "payments", "balance_transactions"} {
		failure := errors.New("database unavailable")
		svc := NewAuditUseCase(auditListStub{list: func(got string, limit, offset int) ([]model.AuditLog, error) {
			if got != entity || limit != 100 || offset != 7 {
				t.Fatal("arguments changed")
			}
			return nil, failure
		}})
		if _, err := svc.ListFinancial(context.Background(), nil, entity, 100, 7); !errors.Is(err, failure) {
			t.Fatalf("storage error lost: %v", err)
		}
	}
}

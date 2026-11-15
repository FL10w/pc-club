package service

import (
	"context"
	"errors"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/repository"
)

var ErrInvalidAuditEntity = errors.New("entity_name должен быть payments или balance_transactions")

type AuditUseCase interface {
	ListFinancial(ctx context.Context, db database.DB, entity string, limit, offset int) ([]model.AuditLog, error)
}

type auditService struct {
	repo repository.AuditRepository
}

func NewAuditUseCase(repo repository.AuditRepository) AuditUseCase {
	return &auditService{repo: repo}
}

func (s *auditService) ListFinancial(ctx context.Context, db database.DB, entity string, limit, offset int) ([]model.AuditLog, error) {
	if entity != "" && entity != "payments" && entity != "balance_transactions" {
		return nil, ErrInvalidAuditEntity
	}
	if limit < 1 || limit > 100 || offset < 0 {
		return nil, ErrInvalidPagination
	}
	return s.repo.ListFinancial(ctx, db, entity, limit, offset)
}

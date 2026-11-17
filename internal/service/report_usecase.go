package service

import (
	"context"
	"errors"
	"time"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/repository"
)

var ErrInvalidReportInterval = errors.New("from и to должны задавать интервал до 366 дней с окончанием позже начала")

type ReportFilter struct {
	From, To      time.Time
	Limit, Offset int
}

type ReportUseCase interface {
	ZoneUtilization(context.Context, database.DB, ReportFilter) ([]model.ZoneUtilizationRow, error)
	ReservationTrends(context.Context, database.DB, ReportFilter) ([]model.ReservationTrendRow, error)
	TariffUsage(context.Context, database.DB, ReportFilter) ([]model.TariffUsageRow, error)
}

type reportService struct{ repo repository.ReportRepository }

func NewReportUseCase(repo repository.ReportRepository) ReportUseCase {
	return &reportService{repo: repo}
}

func validatedReportFilter(f ReportFilter) (repository.ReportFilter, error) {
	f.From = f.From.UTC().Truncate(time.Microsecond)
	f.To = f.To.UTC().Truncate(time.Microsecond)
	if !validAvailabilityTime(f.From) || !validAvailabilityTime(f.To) || !f.To.After(f.From) || f.To.Sub(f.From) > 366*24*time.Hour {
		return repository.ReportFilter{}, ErrInvalidReportInterval
	}
	if f.Limit < 1 || f.Limit > 100 || f.Offset < 0 {
		return repository.ReportFilter{}, ErrInvalidPagination
	}
	return repository.ReportFilter{From: f.From, To: f.To, Limit: f.Limit, Offset: f.Offset}, nil
}

func (s *reportService) ZoneUtilization(ctx context.Context, db database.DB, f ReportFilter) ([]model.ZoneUtilizationRow, error) {
	filter, err := validatedReportFilter(f)
	if err != nil {
		return nil, err
	}
	rows, err := s.repo.ZoneUtilization(ctx, db, filter)
	if rows == nil && err == nil {
		rows = make([]model.ZoneUtilizationRow, 0)
	}
	return rows, err
}
func (s *reportService) ReservationTrends(ctx context.Context, db database.DB, f ReportFilter) ([]model.ReservationTrendRow, error) {
	filter, err := validatedReportFilter(f)
	if err != nil {
		return nil, err
	}
	rows, err := s.repo.ReservationTrends(ctx, db, filter)
	if rows == nil && err == nil {
		rows = make([]model.ReservationTrendRow, 0)
	}
	return rows, err
}
func (s *reportService) TariffUsage(ctx context.Context, db database.DB, f ReportFilter) ([]model.TariffUsageRow, error) {
	filter, err := validatedReportFilter(f)
	if err != nil {
		return nil, err
	}
	rows, err := s.repo.TariffUsage(ctx, db, filter)
	if rows == nil && err == nil {
		rows = make([]model.TariffUsageRow, 0)
	}
	return rows, err
}

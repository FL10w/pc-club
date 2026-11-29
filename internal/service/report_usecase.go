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

type ReportService struct{ repo repository.ReportRepository }

func NewReportService(repo repository.ReportRepository) *ReportService {
	return &ReportService{repo: repo}
}

func validatedReportFilter(f model.ReportFilter) (model.ReportFilter, error) {
	f.From = f.From.UTC().Truncate(time.Microsecond)
	f.To = f.To.UTC().Truncate(time.Microsecond)
	if !validAvailabilityTime(f.From) || !validAvailabilityTime(f.To) || !f.To.After(f.From) || f.To.Sub(f.From) > 366*24*time.Hour {
		return model.ReportFilter{}, ErrInvalidReportInterval
	}
	if !validPagination(f.Limit, f.Offset) {
		return model.ReportFilter{}, ErrInvalidPagination
	}
	return f, nil
}

func (s *ReportService) ZoneUtilization(ctx context.Context, db database.DB, f model.ReportFilter) ([]model.ZoneUtilizationRow, error) {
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
func (s *ReportService) ReservationTrends(ctx context.Context, db database.DB, f model.ReportFilter) ([]model.ReservationTrendRow, error) {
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
func (s *ReportService) TariffUsage(ctx context.Context, db database.DB, f model.ReportFilter) ([]model.TariffUsageRow, error) {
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

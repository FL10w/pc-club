package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/repository"
)

type reportUnitRepo struct {
	calls  int
	filter repository.ReportFilter
	err    error
}

func (r *reportUnitRepo) ZoneUtilization(_ context.Context, _ database.DB, f repository.ReportFilter) ([]model.ZoneUtilizationRow, error) {
	r.calls++
	r.filter = f
	return nil, r.err
}
func (r *reportUnitRepo) ReservationTrends(_ context.Context, _ database.DB, f repository.ReportFilter) ([]model.ReservationTrendRow, error) {
	r.calls++
	r.filter = f
	return nil, r.err
}
func (r *reportUnitRepo) TariffUsage(_ context.Context, _ database.DB, f repository.ReportFilter) ([]model.TariffUsageRow, error) {
	r.calls++
	r.filter = f
	return nil, r.err
}

func TestReportUseCaseValidatesBeforeReading(t *testing.T) {
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, filter := range []ReportFilter{
		{From: from, To: from, Limit: 50}, {From: from, To: from.Add(-time.Hour), Limit: 50},
		{From: from, To: from.Add(367 * 24 * time.Hour), Limit: 50}, {To: from, Limit: 50},
		{From: from, To: from.Add(time.Hour), Limit: 0}, {From: from, To: from.Add(time.Hour), Limit: 101},
		{From: from, To: from.Add(time.Hour), Limit: 50, Offset: -1},
	} {
		repo := &reportUnitRepo{}
		svc := NewReportUseCase(repo)
		if _, err := svc.ZoneUtilization(t.Context(), nil, filter); err == nil {
			t.Fatalf("invalid report accepted: %+v", filter)
		}
		if _, err := svc.ReservationTrends(t.Context(), nil, filter); err == nil {
			t.Fatal("invalid trends accepted")
		}
		if _, err := svc.TariffUsage(t.Context(), nil, filter); err == nil {
			t.Fatal("invalid tariff period accepted")
		}
		if repo.calls != 0 {
			t.Fatal("invalid report reached the database")
		}
	}
}

func TestReportUseCaseNormalizesUTCAndEmptyResults(t *testing.T) {
	repo := &reportUnitRepo{}
	svc := NewReportUseCase(repo)
	from := time.Date(2026, 1, 1, 3, 0, 0, 1234, time.FixedZone("Moscow", 3*60*60))
	filter := ReportFilter{From: from, To: from.Add(24 * time.Hour), Limit: 25, Offset: 5}
	if rows, err := svc.ZoneUtilization(t.Context(), nil, filter); err != nil || rows == nil || len(rows) != 0 {
		t.Fatalf("empty utilization: %#v %v", rows, err)
	}
	if rows, err := svc.ReservationTrends(t.Context(), nil, filter); err != nil || rows == nil || len(rows) != 0 {
		t.Fatalf("empty trends: %#v %v", rows, err)
	}
	if rows, err := svc.TariffUsage(t.Context(), nil, filter); err != nil || rows == nil || len(rows) != 0 {
		t.Fatalf("empty tariff usage: %#v %v", rows, err)
	}
	if repo.filter.From.Location() != time.UTC || repo.filter.From.Nanosecond() != 1000 || repo.filter.Limit != 25 || repo.filter.Offset != 5 {
		t.Fatalf("incorrect normalized arguments: %+v", repo.filter)
	}
	failure := errors.New("report database unavailable")
	repo.err = failure
	if _, err := svc.ZoneUtilization(t.Context(), nil, filter); !errors.Is(err, failure) {
		t.Fatal("database error lost")
	}
}

package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"myproject/internal/database"
	"myproject/internal/di"
	"myproject/internal/model"
	"myproject/internal/service"
)

type reportHTTPStub struct {
	service.ReportUseCase
	calls  int
	filter service.ReportFilter
	err    error
}

func (s *reportHTTPStub) ZoneUtilization(_ context.Context, _ database.DB, f service.ReportFilter) ([]model.ZoneUtilizationRow, error) {
	s.calls++
	s.filter = f
	return []model.ZoneUtilizationRow{{Rank: 1, ZoneID: 1, ZoneName: "Report zone", PlaceCount: 2, OccupiedMinutes: 30, CapacityMinutes: 120}}, s.err
}
func (s *reportHTTPStub) ReservationTrends(_ context.Context, _ database.DB, f service.ReportFilter) ([]model.ReservationTrendRow, error) {
	s.calls++
	s.filter = f
	return []model.ReservationTrendRow{}, s.err
}
func (s *reportHTTPStub) TariffUsage(_ context.Context, _ database.DB, f service.ReportFilter) ([]model.TariffUsageRow, error) {
	s.calls++
	s.filter = f
	return []model.TariffUsageRow{}, s.err
}

const reportHTTPQuery = "?from=2026-10-01T00:00:00Z&to=2026-10-02T00:00:00Z"

func TestReportHTTPRoutesForwardFiltersAndNullableAggregates(t *testing.T) {
	for _, name := range []string{"zone-utilization", "reservation-trends", "tariff-usage"} {
		stub := &reportHTTPStub{}
		mux := http.NewServeMux()
		registerReportRoutes(mux, &di.Container{ReportUseCase: stub})
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/reports/"+name+reportHTTPQuery+"&limit=25&offset=3", nil))
		if w.Code != 200 || stub.calls != 1 || stub.filter.Limit != 25 || stub.filter.Offset != 3 || stub.filter.From.Format("2006-01-02") != "2026-10-01" {
			t.Fatalf("%s status=%d filter=%+v body=%s", name, w.Code, stub.filter, w.Body)
		}
		var rows []map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || rows == nil {
			t.Fatalf("report must be a JSON array: %s", w.Body)
		}
		if name == "zone-utilization" && (len(rows) != 1 || rows[0]["utilization_percent"] != nil) {
			t.Fatalf("undefined ratio must be null: %s", w.Body)
		}
	}
}

func TestReportHTTPRejectsMalformedFiltersBeforeService(t *testing.T) {
	for _, query := range []string{"", "?from=nope&to=2026-10-02T00:00:00Z", reportHTTPQuery + "&unknown=1", reportHTTPQuery + "&limit=0", reportHTTPQuery + "&limit=101", reportHTTPQuery + "&offset=-1", reportHTTPQuery + "&from=2026-10-01T00:00:00Z", "?from=2026-10-01T00:00:00%2B24:00&to=2026-10-02T00:00:00Z"} {
		stub := &reportHTTPStub{}
		mux := http.NewServeMux()
		registerReportRoutes(mux, &di.Container{ReportUseCase: stub})
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/reports/zone-utilization"+query, nil))
		if w.Code != 400 || stub.calls != 0 {
			t.Fatalf("bad report parameters reached service: query=%s status=%d", query, w.Code)
		}
	}
	for _, query := range []string{"?from=2026-10-01T00:00:00Z&to=2026-10-01T00:00:00Z", "?from=2026-01-01T00:00:00Z&to=2028-01-01T00:00:00Z"} {
		mux := http.NewServeMux()
		registerReportRoutes(mux, &di.Container{ReportUseCase: service.NewReportUseCase(nil)})
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/reports/zone-utilization"+query, nil))
		if w.Code != 400 {
			t.Fatalf("invalid report interval status=%d", w.Code)
		}
	}
}

func TestReportHTTPHidesDatabaseDetailsAndUsesPublicErrors(t *testing.T) {
	for _, failure := range []error{errors.New("private SQL connection secret"), errors.Join(service.ErrInvalidReportInterval, errors.New("private SQL"))} {
		stub := &reportHTTPStub{err: failure}
		mux := http.NewServeMux()
		registerReportRoutes(mux, &di.Container{ReportUseCase: stub})
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/reports/tariff-usage"+reportHTTPQuery, nil))
		want := 500
		if errors.Is(failure, service.ErrInvalidReportInterval) {
			want = 400
		}
		if w.Code != want || strings.Contains(w.Body.String(), "private") {
			t.Fatalf("report error leaked details: %d %s", w.Code, w.Body)
		}
	}
}

func TestReportHTTPOnlyAllowsReadMethods(t *testing.T) {
	for _, name := range []string{"zone-utilization", "reservation-trends", "tariff-usage"} {
		mux := http.NewServeMux()
		registerReportRoutes(mux, &di.Container{})
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/reports/"+name, nil))
		if w.Code != 405 || w.Header().Get("Allow") != "GET, HEAD" {
			t.Fatalf("write report request accepted: %d %v", w.Code, w.Header())
		}
	}
}

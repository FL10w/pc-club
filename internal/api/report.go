package api

import (
	"context"

	"errors"
	"net/http"
	"net/url"
	"time"

	"myproject/internal/api/httpx"
	"myproject/internal/database"
	"myproject/internal/di"
	"myproject/internal/model"
	"myproject/internal/service"
)

func registerReportRoutes(mux httpx.Routes, c *di.Container) {
	registerReport(mux, c, "/api/reports/zone-utilization", (*service.ReportService).ZoneUtilization)
	registerReport(mux, c, "/api/reports/reservation-trends", (*service.ReportService).ReservationTrends)
	registerReport(mux, c, "/api/reports/tariff-usage", (*service.ReportService).TariffUsage)
}

func registerReport[Row any](mux httpx.Routes, c *di.Container, path string,
	query func(*service.ReportService, context.Context, database.DB, model.ReportFilter) ([]Row, error),
) {
	mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
		filter, err := reportFilterFromRequest(r)
		if err != nil {
			httpx.Error(w, http.StatusBadRequest, err.Error())
			return
		}
		rows, err := query(c.Reports, r.Context(), c.DB, filter)
		if err != nil {
			reportErrors.Write(w, err)
			return
		}
		httpx.JSON(w, http.StatusOK, rows)
	})
	mux.HandleFunc(path, httpx.MethodNotAllowed("GET, HEAD"))
}

func reportFilterFromRequest(r *http.Request) (model.ReportFilter, error) {
	var f model.ReportFilter
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return f, errors.New("invalid report query encoding")
	}
	for key, values := range query {
		if key != "from" && key != "to" && key != "limit" && key != "offset" {
			return f, errors.New("unknown report query parameter")
		}
		if len(values) != 1 {
			return f, errors.New("provide each report parameter once")
		}
	}
	for _, field := range []struct {
		name  string
		value *time.Time
	}{{"from", &f.From}, {"to", &f.To}} {
		*field.value, err = httpx.ParseTimestamp(query.Get(field.name))
		if err != nil {
			return f, errors.New("from and to are required RFC3339 timestamps with a valid time zone")
		}
	}
	f.Limit, f.Offset, err = httpx.Pagination(query)
	if err != nil {
		return f, err
	}
	return f, nil
}

var reportErrors = httpx.ErrorStatuses{
	{service.ErrInvalidReportInterval, http.StatusBadRequest},
	{service.ErrInvalidPagination, http.StatusBadRequest},
}

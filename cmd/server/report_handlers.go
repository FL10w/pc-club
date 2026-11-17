package main

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"time"

	"myproject/internal/di"
	"myproject/internal/service"
)

type reportHandlers struct{ container *di.Container }

func registerReportRoutes(mux *http.ServeMux, container *di.Container) {
	h := reportHandlers{container: container}
	mux.HandleFunc("GET /api/reports/zone-utilization", h.zoneUtilization)
	mux.HandleFunc("GET /api/reports/reservation-trends", h.reservationTrends)
	mux.HandleFunc("GET /api/reports/tariff-usage", h.tariffUsage)
	mux.HandleFunc("/api/reports/zone-utilization", userMethodNotAllowed("GET, HEAD"))
	mux.HandleFunc("/api/reports/reservation-trends", userMethodNotAllowed("GET, HEAD"))
	mux.HandleFunc("/api/reports/tariff-usage", userMethodNotAllowed("GET, HEAD"))
}

func (h reportHandlers) zoneUtilization(w http.ResponseWriter, r *http.Request) {
	filter, err := reportFilterFromRequest(r)
	if err != nil {
		writeUserJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	rows, err := h.container.ReportUseCase.ZoneUtilization(r.Context(), h.container.DB, filter)
	if err != nil {
		writeReportServiceError(w, err)
		return
	}
	writeUserJSON(w, http.StatusOK, rows)
}
func (h reportHandlers) reservationTrends(w http.ResponseWriter, r *http.Request) {
	filter, err := reportFilterFromRequest(r)
	if err != nil {
		writeUserJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	rows, err := h.container.ReportUseCase.ReservationTrends(r.Context(), h.container.DB, filter)
	if err != nil {
		writeReportServiceError(w, err)
		return
	}
	writeUserJSON(w, http.StatusOK, rows)
}
func (h reportHandlers) tariffUsage(w http.ResponseWriter, r *http.Request) {
	filter, err := reportFilterFromRequest(r)
	if err != nil {
		writeUserJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	rows, err := h.container.ReportUseCase.TariffUsage(r.Context(), h.container.DB, filter)
	if err != nil {
		writeReportServiceError(w, err)
		return
	}
	writeUserJSON(w, http.StatusOK, rows)
}

func reportFilterFromRequest(r *http.Request) (service.ReportFilter, error) {
	var f service.ReportFilter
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
		raw, _ := json.Marshal(query.Get(field.name))
		if !validDiscountTimestamp(raw) {
			return f, errors.New("from and to are required RFC3339 timestamps with a valid time zone")
		}
		*field.value, err = time.Parse(time.RFC3339Nano, query.Get(field.name))
		if err != nil {
			return f, errors.New("invalid report timestamp")
		}
	}
	f.Limit, err = paginationValue(r, "limit", 50, 1, 100)
	if err != nil {
		return f, err
	}
	f.Offset, err = paginationValue(r, "offset", 0, 0, -1)
	if err != nil {
		return f, err
	}
	return f, nil
}

func writeReportServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrInvalidReportInterval):
		writeUserJSONError(w, http.StatusBadRequest, service.ErrInvalidReportInterval.Error())
	case errors.Is(err, service.ErrInvalidPagination):
		writeUserJSONError(w, http.StatusBadRequest, service.ErrInvalidPagination.Error())
	default:
		log.Printf("report query failed: %v", err)
		writeUserJSONError(w, http.StatusInternalServerError, "internal server error")
	}
}

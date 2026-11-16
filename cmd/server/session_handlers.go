package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"myproject/internal/di"
	"myproject/internal/model"
	"myproject/internal/service"
)

type startSessionReq struct {
	UserID          int64  `json:"user_id"`
	PlaceID         int64  `json:"place_id"`
	TariffID        int64  `json:"tariff_id"`
	DurationMinutes int    `json:"duration_minutes"`
	DiscountCode    string `json:"discount_code"`
	PaymentMethod   string `json:"payment_method"`
	ReservationID   *int64 `json:"reservation_id"`
}

// Keep nullable database fields as JSON null, rather than sql.Null* objects.
type sessionResponse struct {
	SessionID       int64      `json:"session_id"`
	UserID          int64      `json:"user_id"`
	PlaceID         int64      `json:"place_id"`
	TariffID        int64      `json:"tariff_id"`
	ReservationID   *int64     `json:"reservation_id"`
	DiscountID      *int64     `json:"discount_id"`
	DurationMinutes int        `json:"duration_minutes"`
	StartedAt       time.Time  `json:"started_at"`
	PlannedEndAt    time.Time  `json:"planned_end_at"`
	EndedAt         *time.Time `json:"ended_at"`
	BasePrice       float64    `json:"base_price"`
	DiscountAmount  float64    `json:"discount_amount"`
	TotalPrice      float64    `json:"total_price"`
	Status          string     `json:"status"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       *time.Time `json:"updated_at"`
}

func publicSession(session *model.Session) sessionResponse {
	response := sessionResponse{
		SessionID: session.SessionID, UserID: session.UserID, PlaceID: session.PlaceID,
		TariffID: session.TariffID, DurationMinutes: session.DurationMinutes,
		StartedAt: session.StartedAt, PlannedEndAt: session.PlannedEndAt,
		BasePrice: session.BasePrice, DiscountAmount: session.DiscountAmount,
		TotalPrice: session.TotalPrice, Status: session.Status, CreatedAt: session.CreatedAt,
	}
	if session.ReservationID.Valid {
		response.ReservationID = &session.ReservationID.Int64
	}
	if session.DiscountID.Valid {
		response.DiscountID = &session.DiscountID.Int64
	}
	if session.EndedAt.Valid {
		response.EndedAt = &session.EndedAt.Time
	}
	if session.UpdatedAt.Valid {
		response.UpdatedAt = &session.UpdatedAt.Time
	}
	return response
}

type sessionHandlers struct{ container *di.Container }

func registerSessionRoutes(mux *http.ServeMux, container *di.Container) {
	h := sessionHandlers{container: container}
	mux.HandleFunc("POST /api/sessions", h.start)
	mux.HandleFunc("GET /api/sessions", h.list)
	mux.HandleFunc("GET /api/sessions/{id}", h.get)
	mux.HandleFunc("POST /api/sessions/{id}/complete", h.complete)
	mux.HandleFunc("/api/sessions", userMethodNotAllowed("GET, HEAD, POST"))
	mux.HandleFunc("/api/sessions/{id}", userMethodNotAllowed("GET, HEAD"))
	mux.HandleFunc("/api/sessions/{id}/complete", userMethodNotAllowed("POST"))
}

// Preserve the existing POST handler entry point for callers and focused tests.
// Production routing registers the same implementation alongside A08 reads.
func handleSession(container *di.Container) http.HandlerFunc {
	h := sessionHandlers{container: container}
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			userMethodNotAllowed("POST")(w, r)
			return
		}
		h.start(w, r)
	}
}

func (h sessionHandlers) start(w http.ResponseWriter, r *http.Request) {
	var req startSessionReq
	if err := decodeUserJSON(w, r, &req); err != nil {
		writeUserJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	var session *model.Session
	var err error
	if req.ReservationID != nil {
		if *req.ReservationID <= 0 {
			writeUserJSONError(w, http.StatusBadRequest, "reservation_id must be a positive integer")
			return
		}
		session, err = h.container.SessionUseCase.StartSessionWithReservation(r.Context(), h.container.DB,
			req.UserID, req.PlaceID, req.TariffID, req.DurationMinutes, req.DiscountCode, req.PaymentMethod, *req.ReservationID)
	} else {
		session, err = h.container.SessionUseCase.StartSession(r.Context(), h.container.DB,
			req.UserID, req.PlaceID, req.TariffID, req.DurationMinutes, req.DiscountCode, req.PaymentMethod)
	}
	if err != nil {
		writeSessionServiceError(w, err)
		return
	}
	w.Header().Set("Location", fmt.Sprintf("/api/sessions/%d", session.SessionID))
	// Keep B04/A05 clients compatible with the existing success contract.
	writeUserJSON(w, http.StatusOK, map[string]int64{"session_id": session.SessionID})
}

func (h sessionHandlers) get(w http.ResponseWriter, r *http.Request) {
	id, ok := sessionIDFromRequest(w, r)
	if !ok {
		return
	}
	session, err := h.container.SessionUseCase.GetSession(r.Context(), h.container.DB, id)
	if err != nil {
		writeSessionServiceError(w, err)
		return
	}
	writeUserJSON(w, http.StatusOK, publicSession(session))
}

func (h sessionHandlers) list(w http.ResponseWriter, r *http.Request) {
	filter, err := sessionFilterFromRequest(r)
	if err != nil {
		writeUserJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	sessions, err := h.container.SessionUseCase.ListSessions(r.Context(), h.container.DB, filter)
	if err != nil {
		writeSessionServiceError(w, err)
		return
	}
	response := make([]sessionResponse, 0, len(sessions))
	for i := range sessions {
		response = append(response, publicSession(&sessions[i]))
	}
	writeUserJSON(w, http.StatusOK, response)
}

func (h sessionHandlers) complete(w http.ResponseWriter, r *http.Request) {
	id, ok := sessionIDFromRequest(w, r)
	if !ok {
		return
	}
	if err := decodeSessionAction(w, r); err != nil {
		writeUserJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := h.container.SessionUseCase.CompleteSession(r.Context(), h.container.DB, id); err != nil {
		writeSessionServiceError(w, err)
		return
	}
	writeUserJSON(w, http.StatusOK, map[string]string{"status": "completed"})
}

func sessionIDFromRequest(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeUserJSONError(w, http.StatusBadRequest, "session id must be a positive integer")
		return 0, false
	}
	return id, true
}

func sessionFilterFromRequest(r *http.Request) (service.SessionFilter, error) {
	var filter service.SessionFilter
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return filter, errors.New("invalid query encoding")
	}
	for key, values := range query {
		switch key {
		case "user_id", "place_id", "tariff_id", "reservation_id", "status", "limit", "offset":
		default:
			return filter, errors.New("unknown session query parameter")
		}
		if len(values) != 1 {
			return filter, errors.New("provide each session filter once")
		}
	}
	filter.Limit, err = paginationValue(r, "limit", 50, 1, 100)
	if err != nil {
		return filter, err
	}
	filter.Offset, err = paginationValue(r, "offset", 0, 0, -1)
	if err != nil {
		return filter, err
	}
	for _, field := range []struct {
		name string
		id   **int64
	}{
		{"user_id", &filter.UserID}, {"place_id", &filter.PlaceID},
		{"tariff_id", &filter.TariffID}, {"reservation_id", &filter.ReservationID},
	} {
		if values, present := query[field.name]; present {
			id, err := strconv.ParseInt(values[0], 10, 64)
			if err != nil || id <= 0 {
				return filter, fmt.Errorf("%s must be a positive integer", field.name)
			}
			*field.id = &id
		}
	}
	if values, present := query["status"]; present {
		switch values[0] {
		case "active", "completed", "cancelled":
			filter.Status = &values[0]
		default:
			return filter, errors.New("invalid session status filter")
		}
	}
	return filter, nil
}

func decodeSessionAction(w http.ResponseWriter, r *http.Request) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return errors.New("invalid or oversized session action body")
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	var fields map[string]json.RawMessage
	if trimmed[0] != '{' || json.Unmarshal(trimmed, &fields) != nil || len(fields) != 0 {
		return errors.New("session action accepts an empty body or an empty JSON object")
	}
	return nil
}

func writeSessionServiceError(w http.ResponseWriter, err error) {
	if writeTransactionRetryableError(w, err) {
		return
	}
	for _, public := range []struct {
		err    error
		status int
	}{
		{service.ErrInvalidUserID, http.StatusBadRequest},
		{service.ErrInvalidSessionInput, http.StatusBadRequest},
		{service.ErrInvalidSessionID, http.StatusBadRequest},
		{service.ErrInvalidReservationID, http.StatusBadRequest},
		{service.ErrInvalidSessionFilter, http.StatusBadRequest},
		{service.ErrInvalidPagination, http.StatusBadRequest},
		{service.ErrUserNotFound, http.StatusNotFound},
		{service.ErrTariffNotFound, http.StatusNotFound},
		{service.ErrSessionNotFound, http.StatusNotFound},
		{service.ErrReservationNotFound, http.StatusNotFound},
		{service.ErrAlreadyActiveSession, http.StatusConflict},
		{service.ErrPlaceUnavailable, http.StatusConflict},
		{service.ErrSessionPaymentConflict, http.StatusConflict},
		{service.ErrSessionNotActive, http.StatusConflict},
		{service.ErrSessionConflict, http.StatusConflict},
		{service.ErrReservationNotApplicable, http.StatusConflict},
		{service.ErrDurationMismatch, http.StatusUnprocessableEntity},
		{service.ErrDiscountNotApplicable, http.StatusUnprocessableEntity},
		{service.ErrInvalidPaymentMethod, http.StatusUnprocessableEntity},
		{service.ErrPlaceNotFound, http.StatusUnprocessableEntity},
		{service.ErrUserBlocked, http.StatusUnprocessableEntity},
		{service.ErrTariffNotApplicable, http.StatusUnprocessableEntity},
		{service.ErrInvalidSessionPrice, http.StatusUnprocessableEntity},
		{service.ErrInsufficientBalance, http.StatusUnprocessableEntity},
	} {
		if errors.Is(err, public.err) {
			// A wrapped database error may contain private details. Return
			// the known domain error without its wrapping context.
			writeUserJSONError(w, public.status, public.err.Error())
			return
		}
	}
	log.Printf("session operation failed: %v", err)
	writeUserJSONError(w, http.StatusInternalServerError, "internal server error")
}

// Both reservation and session handlers distinguish exhausted transaction
// retries from a permanent business conflict. Never expose PostgreSQL details.
func writeTransactionRetryableError(w http.ResponseWriter, err error) bool {
	if !errors.Is(err, service.ErrTransactionRetryable) {
		return false
	}
	w.Header().Set("Retry-After", "1")
	writeUserJSONError(w, http.StatusServiceUnavailable, service.ErrTransactionRetryable.Error())
	return true
}

package booking

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"myproject/internal/api/httpx"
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
type SessionResponse struct {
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

func publicSession(session *model.Session) SessionResponse {
	response := SessionResponse{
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

func (h sessionHandlers) start(w http.ResponseWriter, r *http.Request) {
	var req startSessionReq
	if err := httpx.Decode(w, r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	var session *model.Session
	var err error
	if req.ReservationID != nil {
		if *req.ReservationID <= 0 {
			httpx.Error(w, http.StatusBadRequest, "reservation_id must be a positive integer")
			return
		}
		session, err = h.container.Sessions.StartSessionWithReservation(r.Context(), h.container.DB,
			req.UserID, req.PlaceID, req.TariffID, req.DurationMinutes, req.DiscountCode, req.PaymentMethod, *req.ReservationID)
	} else {
		session, err = h.container.Sessions.StartSession(r.Context(), h.container.DB,
			req.UserID, req.PlaceID, req.TariffID, req.DurationMinutes, req.DiscountCode, req.PaymentMethod)
	}
	if err != nil {
		sessionErrors.Write(w, err)
		return
	}
	w.Header().Set("Location", fmt.Sprintf("/api/sessions/%d", session.SessionID))
	// Keep B04/A05 clients compatible with the existing success contract.
	httpx.JSON(w, http.StatusOK, map[string]int64{"session_id": session.SessionID})
}

func (h sessionHandlers) get(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.ID(w, r, "session")
	if !ok {
		return
	}
	session, err := h.container.Sessions.GetSession(r.Context(), h.container.DB, id)
	if err != nil {
		sessionErrors.Write(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, publicSession(session))
}

func (h sessionHandlers) list(w http.ResponseWriter, r *http.Request) {
	filter, err := sessionFilterFromRequest(r)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	sessions, err := h.container.Sessions.ListSessions(r.Context(), h.container.DB, filter)
	if err != nil {
		sessionErrors.Write(w, err)
		return
	}
	response := make([]SessionResponse, 0, len(sessions))
	for i := range sessions {
		response = append(response, publicSession(&sessions[i]))
	}
	httpx.JSON(w, http.StatusOK, response)
}

func (h sessionHandlers) complete(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.ID(w, r, "session")
	if !ok {
		return
	}
	if err := decodeAction(w, r, "session"); err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := h.container.Sessions.CompleteSession(r.Context(), h.container.DB, id); err != nil {
		sessionErrors.Write(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]string{"status": "completed"})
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
	filter.Limit, filter.Offset, err = httpx.Pagination(r)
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

var sessionErrors = httpx.ErrorStatuses{
	{service.ErrTransactionRetryable, http.StatusServiceUnavailable},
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
}

func decodeAction(w http.ResponseWriter, r *http.Request, resource string) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return errors.New("invalid or oversized " + resource + " action body")
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	var fields map[string]json.RawMessage
	if trimmed[0] != '{' || json.Unmarshal(trimmed, &fields) != nil || len(fields) != 0 {
		return errors.New(resource + " action accepts an empty body or an empty JSON object")
	}
	return nil
}

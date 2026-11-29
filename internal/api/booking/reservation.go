package booking

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"myproject/internal/api/httpx"
	"myproject/internal/di"
	"myproject/internal/model"
	"myproject/internal/service"
)

type createReservationReq struct {
	UserID   *int64     `json:"user_id"`
	PlaceID  *int64     `json:"place_id"`
	StartsAt *time.Time `json:"starts_at"`
	EndsAt   *time.Time `json:"ends_at"`
	Note     *string    `json:"note"`
}

type updateReservationReq struct {
	PlaceID  *int64          `json:"place_id"`
	StartsAt *time.Time      `json:"starts_at"`
	EndsAt   *time.Time      `json:"ends_at"`
	Note     json.RawMessage `json:"note"`
	Status   *string         `json:"status"`
}

type ReservationResponse struct {
	ReservationID int64      `json:"reservation_id"`
	UserID        int64      `json:"user_id"`
	PlaceID       int64      `json:"place_id"`
	StartsAt      time.Time  `json:"starts_at"`
	EndsAt        time.Time  `json:"ends_at"`
	Status        string     `json:"status"`
	Note          *string    `json:"note"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     *time.Time `json:"updated_at"`
}

func publicReservation(reservation *model.Reservation) ReservationResponse {
	response := ReservationResponse{
		ReservationID: reservation.ReservationID, UserID: reservation.UserID,
		PlaceID: reservation.PlaceID, StartsAt: reservation.StartsAt,
		EndsAt: reservation.EndsAt, Status: reservation.Status, CreatedAt: reservation.CreatedAt,
	}
	if reservation.Note.Valid {
		response.Note = &reservation.Note.String
	}
	if reservation.UpdatedAt.Valid {
		response.UpdatedAt = &reservation.UpdatedAt.Time
	}
	return response
}

type reservationHandlers struct{ container *di.Container }

func (h reservationHandlers) create(w http.ResponseWriter, r *http.Request) {
	var req createReservationReq
	if err := decodeReservationJSON(w, r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.UserID == nil || req.PlaceID == nil || req.StartsAt == nil || req.EndsAt == nil {
		httpx.Error(w, http.StatusBadRequest, "user_id, place_id, starts_at and ends_at are required")
		return
	}
	reservation, err := h.container.Reservations.CreateReservation(r.Context(), h.container.DB, service.CreateReservationInput{
		UserID: *req.UserID, PlaceID: *req.PlaceID, StartsAt: *req.StartsAt, EndsAt: *req.EndsAt, Note: req.Note,
	})
	if err != nil {
		reservationErrors.Write(w, err)
		return
	}
	w.Header().Set("Location", fmt.Sprintf("/api/reservations/%d", reservation.ReservationID))
	httpx.JSON(w, http.StatusCreated, publicReservation(reservation))
}

func (h reservationHandlers) get(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.ID(w, r, "reservation")
	if !ok {
		return
	}
	reservation, err := h.container.Reservations.GetReservation(r.Context(), h.container.DB, id)
	if err != nil {
		reservationErrors.Write(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, publicReservation(reservation))
}

func (h reservationHandlers) list(w http.ResponseWriter, r *http.Request) {
	filter, err := reservationFilterFromRequest(r)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	reservations, err := h.container.Reservations.ListReservations(r.Context(), h.container.DB, filter)
	if err != nil {
		reservationErrors.Write(w, err)
		return
	}
	response := make([]ReservationResponse, 0, len(reservations))
	for i := range reservations {
		response = append(response, publicReservation(&reservations[i]))
	}
	httpx.JSON(w, http.StatusOK, response)
}

func (h reservationHandlers) update(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.ID(w, r, "reservation")
	if !ok {
		return
	}
	var req updateReservationReq
	if err := decodeReservationJSON(w, r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	input := service.UpdateReservationInput{
		PlaceID: req.PlaceID, StartsAt: req.StartsAt, EndsAt: req.EndsAt,
		Status: req.Status, NoteSet: len(req.Note) != 0,
	}
	if input.NoteSet {
		if err := json.Unmarshal(req.Note, &input.Note); err != nil {
			httpx.Error(w, http.StatusBadRequest, "note must be a string or null")
			return
		}
	}
	if input.PlaceID == nil && input.StartsAt == nil && input.EndsAt == nil && !input.NoteSet && input.Status == nil {
		httpx.Error(w, http.StatusBadRequest, "provide at least one reservation field")
		return
	}
	reservation, err := h.container.Reservations.UpdateReservation(r.Context(), h.container.DB, id, input)
	if err != nil {
		reservationErrors.Write(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, publicReservation(reservation))
}

func (h reservationHandlers) confirm(w http.ResponseWriter, r *http.Request) {
	h.changeStatus(w, r, true)
}

func (h reservationHandlers) cancel(w http.ResponseWriter, r *http.Request) {
	h.changeStatus(w, r, false)
}

func (h reservationHandlers) changeStatus(w http.ResponseWriter, r *http.Request, confirm bool) {
	id, ok := httpx.ID(w, r, "reservation")
	if !ok {
		return
	}
	if err := decodeAction(w, r, "reservation"); err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	var reservation *model.Reservation
	var err error
	if confirm {
		reservation, err = h.container.Reservations.ConfirmReservation(r.Context(), h.container.DB, id)
	} else {
		reservation, err = h.container.Reservations.CancelReservation(r.Context(), h.container.DB, id)
	}
	if err != nil {
		reservationErrors.Write(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, publicReservation(reservation))
}

func reservationFilterFromRequest(r *http.Request) (service.ReservationFilter, error) {
	var filter service.ReservationFilter
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return filter, errors.New("invalid query encoding")
	}
	for key, values := range query {
		switch key {
		case "user_id", "place_id", "status", "limit", "offset":
		default:
			return filter, errors.New("unknown reservation query parameter")
		}
		if len(values) != 1 {
			return filter, errors.New("provide each reservation filter once")
		}
	}
	filter.Limit, filter.Offset, err = httpx.Pagination(r)
	if err != nil {
		return filter, err
	}
	for _, key := range []string{"user_id", "place_id"} {
		if values, present := query[key]; present {
			id, err := strconv.ParseInt(values[0], 10, 64)
			if err != nil || id <= 0 {
				return filter, fmt.Errorf("%s must be a positive integer", key)
			}
			if key == "user_id" {
				filter.UserID = &id
			} else {
				filter.PlaceID = &id
			}
		}
	}
	if values, present := query["status"]; present {
		switch values[0] {
		case "pending", "confirmed", "cancelled", "completed", "no_show":
			filter.Status = &values[0]
		default:
			return filter, errors.New("invalid reservation status filter")
		}
	}
	return filter, nil
}

var reservationErrors = httpx.ErrorStatuses{
	{service.ErrTransactionRetryable, http.StatusServiceUnavailable},
	{service.ErrInvalidReservationID, http.StatusBadRequest},
	{service.ErrInvalidReservationFilter, http.StatusBadRequest},
	{service.ErrInvalidPagination, http.StatusBadRequest},
	{service.ErrInvalidReservationData, http.StatusUnprocessableEntity},
	{service.ErrInvalidReservationInterval, http.StatusUnprocessableEntity},
	{service.ErrReservationUserInactive, http.StatusUnprocessableEntity},
	{service.ErrReservationNotFound, http.StatusNotFound},
	{service.ErrUserNotFound, http.StatusNotFound},
	{service.ErrPlaceNotFound, http.StatusNotFound},
	{service.ErrZoneNotFound, http.StatusNotFound},
	{service.ErrReservationConflict, http.StatusConflict},
	{service.ErrReservationStateConflict, http.StatusConflict},
	{service.ErrReservationUnavailable, http.StatusConflict},
}

func decodeReservationJSON(w http.ResponseWriter, r *http.Request, target any) error {
	return httpx.DecodeObject(w, r, target, "reservation", "invalid reservation field type or unknown field", func(name string, value json.RawMessage) error {
		switch name {
		case "user_id", "place_id", "starts_at", "ends_at", "status":
			if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
				return errors.New("only note may be null")
			}
		case "note":
		default:
			return errors.New("unknown reservation field")
		}
		if (name == "starts_at" || name == "ends_at") && !httpx.ValidTimestamp(value) {
			return errors.New("reservation timestamps must use RFC3339 with a valid time zone")
		}
		return nil
	})
}

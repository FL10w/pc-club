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

type reservationResponse struct {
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

func publicReservation(reservation *model.Reservation) reservationResponse {
	response := reservationResponse{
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

func registerReservationRoutes(mux *http.ServeMux, container *di.Container) {
	h := reservationHandlers{container: container}
	mux.HandleFunc("POST /api/reservations", h.create)
	mux.HandleFunc("GET /api/reservations", h.list)
	mux.HandleFunc("GET /api/reservations/{id}", h.get)
	mux.HandleFunc("PATCH /api/reservations/{id}", h.update)
	mux.HandleFunc("POST /api/reservations/{id}/confirm", h.confirm)
	mux.HandleFunc("POST /api/reservations/{id}/cancel", h.cancel)
	mux.HandleFunc("/api/reservations", userMethodNotAllowed("GET, HEAD, POST"))
	mux.HandleFunc("/api/reservations/{id}", userMethodNotAllowed("GET, HEAD, PATCH"))
	mux.HandleFunc("/api/reservations/{id}/confirm", userMethodNotAllowed("POST"))
	mux.HandleFunc("/api/reservations/{id}/cancel", userMethodNotAllowed("POST"))
}

func (h reservationHandlers) create(w http.ResponseWriter, r *http.Request) {
	var req createReservationReq
	if err := decodeReservationJSON(w, r, &req); err != nil {
		writeUserJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.UserID == nil || req.PlaceID == nil || req.StartsAt == nil || req.EndsAt == nil {
		writeUserJSONError(w, http.StatusBadRequest, "user_id, place_id, starts_at and ends_at are required")
		return
	}
	reservation, err := h.container.ReservationUseCase.CreateReservation(r.Context(), h.container.DB, service.CreateReservationInput{
		UserID: *req.UserID, PlaceID: *req.PlaceID, StartsAt: *req.StartsAt, EndsAt: *req.EndsAt, Note: req.Note,
	})
	if err != nil {
		writeReservationServiceError(w, err)
		return
	}
	w.Header().Set("Location", fmt.Sprintf("/api/reservations/%d", reservation.ReservationID))
	writeUserJSON(w, http.StatusCreated, publicReservation(reservation))
}

func (h reservationHandlers) get(w http.ResponseWriter, r *http.Request) {
	id, ok := reservationIDFromRequest(w, r)
	if !ok {
		return
	}
	reservation, err := h.container.ReservationUseCase.GetReservation(r.Context(), h.container.DB, id)
	if err != nil {
		writeReservationServiceError(w, err)
		return
	}
	writeUserJSON(w, http.StatusOK, publicReservation(reservation))
}

func (h reservationHandlers) list(w http.ResponseWriter, r *http.Request) {
	filter, err := reservationFilterFromRequest(r)
	if err != nil {
		writeUserJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	reservations, err := h.container.ReservationUseCase.ListReservations(r.Context(), h.container.DB, filter)
	if err != nil {
		writeReservationServiceError(w, err)
		return
	}
	response := make([]reservationResponse, 0, len(reservations))
	for i := range reservations {
		response = append(response, publicReservation(&reservations[i]))
	}
	writeUserJSON(w, http.StatusOK, response)
}

func (h reservationHandlers) update(w http.ResponseWriter, r *http.Request) {
	id, ok := reservationIDFromRequest(w, r)
	if !ok {
		return
	}
	var req updateReservationReq
	if err := decodeReservationJSON(w, r, &req); err != nil {
		writeUserJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	input := service.UpdateReservationInput{
		PlaceID: req.PlaceID, StartsAt: req.StartsAt, EndsAt: req.EndsAt,
		Status: req.Status, NoteSet: len(req.Note) != 0,
	}
	if input.NoteSet {
		if err := json.Unmarshal(req.Note, &input.Note); err != nil {
			writeUserJSONError(w, http.StatusBadRequest, "note must be a string or null")
			return
		}
	}
	if input.PlaceID == nil && input.StartsAt == nil && input.EndsAt == nil && !input.NoteSet && input.Status == nil {
		writeUserJSONError(w, http.StatusBadRequest, "provide at least one reservation field")
		return
	}
	reservation, err := h.container.ReservationUseCase.UpdateReservation(r.Context(), h.container.DB, id, input)
	if err != nil {
		writeReservationServiceError(w, err)
		return
	}
	writeUserJSON(w, http.StatusOK, publicReservation(reservation))
}

func (h reservationHandlers) confirm(w http.ResponseWriter, r *http.Request) {
	h.changeStatus(w, r, true)
}

func (h reservationHandlers) cancel(w http.ResponseWriter, r *http.Request) {
	h.changeStatus(w, r, false)
}

func (h reservationHandlers) changeStatus(w http.ResponseWriter, r *http.Request, confirm bool) {
	id, ok := reservationIDFromRequest(w, r)
	if !ok {
		return
	}
	if err := decodeReservationAction(w, r); err != nil {
		writeUserJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	var reservation *model.Reservation
	var err error
	if confirm {
		reservation, err = h.container.ReservationUseCase.ConfirmReservation(r.Context(), h.container.DB, id)
	} else {
		reservation, err = h.container.ReservationUseCase.CancelReservation(r.Context(), h.container.DB, id)
	}
	if err != nil {
		writeReservationServiceError(w, err)
		return
	}
	writeUserJSON(w, http.StatusOK, publicReservation(reservation))
}

func reservationIDFromRequest(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeUserJSONError(w, http.StatusBadRequest, "reservation id must be a positive integer")
		return 0, false
	}
	return id, true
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
	filter.Limit, err = paginationValue(r, "limit", 50, 1, 100)
	if err != nil {
		return filter, err
	}
	filter.Offset, err = paginationValue(r, "offset", 0, 0, -1)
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

// The only nullable reservation field is note. Validate timestamps before
// time.UnmarshalJSON's permissive fallback can normalize an invalid offset.
func decodeReservationJSON(w http.ResponseWriter, r *http.Request, target any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	var raw json.RawMessage
	if err := decoder.Decode(&raw); err != nil {
		return errors.New("invalid or oversized reservation JSON body")
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return errors.New("JSON body must be an object")
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("provide exactly one JSON object")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return errors.New("invalid reservation JSON object")
	}
	for name, value := range fields {
		switch name {
		case "user_id", "place_id", "starts_at", "ends_at", "status":
			if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
				return errors.New("only note may be null")
			}
		case "note":
		default:
			return errors.New("unknown reservation field")
		}
		if (name == "starts_at" || name == "ends_at") && !validDiscountTimestamp(value) {
			return errors.New("reservation timestamps must use RFC3339 with a valid time zone")
		}
	}
	decoder = json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return errors.New("invalid reservation field type or unknown field")
	}
	return nil
}

func decodeReservationAction(w http.ResponseWriter, r *http.Request) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return errors.New("invalid or oversized reservation action body")
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	var fields map[string]json.RawMessage
	if trimmed[0] != '{' || json.Unmarshal(trimmed, &fields) != nil || len(fields) != 0 {
		return errors.New("reservation action accepts an empty body or an empty JSON object")
	}
	return nil
}

func writeReservationServiceError(w http.ResponseWriter, err error) {
	if writeTransactionRetryableError(w, err) {
		return
	}
	switch {
	case errors.Is(err, service.ErrInvalidReservationID):
		writeUserJSONError(w, http.StatusBadRequest, service.ErrInvalidReservationID.Error())
	case errors.Is(err, service.ErrInvalidReservationFilter):
		writeUserJSONError(w, http.StatusBadRequest, service.ErrInvalidReservationFilter.Error())
	case errors.Is(err, service.ErrInvalidPagination):
		writeUserJSONError(w, http.StatusBadRequest, service.ErrInvalidPagination.Error())
	case errors.Is(err, service.ErrInvalidReservationData):
		writeUserJSONError(w, http.StatusUnprocessableEntity, service.ErrInvalidReservationData.Error())
	case errors.Is(err, service.ErrInvalidReservationInterval):
		writeUserJSONError(w, http.StatusUnprocessableEntity, service.ErrInvalidReservationInterval.Error())
	case errors.Is(err, service.ErrReservationUserInactive):
		writeUserJSONError(w, http.StatusUnprocessableEntity, service.ErrReservationUserInactive.Error())
	case errors.Is(err, service.ErrReservationNotFound):
		writeUserJSONError(w, http.StatusNotFound, service.ErrReservationNotFound.Error())
	case errors.Is(err, service.ErrUserNotFound):
		writeUserJSONError(w, http.StatusNotFound, service.ErrUserNotFound.Error())
	case errors.Is(err, service.ErrPlaceNotFound):
		writeUserJSONError(w, http.StatusNotFound, service.ErrPlaceNotFound.Error())
	case errors.Is(err, service.ErrZoneNotFound):
		writeUserJSONError(w, http.StatusNotFound, service.ErrZoneNotFound.Error())
	case errors.Is(err, service.ErrReservationConflict):
		writeUserJSONError(w, http.StatusConflict, service.ErrReservationConflict.Error())
	case errors.Is(err, service.ErrReservationStateConflict):
		writeUserJSONError(w, http.StatusConflict, service.ErrReservationStateConflict.Error())
	case errors.Is(err, service.ErrReservationUnavailable):
		writeUserJSONError(w, http.StatusConflict, service.ErrReservationUnavailable.Error())
	default:
		log.Printf("reservation operation failed: %v", err)
		writeUserJSONError(w, http.StatusInternalServerError, "internal server error")
	}
}

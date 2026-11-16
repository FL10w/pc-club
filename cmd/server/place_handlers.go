package main

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"time"

	"myproject/internal/di"
	"myproject/internal/model"
	"myproject/internal/service"
)

type createPlaceReq struct {
	ZoneID      *int64  `json:"zone_id"`
	PlaceNumber *int    `json:"place_number"`
	Status      *string `json:"status"`
}

type updatePlaceReq struct {
	ZoneID      *int64  `json:"zone_id"`
	PlaceNumber *int    `json:"place_number"`
	Status      *string `json:"status"`
}

type placeResponse struct {
	PlaceID     int64      `json:"place_id"`
	ZoneID      int64      `json:"zone_id"`
	PlaceNumber int        `json:"place_number"`
	Status      string     `json:"status"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   *time.Time `json:"updated_at"`
}

func publicPlace(place *model.Place) placeResponse {
	response := placeResponse{
		PlaceID: place.PlaceID, ZoneID: place.ZoneID, PlaceNumber: place.PlaceNumber,
		Status: place.Status, CreatedAt: place.CreatedAt,
	}
	if place.UpdatedAt.Valid {
		response.UpdatedAt = &place.UpdatedAt.Time
	}
	return response
}

type placeHandlers struct{ container *di.Container }

func registerPlaceRoutes(mux *http.ServeMux, container *di.Container) {
	h := placeHandlers{container: container}
	mux.HandleFunc("POST /api/places", h.create)
	mux.HandleFunc("GET /api/places", h.list)
	mux.HandleFunc("GET /api/places/{id}", h.get)
	mux.HandleFunc("PATCH /api/places/{id}", h.update)
	mux.HandleFunc("DELETE /api/places/{id}", h.delete)
	mux.HandleFunc("/api/places", userMethodNotAllowed("GET, HEAD, POST"))
	mux.HandleFunc("/api/places/{id}", func(w http.ResponseWriter, r *http.Request) {
		allow := "DELETE, GET, HEAD, PATCH"
		if r.PathValue("id") == "available" {
			allow = "GET, HEAD"
		}
		userMethodNotAllowed(allow)(w, r)
	})
}

func (h placeHandlers) create(w http.ResponseWriter, r *http.Request) {
	var req createPlaceReq
	if err := decodeUserJSON(w, r, &req); err != nil {
		writeUserJSONError(w, http.StatusBadRequest, "invalid place JSON, unknown field, null or invalid field type")
		return
	}
	if req.ZoneID == nil || req.PlaceNumber == nil {
		writeUserJSONError(w, http.StatusBadRequest, "zone_id and place_number are required")
		return
	}
	place, err := h.container.PlaceUseCase.CreatePlace(r.Context(), h.container.DB, service.CreatePlaceInput{
		ZoneID: *req.ZoneID, PlaceNumber: *req.PlaceNumber, Status: req.Status,
	})
	if err != nil {
		writePlaceServiceError(w, err)
		return
	}
	w.Header().Set("Location", fmt.Sprintf("/api/places/%d", place.PlaceID))
	writeUserJSON(w, http.StatusCreated, publicPlace(place))
}

func (h placeHandlers) list(w http.ResponseWriter, r *http.Request) {
	filter, err := placeFilterFromRequest(r)
	if err != nil {
		writeUserJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	places, err := h.container.PlaceUseCase.ListPlaces(r.Context(), h.container.DB, filter)
	if err != nil {
		writePlaceServiceError(w, err)
		return
	}
	response := make([]placeResponse, 0, len(places))
	for i := range places {
		response = append(response, publicPlace(&places[i]))
	}
	writeUserJSON(w, http.StatusOK, response)
}

func (h placeHandlers) get(w http.ResponseWriter, r *http.Request) {
	id, ok := placeIDFromRequest(w, r)
	if !ok {
		return
	}
	place, err := h.container.PlaceUseCase.GetPlace(r.Context(), h.container.DB, id)
	if err != nil {
		writePlaceServiceError(w, err)
		return
	}
	writeUserJSON(w, http.StatusOK, publicPlace(place))
}

func (h placeHandlers) update(w http.ResponseWriter, r *http.Request) {
	id, ok := placeIDFromRequest(w, r)
	if !ok {
		return
	}
	var req updatePlaceReq
	if err := decodeUserJSON(w, r, &req); err != nil {
		writeUserJSONError(w, http.StatusBadRequest, "invalid place JSON, unknown field, null or invalid field type")
		return
	}
	if req.ZoneID == nil && req.PlaceNumber == nil && req.Status == nil {
		writeUserJSONError(w, http.StatusBadRequest, "provide at least one place field")
		return
	}
	place, err := h.container.PlaceUseCase.UpdatePlace(r.Context(), h.container.DB, id, service.UpdatePlaceInput{
		ZoneID: req.ZoneID, PlaceNumber: req.PlaceNumber, Status: req.Status,
	})
	if err != nil {
		writePlaceServiceError(w, err)
		return
	}
	writeUserJSON(w, http.StatusOK, publicPlace(place))
}

func (h placeHandlers) delete(w http.ResponseWriter, r *http.Request) {
	id, ok := placeIDFromRequest(w, r)
	if !ok {
		return
	}
	if err := h.container.PlaceUseCase.DeletePlace(r.Context(), h.container.DB, id); err != nil {
		writePlaceServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func placeIDFromRequest(w http.ResponseWriter, r *http.Request) (int64, bool) {
	// The static A06 search path is GET/HEAD-only. Other methods can reach
	// these wildcard CRUD routes, but must not be interpreted as a numeric ID.
	if r.PathValue("id") == "available" {
		userMethodNotAllowed("GET, HEAD")(w, r)
		return 0, false
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeUserJSONError(w, http.StatusBadRequest, "place id must be a positive integer")
		return 0, false
	}
	return id, true
}

func placeFilterFromRequest(r *http.Request) (service.PlaceFilter, error) {
	var filter service.PlaceFilter
	var err error
	filter.Limit, err = paginationValue(r, "limit", 50, 1, 100)
	if err != nil {
		return filter, err
	}
	filter.Offset, err = paginationValue(r, "offset", 0, 0, -1)
	if err != nil {
		return filter, err
	}
	query := r.URL.Query()
	if values, present := query["zone_id"]; present {
		if len(values) != 1 {
			return filter, errors.New("provide zone_id once")
		}
		id, err := strconv.ParseInt(values[0], 10, 64)
		if err != nil || id <= 0 {
			return filter, errors.New("zone_id must be a positive integer")
		}
		filter.ZoneID = &id
	}
	if values, present := query["status"]; present {
		if len(values) != 1 {
			return filter, errors.New("provide status once")
		}
		switch values[0] {
		case "active", "maintenance", "retired":
			filter.Status = &values[0]
		default:
			return filter, errors.New("status must be active, maintenance or retired")
		}
	}
	return filter, nil
}

func writePlaceServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrInvalidPlaceID):
		writeUserJSONError(w, http.StatusBadRequest, service.ErrInvalidPlaceID.Error())
	case errors.Is(err, service.ErrInvalidPagination):
		writeUserJSONError(w, http.StatusBadRequest, service.ErrInvalidPagination.Error())
	case errors.Is(err, service.ErrInvalidPlaceFilter):
		writeUserJSONError(w, http.StatusBadRequest, service.ErrInvalidPlaceFilter.Error())
	case errors.Is(err, service.ErrInvalidPlaceData):
		writeUserJSONError(w, http.StatusUnprocessableEntity, service.ErrInvalidPlaceData.Error())
	case errors.Is(err, service.ErrPlaceNotFound):
		writeUserJSONError(w, http.StatusNotFound, service.ErrPlaceNotFound.Error())
	case errors.Is(err, service.ErrZoneNotFound):
		writeUserJSONError(w, http.StatusNotFound, service.ErrZoneNotFound.Error())
	case errors.Is(err, service.ErrPlaceNumberTaken):
		writeUserJSONError(w, http.StatusConflict, service.ErrPlaceNumberTaken.Error())
	case errors.Is(err, service.ErrPlaceHasRelations):
		writeUserJSONError(w, http.StatusConflict, service.ErrPlaceHasRelations.Error())
	case errors.Is(err, service.ErrPlaceStateConflict):
		writeUserJSONError(w, http.StatusConflict, service.ErrPlaceStateConflict.Error())
	case errors.Is(err, service.ErrPlaceHistoryConflict):
		writeUserJSONError(w, http.StatusConflict, service.ErrPlaceHistoryConflict.Error())
	default:
		log.Printf("place operation failed: %v", err)
		writeUserJSONError(w, http.StatusInternalServerError, "internal server error")
	}
}

package club

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"myproject/internal/api/httpx"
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

type PlaceResponse struct {
	PlaceID     int64      `json:"place_id"`
	ZoneID      int64      `json:"zone_id"`
	PlaceNumber int        `json:"place_number"`
	Status      string     `json:"status"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   *time.Time `json:"updated_at"`
}

func publicPlace(place *model.Place) PlaceResponse {
	response := PlaceResponse{
		PlaceID: place.PlaceID, ZoneID: place.ZoneID, PlaceNumber: place.PlaceNumber,
		Status: place.Status, CreatedAt: place.CreatedAt,
	}
	if place.UpdatedAt.Valid {
		response.UpdatedAt = &place.UpdatedAt.Time
	}
	return response
}

type placeHandlers struct{ container *di.Container }

func (h placeHandlers) create(w http.ResponseWriter, r *http.Request) {
	var req createPlaceReq
	if err := httpx.Decode(w, r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, "invalid place JSON, unknown field, null or invalid field type")
		return
	}
	if req.ZoneID == nil || req.PlaceNumber == nil {
		httpx.Error(w, http.StatusBadRequest, "zone_id and place_number are required")
		return
	}
	place, err := h.container.Places.CreatePlace(r.Context(), h.container.DB, service.CreatePlaceInput{
		ZoneID: *req.ZoneID, PlaceNumber: *req.PlaceNumber, Status: req.Status,
	})
	if err != nil {
		placeErrors.Write(w, err)
		return
	}
	w.Header().Set("Location", fmt.Sprintf("/api/places/%d", place.PlaceID))
	httpx.JSON(w, http.StatusCreated, publicPlace(place))
}

func (h placeHandlers) list(w http.ResponseWriter, r *http.Request) {
	filter, err := placeFilterFromRequest(r)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	places, err := h.container.Places.ListPlaces(r.Context(), h.container.DB, filter)
	if err != nil {
		placeErrors.Write(w, err)
		return
	}
	response := make([]PlaceResponse, 0, len(places))
	for i := range places {
		response = append(response, publicPlace(&places[i]))
	}
	httpx.JSON(w, http.StatusOK, response)
}

func (h placeHandlers) get(w http.ResponseWriter, r *http.Request) {
	id, ok := placeIDFromRequest(w, r)
	if !ok {
		return
	}
	place, err := h.container.Places.GetPlace(r.Context(), h.container.DB, id)
	if err != nil {
		placeErrors.Write(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, publicPlace(place))
}

func (h placeHandlers) update(w http.ResponseWriter, r *http.Request) {
	id, ok := placeIDFromRequest(w, r)
	if !ok {
		return
	}
	var req updatePlaceReq
	if err := httpx.Decode(w, r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, "invalid place JSON, unknown field, null or invalid field type")
		return
	}
	if req.ZoneID == nil && req.PlaceNumber == nil && req.Status == nil {
		httpx.Error(w, http.StatusBadRequest, "provide at least one place field")
		return
	}
	place, err := h.container.Places.UpdatePlace(r.Context(), h.container.DB, id, service.UpdatePlaceInput{
		ZoneID: req.ZoneID, PlaceNumber: req.PlaceNumber, Status: req.Status,
	})
	if err != nil {
		placeErrors.Write(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, publicPlace(place))
}

func (h placeHandlers) delete(w http.ResponseWriter, r *http.Request) {
	id, ok := placeIDFromRequest(w, r)
	if !ok {
		return
	}
	if err := h.container.Places.DeletePlace(r.Context(), h.container.DB, id); err != nil {
		placeErrors.Write(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func placeFilterFromRequest(r *http.Request) (model.PlaceFilter, error) {
	var filter model.PlaceFilter
	query := r.URL.Query()
	var err error
	filter.Limit, filter.Offset, err = httpx.Pagination(query)
	if err != nil {
		return filter, err
	}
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

var placeErrors = httpx.ErrorStatuses{
	{service.ErrInvalidPlaceID, http.StatusBadRequest},
	{service.ErrInvalidPagination, http.StatusBadRequest},
	{service.ErrInvalidPlaceFilter, http.StatusBadRequest},
	{service.ErrInvalidPlaceData, http.StatusUnprocessableEntity},
	{service.ErrPlaceNotFound, http.StatusNotFound},
	{service.ErrZoneNotFound, http.StatusNotFound},
	{service.ErrPlaceNumberTaken, http.StatusConflict},
	{service.ErrPlaceHasRelations, http.StatusConflict},
	{service.ErrPlaceStateConflict, http.StatusConflict},
	{service.ErrPlaceHistoryConflict, http.StatusConflict},
}

func placeIDFromRequest(w http.ResponseWriter, r *http.Request) (int64, bool) {
	// The static A06 search path is GET/HEAD-only. Other methods can reach
	// these wildcard CRUD routes, but must not be interpreted as a numeric ID.
	if r.PathValue("id") == "available" {
		httpx.MethodNotAllowed("GET, HEAD")(w, r)
		return 0, false
	}
	return httpx.ID(w, r, "place")
}

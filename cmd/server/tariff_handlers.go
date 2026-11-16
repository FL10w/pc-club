package main

import (
	"bytes"
	"encoding/json"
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

type createTariffReq struct {
	ZoneID          *int64          `json:"zone_id"`
	Name            *string         `json:"name"`
	DurationMinutes *int            `json:"duration_minutes"`
	Price           json.RawMessage `json:"price"`
	IsActive        *bool           `json:"is_active"`
}

type updateTariffReq struct {
	ZoneID          *int64          `json:"zone_id"`
	Name            *string         `json:"name"`
	DurationMinutes *int            `json:"duration_minutes"`
	Price           json.RawMessage `json:"price"`
	IsActive        *bool           `json:"is_active"`
}

type tariffResponse struct {
	TariffID        int64      `json:"tariff_id"`
	ZoneID          int64      `json:"zone_id"`
	Name            string     `json:"name"`
	DurationMinutes int        `json:"duration_minutes"`
	Price           float64    `json:"price"`
	IsActive        bool       `json:"is_active"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       *time.Time `json:"updated_at"`
}

func publicTariff(tariff *model.Tariff) tariffResponse {
	response := tariffResponse{TariffID: tariff.TariffID, ZoneID: tariff.ZoneID, Name: tariff.Name,
		DurationMinutes: tariff.DurationMinutes, Price: tariff.Price, IsActive: tariff.IsActive, CreatedAt: tariff.CreatedAt}
	if tariff.UpdatedAt.Valid {
		response.UpdatedAt = &tariff.UpdatedAt.Time
	}
	return response
}

type tariffHandlers struct{ container *di.Container }

func registerTariffRoutes(mux *http.ServeMux, container *di.Container) {
	h := tariffHandlers{container: container}
	mux.HandleFunc("POST /api/tariffs", h.create)
	mux.HandleFunc("GET /api/tariffs", h.list)
	mux.HandleFunc("GET /api/tariffs/{id}", h.get)
	mux.HandleFunc("PATCH /api/tariffs/{id}", h.update)
	mux.HandleFunc("DELETE /api/tariffs/{id}", h.delete)
	mux.HandleFunc("/api/tariffs", userMethodNotAllowed("GET, HEAD, POST"))
	mux.HandleFunc("/api/tariffs/{id}", userMethodNotAllowed("DELETE, GET, HEAD, PATCH"))
}

func (h tariffHandlers) create(w http.ResponseWriter, r *http.Request) {
	var req createTariffReq
	if err := decodeUserJSON(w, r, &req); err != nil {
		writeUserJSONError(w, http.StatusBadRequest, "invalid tariff JSON, unknown field, null or invalid field type")
		return
	}
	if req.ZoneID == nil || req.Name == nil || req.DurationMinutes == nil || len(req.Price) == 0 {
		writeUserJSONError(w, http.StatusBadRequest, "zone_id, name, duration_minutes and price are required")
		return
	}
	price, err := pricingJSONNumber(req.Price)
	if err != nil {
		writeUserJSONError(w, http.StatusBadRequest, "price must be a JSON number")
		return
	}
	tariff, err := h.container.TariffUseCase.CreateTariff(r.Context(), h.container.DB, service.CreateTariffInput{
		ZoneID: *req.ZoneID, Name: *req.Name, DurationMinutes: *req.DurationMinutes, Price: price, IsActive: req.IsActive,
	})
	if err != nil {
		writeTariffServiceError(w, err)
		return
	}
	w.Header().Set("Location", fmt.Sprintf("/api/tariffs/%d", tariff.TariffID))
	writeUserJSON(w, http.StatusCreated, publicTariff(tariff))
}

func (h tariffHandlers) list(w http.ResponseWriter, r *http.Request) {
	filter, err := tariffFilterFromRequest(r)
	if err != nil {
		writeUserJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	tariffs, err := h.container.TariffUseCase.ListTariffs(r.Context(), h.container.DB, filter)
	if err != nil {
		writeTariffServiceError(w, err)
		return
	}
	response := make([]tariffResponse, 0, len(tariffs))
	for i := range tariffs {
		response = append(response, publicTariff(&tariffs[i]))
	}
	writeUserJSON(w, http.StatusOK, response)
}

func (h tariffHandlers) get(w http.ResponseWriter, r *http.Request) {
	id, ok := tariffIDFromRequest(w, r)
	if !ok {
		return
	}
	tariff, err := h.container.TariffUseCase.GetTariff(r.Context(), h.container.DB, id)
	if err != nil {
		writeTariffServiceError(w, err)
		return
	}
	writeUserJSON(w, http.StatusOK, publicTariff(tariff))
}

func (h tariffHandlers) update(w http.ResponseWriter, r *http.Request) {
	id, ok := tariffIDFromRequest(w, r)
	if !ok {
		return
	}
	var req updateTariffReq
	if err := decodeUserJSON(w, r, &req); err != nil {
		writeUserJSONError(w, http.StatusBadRequest, "invalid tariff JSON, unknown field, null or invalid field type")
		return
	}
	input := service.UpdateTariffInput{ZoneID: req.ZoneID, Name: req.Name, DurationMinutes: req.DurationMinutes, IsActive: req.IsActive}
	if len(req.Price) != 0 {
		price, err := pricingJSONNumber(req.Price)
		if err != nil {
			writeUserJSONError(w, http.StatusBadRequest, "price must be a JSON number")
			return
		}
		input.Price = &price
	}
	if input.ZoneID == nil && input.Name == nil && input.DurationMinutes == nil && input.Price == nil && input.IsActive == nil {
		writeUserJSONError(w, http.StatusBadRequest, "provide at least one tariff field")
		return
	}
	tariff, err := h.container.TariffUseCase.UpdateTariff(r.Context(), h.container.DB, id, input)
	if err != nil {
		writeTariffServiceError(w, err)
		return
	}
	writeUserJSON(w, http.StatusOK, publicTariff(tariff))
}

func (h tariffHandlers) delete(w http.ResponseWriter, r *http.Request) {
	id, ok := tariffIDFromRequest(w, r)
	if !ok {
		return
	}
	if err := h.container.TariffUseCase.DeleteTariff(r.Context(), h.container.DB, id); err != nil {
		writeTariffServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func tariffIDFromRequest(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeUserJSONError(w, http.StatusBadRequest, "tariff id must be a positive integer")
		return 0, false
	}
	return id, true
}

func tariffFilterFromRequest(r *http.Request) (service.TariffFilter, error) {
	var filter service.TariffFilter
	var err error
	filter.Limit, err = paginationValue(r, "limit", 50, 1, 100)
	if err != nil {
		return filter, err
	}
	filter.Offset, err = paginationValue(r, "offset", 0, 0, -1)
	if err != nil {
		return filter, err
	}
	filter.ZoneID, err = pricingZoneFilter(r)
	if err != nil {
		return filter, err
	}
	filter.IsActive, err = pricingActiveFilter(r)
	return filter, err
}

func pricingZoneFilter(r *http.Request) (*int64, error) {
	values, present := r.URL.Query()["zone_id"]
	if !present {
		return nil, nil
	}
	if len(values) != 1 {
		return nil, errors.New("provide zone_id once")
	}
	id, err := strconv.ParseInt(values[0], 10, 64)
	if err != nil || id <= 0 {
		return nil, errors.New("zone_id must be a positive integer")
	}
	return &id, nil
}

func pricingActiveFilter(r *http.Request) (*bool, error) {
	values, present := r.URL.Query()["is_active"]
	if !present {
		return nil, nil
	}
	if len(values) != 1 || (values[0] != "true" && values[0] != "false") {
		return nil, errors.New("provide is_active once as true or false")
	}
	active := values[0] == "true"
	return &active, nil
}

// Preserve the submitted decimal token. Parsing directly into float64 could
// erase excess precision before the service has a chance to reject it.
func pricingJSONNumber(raw json.RawMessage) (string, error) {
	value := bytes.TrimSpace(raw)
	if len(value) == 0 || (value[0] != '-' && (value[0] < '0' || value[0] > '9')) {
		return "", errors.New("expected a JSON number")
	}
	return string(value), nil
}

func writeTariffServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrInvalidTariffID):
		writeUserJSONError(w, http.StatusBadRequest, service.ErrInvalidTariffID.Error())
	case errors.Is(err, service.ErrInvalidPagination):
		writeUserJSONError(w, http.StatusBadRequest, service.ErrInvalidPagination.Error())
	case errors.Is(err, service.ErrInvalidTariffFilter):
		writeUserJSONError(w, http.StatusBadRequest, service.ErrInvalidTariffFilter.Error())
	case errors.Is(err, service.ErrInvalidTariffData):
		writeUserJSONError(w, http.StatusUnprocessableEntity, service.ErrInvalidTariffData.Error())
	case errors.Is(err, service.ErrTariffNotFound):
		writeUserJSONError(w, http.StatusNotFound, service.ErrTariffNotFound.Error())
	case errors.Is(err, service.ErrZoneNotFound):
		writeUserJSONError(w, http.StatusNotFound, service.ErrZoneNotFound.Error())
	case errors.Is(err, service.ErrTariffTaken):
		writeUserJSONError(w, http.StatusConflict, service.ErrTariffTaken.Error())
	case errors.Is(err, service.ErrTariffHasRelations):
		writeUserJSONError(w, http.StatusConflict, service.ErrTariffHasRelations.Error())
	case errors.Is(err, service.ErrTariffStateConflict):
		writeUserJSONError(w, http.StatusConflict, service.ErrTariffStateConflict.Error())
	default:
		log.Printf("tariff operation failed: %v", err)
		writeUserJSONError(w, http.StatusInternalServerError, "internal server error")
	}
}

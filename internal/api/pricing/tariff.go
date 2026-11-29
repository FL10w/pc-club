package pricing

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

type TariffResponse struct {
	TariffID        int64      `json:"tariff_id"`
	ZoneID          int64      `json:"zone_id"`
	Name            string     `json:"name"`
	DurationMinutes int        `json:"duration_minutes"`
	Price           float64    `json:"price"`
	IsActive        bool       `json:"is_active"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       *time.Time `json:"updated_at"`
}

func publicTariff(tariff *model.Tariff) TariffResponse {
	response := TariffResponse{TariffID: tariff.TariffID, ZoneID: tariff.ZoneID, Name: tariff.Name,
		DurationMinutes: tariff.DurationMinutes, Price: tariff.Price, IsActive: tariff.IsActive, CreatedAt: tariff.CreatedAt}
	if tariff.UpdatedAt.Valid {
		response.UpdatedAt = &tariff.UpdatedAt.Time
	}
	return response
}

type tariffHandlers struct{ container *di.Container }

func (h tariffHandlers) create(w http.ResponseWriter, r *http.Request) {
	var req createTariffReq
	if err := httpx.Decode(w, r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, "invalid tariff JSON, unknown field, null or invalid field type")
		return
	}
	if req.ZoneID == nil || req.Name == nil || req.DurationMinutes == nil || len(req.Price) == 0 {
		httpx.Error(w, http.StatusBadRequest, "zone_id, name, duration_minutes and price are required")
		return
	}
	price, err := pricingJSONNumber(req.Price)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, "price must be a JSON number")
		return
	}
	tariff, err := h.container.Tariffs.CreateTariff(r.Context(), h.container.DB, service.CreateTariffInput{
		ZoneID: *req.ZoneID, Name: *req.Name, DurationMinutes: *req.DurationMinutes, Price: price, IsActive: req.IsActive,
	})
	if err != nil {
		tariffErrors.Write(w, err)
		return
	}
	w.Header().Set("Location", fmt.Sprintf("/api/tariffs/%d", tariff.TariffID))
	httpx.JSON(w, http.StatusCreated, publicTariff(tariff))
}

func (h tariffHandlers) list(w http.ResponseWriter, r *http.Request) {
	filter, err := tariffFilter(r.URL.Query())
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	tariffs, err := h.container.Tariffs.ListTariffs(r.Context(), h.container.DB, filter)
	if err != nil {
		tariffErrors.Write(w, err)
		return
	}
	response := make([]TariffResponse, 0, len(tariffs))
	for i := range tariffs {
		response = append(response, publicTariff(&tariffs[i]))
	}
	httpx.JSON(w, http.StatusOK, response)
}

func (h tariffHandlers) get(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.ID(w, r, "tariff")
	if !ok {
		return
	}
	tariff, err := h.container.Tariffs.GetTariff(r.Context(), h.container.DB, id)
	if err != nil {
		tariffErrors.Write(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, publicTariff(tariff))
}

func (h tariffHandlers) update(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.ID(w, r, "tariff")
	if !ok {
		return
	}
	var req updateTariffReq
	if err := httpx.Decode(w, r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, "invalid tariff JSON, unknown field, null or invalid field type")
		return
	}
	input := service.UpdateTariffInput{ZoneID: req.ZoneID, Name: req.Name, DurationMinutes: req.DurationMinutes, IsActive: req.IsActive}
	if len(req.Price) != 0 {
		price, err := pricingJSONNumber(req.Price)
		if err != nil {
			httpx.Error(w, http.StatusBadRequest, "price must be a JSON number")
			return
		}
		input.Price = &price
	}
	if input.ZoneID == nil && input.Name == nil && input.DurationMinutes == nil && input.Price == nil && input.IsActive == nil {
		httpx.Error(w, http.StatusBadRequest, "provide at least one tariff field")
		return
	}
	tariff, err := h.container.Tariffs.UpdateTariff(r.Context(), h.container.DB, id, input)
	if err != nil {
		tariffErrors.Write(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, publicTariff(tariff))
}

func (h tariffHandlers) delete(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.ID(w, r, "tariff")
	if !ok {
		return
	}
	if err := h.container.Tariffs.DeleteTariff(r.Context(), h.container.DB, id); err != nil {
		tariffErrors.Write(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func tariffFilter(query url.Values) (model.TariffFilter, error) {
	var filter model.TariffFilter
	var err error
	filter.Limit, filter.Offset, err = httpx.Pagination(query)
	if err != nil {
		return filter, err
	}
	filter.ZoneID, err = pricingZoneFilter(query)
	if err != nil {
		return filter, err
	}
	filter.IsActive, err = httpx.ActiveFilter(query)
	return filter, err
}

func pricingZoneFilter(query url.Values) (*int64, error) {
	values, present := query["zone_id"]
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

// Preserve the submitted decimal token. Parsing directly into float64 could
// erase excess precision before the service has a chance to reject it.
func pricingJSONNumber(raw json.RawMessage) (string, error) {
	value := bytes.TrimSpace(raw)
	if len(value) == 0 || (value[0] != '-' && (value[0] < '0' || value[0] > '9')) {
		return "", errors.New("expected a JSON number")
	}
	return string(value), nil
}

var tariffErrors = httpx.ErrorStatuses{
	{service.ErrInvalidTariffID, http.StatusBadRequest},
	{service.ErrInvalidPagination, http.StatusBadRequest},
	{service.ErrInvalidTariffFilter, http.StatusBadRequest},
	{service.ErrInvalidTariffData, http.StatusUnprocessableEntity},
	{service.ErrTariffNotFound, http.StatusNotFound},
	{service.ErrZoneNotFound, http.StatusNotFound},
	{service.ErrTariffTaken, http.StatusConflict},
	{service.ErrTariffHasRelations, http.StatusConflict},
	{service.ErrTariffStateConflict, http.StatusConflict},
}

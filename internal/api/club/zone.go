package club

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"myproject/internal/api/httpx"
	"myproject/internal/di"
	"myproject/internal/model"
	"myproject/internal/service"
)

type createZoneReq struct {
	Name        string  `json:"name"`
	Description *string `json:"description"`
	IsActive    *bool   `json:"is_active"`
}

type updateZoneReq struct {
	Name        *string         `json:"name"`
	Description json.RawMessage `json:"description"`
	IsActive    *bool           `json:"is_active"`
}

type ZoneResponse struct {
	ZoneID      int64      `json:"zone_id"`
	Name        string     `json:"name"`
	Description *string    `json:"description"`
	IsActive    bool       `json:"is_active"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   *time.Time `json:"updated_at"`
}

func publicZone(zone *model.Zone) ZoneResponse {
	response := ZoneResponse{
		ZoneID: zone.ZoneID, Name: zone.Name, IsActive: zone.IsActive, CreatedAt: zone.CreatedAt,
	}
	if zone.Description.Valid {
		response.Description = &zone.Description.String
	}
	if zone.UpdatedAt.Valid {
		response.UpdatedAt = &zone.UpdatedAt.Time
	}
	return response
}

type zoneHandlers struct{ container *di.Container }

func (h zoneHandlers) create(w http.ResponseWriter, r *http.Request) {
	var req createZoneReq
	if err := decodeZoneJSON(w, r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	zone, err := h.container.Zones.CreateZone(r.Context(), h.container.DB, service.CreateZoneInput{
		Name: req.Name, Description: req.Description, IsActive: req.IsActive,
	})
	if err != nil {
		zoneErrors.Write(w, err)
		return
	}
	w.Header().Set("Location", fmt.Sprintf("/api/zones/%d", zone.ZoneID))
	httpx.JSON(w, http.StatusCreated, publicZone(zone))
}

func (h zoneHandlers) list(w http.ResponseWriter, r *http.Request) {
	query, limit, offset, err := httpx.ListParams(r)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	active, err := httpx.ActiveFilter(query)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	zones, err := h.container.Zones.ListZones(r.Context(), h.container.DB, model.ZoneFilter{
		Limit: limit, Offset: offset, IsActive: active,
	})
	if err != nil {
		zoneErrors.Write(w, err)
		return
	}
	response := make([]ZoneResponse, 0, len(zones))
	for i := range zones {
		response = append(response, publicZone(&zones[i]))
	}
	httpx.JSON(w, http.StatusOK, response)
}

func (h zoneHandlers) get(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.ID(w, r, "zone")
	if !ok {
		return
	}
	zone, err := h.container.Zones.GetZone(r.Context(), h.container.DB, id)
	if err != nil {
		zoneErrors.Write(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, publicZone(zone))
}

func (h zoneHandlers) update(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.ID(w, r, "zone")
	if !ok {
		return
	}
	var req updateZoneReq
	if err := decodeZoneJSON(w, r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	input := service.UpdateZoneInput{
		Name: req.Name, IsActive: req.IsActive, DescriptionSet: len(req.Description) != 0,
	}
	if input.DescriptionSet {
		if err := json.Unmarshal(req.Description, &input.Description); err != nil {
			httpx.Error(w, http.StatusBadRequest, "description must be a string or null")
			return
		}
	}
	if input.Name == nil && !input.DescriptionSet && input.IsActive == nil {
		httpx.Error(w, http.StatusBadRequest, "provide at least one zone field")
		return
	}
	zone, err := h.container.Zones.UpdateZone(r.Context(), h.container.DB, id, input)
	if err != nil {
		zoneErrors.Write(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, publicZone(zone))
}

func (h zoneHandlers) delete(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.ID(w, r, "zone")
	if !ok {
		return
	}
	if err := h.container.Zones.DeleteZone(r.Context(), h.container.DB, id); err != nil {
		zoneErrors.Write(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

var zoneErrors = httpx.ErrorStatuses{
	{service.ErrInvalidZoneID, http.StatusBadRequest},
	{service.ErrInvalidPagination, http.StatusBadRequest},
	{service.ErrInvalidZoneData, http.StatusUnprocessableEntity},
	{service.ErrZoneNotFound, http.StatusNotFound},
	{service.ErrZoneNameTaken, http.StatusConflict},
	{service.ErrZoneHasRelations, http.StatusConflict},
}

func decodeZoneJSON(w http.ResponseWriter, r *http.Request, target any) error {
	return httpx.DecodeObject(w, r, target, "zone", "invalid zone field type", func(name string, value json.RawMessage) error {
		switch name {
		case "name", "is_active":
			if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
				return errors.New("only description may be null")
			}
		case "description":
		default:
			return errors.New("unknown zone field")
		}
		return nil
	})
}

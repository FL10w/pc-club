package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"time"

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

type zoneResponse struct {
	ZoneID      int64      `json:"zone_id"`
	Name        string     `json:"name"`
	Description *string    `json:"description"`
	IsActive    bool       `json:"is_active"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   *time.Time `json:"updated_at"`
}

func publicZone(zone *model.Zone) zoneResponse {
	response := zoneResponse{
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

func registerZoneRoutes(mux *http.ServeMux, container *di.Container) {
	h := zoneHandlers{container: container}
	mux.HandleFunc("POST /api/zones", h.create)
	mux.HandleFunc("GET /api/zones", h.list)
	mux.HandleFunc("GET /api/zones/{id}", h.get)
	mux.HandleFunc("PATCH /api/zones/{id}", h.update)
	mux.HandleFunc("DELETE /api/zones/{id}", h.delete)
	mux.HandleFunc("/api/zones", userMethodNotAllowed("GET, HEAD, POST"))
	mux.HandleFunc("/api/zones/{id}", userMethodNotAllowed("DELETE, GET, HEAD, PATCH"))
}

func (h zoneHandlers) create(w http.ResponseWriter, r *http.Request) {
	var req createZoneReq
	if err := decodeZoneJSON(w, r, &req); err != nil {
		writeUserJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	zone, err := h.container.ZoneUseCase.CreateZone(r.Context(), h.container.DB, service.CreateZoneInput{
		Name: req.Name, Description: req.Description, IsActive: req.IsActive,
	})
	if err != nil {
		writeZoneServiceError(w, err)
		return
	}
	w.Header().Set("Location", fmt.Sprintf("/api/zones/%d", zone.ZoneID))
	writeUserJSON(w, http.StatusCreated, publicZone(zone))
}

func (h zoneHandlers) list(w http.ResponseWriter, r *http.Request) {
	limit, err := paginationValue(r, "limit", 50, 1, 100)
	if err != nil {
		writeUserJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	offset, err := paginationValue(r, "offset", 0, 0, -1)
	if err != nil {
		writeUserJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	zones, err := h.container.ZoneUseCase.ListZones(r.Context(), h.container.DB, limit, offset)
	if err != nil {
		writeZoneServiceError(w, err)
		return
	}
	response := make([]zoneResponse, 0, len(zones))
	for i := range zones {
		response = append(response, publicZone(&zones[i]))
	}
	writeUserJSON(w, http.StatusOK, response)
}

func (h zoneHandlers) get(w http.ResponseWriter, r *http.Request) {
	id, ok := zoneIDFromRequest(w, r)
	if !ok {
		return
	}
	zone, err := h.container.ZoneUseCase.GetZone(r.Context(), h.container.DB, id)
	if err != nil {
		writeZoneServiceError(w, err)
		return
	}
	writeUserJSON(w, http.StatusOK, publicZone(zone))
}

func (h zoneHandlers) update(w http.ResponseWriter, r *http.Request) {
	id, ok := zoneIDFromRequest(w, r)
	if !ok {
		return
	}
	var req updateZoneReq
	if err := decodeZoneJSON(w, r, &req); err != nil {
		writeUserJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	input := service.UpdateZoneInput{
		Name: req.Name, IsActive: req.IsActive, DescriptionSet: len(req.Description) != 0,
	}
	if input.DescriptionSet {
		if err := json.Unmarshal(req.Description, &input.Description); err != nil {
			writeUserJSONError(w, http.StatusBadRequest, "description must be a string or null")
			return
		}
	}
	if input.Name == nil && !input.DescriptionSet && input.IsActive == nil {
		writeUserJSONError(w, http.StatusBadRequest, "provide at least one zone field")
		return
	}
	zone, err := h.container.ZoneUseCase.UpdateZone(r.Context(), h.container.DB, id, input)
	if err != nil {
		writeZoneServiceError(w, err)
		return
	}
	writeUserJSON(w, http.StatusOK, publicZone(zone))
}

func (h zoneHandlers) delete(w http.ResponseWriter, r *http.Request) {
	id, ok := zoneIDFromRequest(w, r)
	if !ok {
		return
	}
	if err := h.container.ZoneUseCase.DeleteZone(r.Context(), h.container.DB, id); err != nil {
		writeZoneServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func zoneIDFromRequest(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeUserJSONError(w, http.StatusBadRequest, "zone id must be a positive integer")
		return 0, false
	}
	return id, true
}

// Zone descriptions may be JSON null, unlike the existing user/product DTOs.
// Keep that exception local so other API modules preserve their input rules.
func decodeZoneJSON(w http.ResponseWriter, r *http.Request, target any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	var raw json.RawMessage
	if err := decoder.Decode(&raw); err != nil {
		return errors.New("invalid or oversized zone JSON body")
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
		return errors.New("invalid zone JSON object")
	}
	for name, value := range fields {
		switch name {
		case "name", "is_active":
			if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
				return errors.New("only description may be null")
			}
		case "description":
		default:
			return errors.New("unknown zone field")
		}
	}
	decoder = json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return errors.New("invalid zone field type")
	}
	return nil
}

func writeZoneServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrInvalidZoneID):
		writeUserJSONError(w, http.StatusBadRequest, service.ErrInvalidZoneID.Error())
	case errors.Is(err, service.ErrInvalidPagination):
		writeUserJSONError(w, http.StatusBadRequest, service.ErrInvalidPagination.Error())
	case errors.Is(err, service.ErrInvalidZoneData):
		writeUserJSONError(w, http.StatusUnprocessableEntity, service.ErrInvalidZoneData.Error())
	case errors.Is(err, service.ErrZoneNotFound):
		writeUserJSONError(w, http.StatusNotFound, service.ErrZoneNotFound.Error())
	case errors.Is(err, service.ErrZoneNameTaken):
		writeUserJSONError(w, http.StatusConflict, service.ErrZoneNameTaken.Error())
	case errors.Is(err, service.ErrZoneHasRelations):
		writeUserJSONError(w, http.StatusConflict, service.ErrZoneHasRelations.Error())
	default:
		log.Printf("zone operation failed: %v", err)
		writeUserJSONError(w, http.StatusInternalServerError, "internal server error")
	}
}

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

type createDeviceReq struct {
	PlaceID         *int64  `json:"place_id"`
	InventoryCode   *string `json:"inventory_code"`
	CPU             *string `json:"cpu"`
	GPU             *string `json:"gpu"`
	RamGB           *int    `json:"ram_gb"`
	StorageGB       *int64  `json:"storage_gb"`
	OperatingSystem *string `json:"operating_system"`
	Status          *string `json:"status"`
}

type updateDeviceReq struct {
	PlaceID         *int64          `json:"place_id"`
	InventoryCode   json.RawMessage `json:"inventory_code"`
	CPU             *string         `json:"cpu"`
	GPU             *string         `json:"gpu"`
	RamGB           *int            `json:"ram_gb"`
	StorageGB       json.RawMessage `json:"storage_gb"`
	OperatingSystem json.RawMessage `json:"operating_system"`
	Status          *string         `json:"status"`
}

type deviceResponse struct {
	DeviceID        int64      `json:"device_id"`
	PlaceID         int64      `json:"place_id"`
	InventoryCode   *string    `json:"inventory_code"`
	CPU             string     `json:"cpu"`
	GPU             string     `json:"gpu"`
	RamGB           int16      `json:"ram_gb"`
	StorageGB       *int64     `json:"storage_gb"`
	OperatingSystem *string    `json:"operating_system"`
	Status          string     `json:"status"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       *time.Time `json:"updated_at"`
}

func publicDevice(device *model.Device) deviceResponse {
	response := deviceResponse{
		DeviceID: device.DeviceID, PlaceID: device.PlaceID, CPU: device.CPU,
		GPU: device.GPU, RamGB: device.RamGB, Status: device.Status, CreatedAt: device.CreatedAt,
	}
	if device.InventoryCode.Valid {
		response.InventoryCode = &device.InventoryCode.String
	}
	if device.StorageGB.Valid {
		response.StorageGB = &device.StorageGB.Int64
	}
	if device.OperatingSystem.Valid {
		response.OperatingSystem = &device.OperatingSystem.String
	}
	if device.UpdatedAt.Valid {
		response.UpdatedAt = &device.UpdatedAt.Time
	}
	return response
}

type deviceHandlers struct{ container *di.Container }

func registerDeviceRoutes(mux *http.ServeMux, container *di.Container) {
	h := deviceHandlers{container: container}
	mux.HandleFunc("POST /api/devices", h.create)
	mux.HandleFunc("GET /api/devices", h.list)
	mux.HandleFunc("GET /api/devices/{id}", h.get)
	mux.HandleFunc("PATCH /api/devices/{id}", h.update)
	mux.HandleFunc("DELETE /api/devices/{id}", h.delete)
	mux.HandleFunc("/api/devices", userMethodNotAllowed("GET, HEAD, POST"))
	mux.HandleFunc("/api/devices/{id}", userMethodNotAllowed("DELETE, GET, HEAD, PATCH"))
}

func (h deviceHandlers) create(w http.ResponseWriter, r *http.Request) {
	var req createDeviceReq
	if err := decodeDeviceJSON(w, r, &req); err != nil {
		writeUserJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.PlaceID == nil || req.CPU == nil || req.GPU == nil || req.RamGB == nil {
		writeUserJSONError(w, http.StatusBadRequest, "place_id, cpu, gpu and ram_gb are required")
		return
	}
	device, err := h.container.DeviceUseCase.CreateDevice(r.Context(), h.container.DB, service.CreateDeviceInput{
		PlaceID: *req.PlaceID, InventoryCode: req.InventoryCode, CPU: *req.CPU, GPU: *req.GPU,
		RamGB: *req.RamGB, StorageGB: req.StorageGB, OperatingSystem: req.OperatingSystem, Status: req.Status,
	})
	if err != nil {
		writeDeviceServiceError(w, err)
		return
	}
	w.Header().Set("Location", fmt.Sprintf("/api/devices/%d", device.DeviceID))
	writeUserJSON(w, http.StatusCreated, publicDevice(device))
}

func (h deviceHandlers) list(w http.ResponseWriter, r *http.Request) {
	filter, err := deviceFilterFromRequest(r)
	if err != nil {
		writeUserJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	devices, err := h.container.DeviceUseCase.ListDevices(r.Context(), h.container.DB, filter)
	if err != nil {
		writeDeviceServiceError(w, err)
		return
	}
	response := make([]deviceResponse, 0, len(devices))
	for i := range devices {
		response = append(response, publicDevice(&devices[i]))
	}
	writeUserJSON(w, http.StatusOK, response)
}

func (h deviceHandlers) get(w http.ResponseWriter, r *http.Request) {
	id, ok := deviceIDFromRequest(w, r)
	if !ok {
		return
	}
	device, err := h.container.DeviceUseCase.GetDevice(r.Context(), h.container.DB, id)
	if err != nil {
		writeDeviceServiceError(w, err)
		return
	}
	writeUserJSON(w, http.StatusOK, publicDevice(device))
}

func (h deviceHandlers) update(w http.ResponseWriter, r *http.Request) {
	id, ok := deviceIDFromRequest(w, r)
	if !ok {
		return
	}
	var req updateDeviceReq
	if err := decodeDeviceJSON(w, r, &req); err != nil {
		writeUserJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	input := service.UpdateDeviceInput{
		PlaceID: req.PlaceID, CPU: req.CPU, GPU: req.GPU, RamGB: req.RamGB, Status: req.Status,
		InventoryCodeSet: len(req.InventoryCode) != 0,
		StorageGBSet:     len(req.StorageGB) != 0, OperatingSystemSet: len(req.OperatingSystem) != 0,
	}
	if input.InventoryCodeSet {
		if err := json.Unmarshal(req.InventoryCode, &input.InventoryCode); err != nil {
			writeUserJSONError(w, http.StatusBadRequest, "inventory_code must be a string or null")
			return
		}
	}
	if input.StorageGBSet {
		if err := json.Unmarshal(req.StorageGB, &input.StorageGB); err != nil {
			writeUserJSONError(w, http.StatusBadRequest, "storage_gb must be an integer or null")
			return
		}
	}
	if input.OperatingSystemSet {
		if err := json.Unmarshal(req.OperatingSystem, &input.OperatingSystem); err != nil {
			writeUserJSONError(w, http.StatusBadRequest, "operating_system must be a string or null")
			return
		}
	}
	if input.PlaceID == nil && input.CPU == nil && input.GPU == nil && input.RamGB == nil && input.Status == nil &&
		!input.InventoryCodeSet && !input.StorageGBSet && !input.OperatingSystemSet {
		writeUserJSONError(w, http.StatusBadRequest, "provide at least one device field")
		return
	}
	device, err := h.container.DeviceUseCase.UpdateDevice(r.Context(), h.container.DB, id, input)
	if err != nil {
		writeDeviceServiceError(w, err)
		return
	}
	writeUserJSON(w, http.StatusOK, publicDevice(device))
}

func (h deviceHandlers) delete(w http.ResponseWriter, r *http.Request) {
	id, ok := deviceIDFromRequest(w, r)
	if !ok {
		return
	}
	if err := h.container.DeviceUseCase.DeleteDevice(r.Context(), h.container.DB, id); err != nil {
		writeDeviceServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func deviceIDFromRequest(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeUserJSONError(w, http.StatusBadRequest, "device id must be a positive integer")
		return 0, false
	}
	return id, true
}

func deviceFilterFromRequest(r *http.Request) (service.DeviceFilter, error) {
	var filter service.DeviceFilter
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
	if values, present := query["place_id"]; present {
		if len(values) != 1 {
			return filter, errors.New("provide place_id once")
		}
		id, err := strconv.ParseInt(values[0], 10, 64)
		if err != nil || id <= 0 {
			return filter, errors.New("place_id must be a positive integer")
		}
		filter.PlaceID = &id
	}
	if values, present := query["status"]; present {
		if len(values) != 1 {
			return filter, errors.New("provide status once")
		}
		switch values[0] {
		case "working", "maintenance", "retired":
			filter.Status = &values[0]
		default:
			return filter, errors.New("status must be working, maintenance or retired")
		}
	}
	return filter, nil
}

// Only the three optional hardware fields may be explicitly NULL. Keep this
// decoder local so the input contracts of users, zones and places stay intact.
func decodeDeviceJSON(w http.ResponseWriter, r *http.Request, target any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	var raw json.RawMessage
	if err := decoder.Decode(&raw); err != nil {
		return errors.New("invalid or oversized device JSON body")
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
		return errors.New("invalid device JSON object")
	}
	for name, value := range fields {
		switch name {
		case "place_id", "cpu", "gpu", "ram_gb", "status":
			if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
				return errors.New("only inventory_code, storage_gb and operating_system may be null")
			}
		case "inventory_code", "storage_gb", "operating_system":
		default:
			return errors.New("unknown device field")
		}
	}
	decoder = json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return errors.New("invalid device field type")
	}
	return nil
}

func writeDeviceServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrInvalidDeviceID):
		writeUserJSONError(w, http.StatusBadRequest, service.ErrInvalidDeviceID.Error())
	case errors.Is(err, service.ErrInvalidPagination):
		writeUserJSONError(w, http.StatusBadRequest, service.ErrInvalidPagination.Error())
	case errors.Is(err, service.ErrInvalidDeviceFilter):
		writeUserJSONError(w, http.StatusBadRequest, service.ErrInvalidDeviceFilter.Error())
	case errors.Is(err, service.ErrInvalidDeviceData):
		writeUserJSONError(w, http.StatusUnprocessableEntity, service.ErrInvalidDeviceData.Error())
	case errors.Is(err, service.ErrDeviceNotFound):
		writeUserJSONError(w, http.StatusNotFound, service.ErrDeviceNotFound.Error())
	case errors.Is(err, service.ErrPlaceNotFound):
		writeUserJSONError(w, http.StatusNotFound, service.ErrPlaceNotFound.Error())
	case errors.Is(err, service.ErrDevicePlaceTaken):
		writeUserJSONError(w, http.StatusConflict, service.ErrDevicePlaceTaken.Error())
	case errors.Is(err, service.ErrDeviceInventoryTaken):
		writeUserJSONError(w, http.StatusConflict, service.ErrDeviceInventoryTaken.Error())
	case errors.Is(err, service.ErrDeviceStateConflict):
		writeUserJSONError(w, http.StatusConflict, service.ErrDeviceStateConflict.Error())
	case errors.Is(err, service.ErrDeviceHasRelations):
		writeUserJSONError(w, http.StatusConflict, service.ErrDeviceHasRelations.Error())
	default:
		log.Printf("device operation failed: %v", err)
		writeUserJSONError(w, http.StatusInternalServerError, "internal server error")
	}
}

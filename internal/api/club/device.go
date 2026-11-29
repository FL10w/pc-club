package club

import (
	"bytes"
	"encoding/json"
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

type DeviceResponse struct {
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

func publicDevice(device *model.Device) DeviceResponse {
	response := DeviceResponse{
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

func (h deviceHandlers) create(w http.ResponseWriter, r *http.Request) {
	var req createDeviceReq
	if err := decodeDeviceJSON(w, r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.PlaceID == nil || req.CPU == nil || req.GPU == nil || req.RamGB == nil {
		httpx.Error(w, http.StatusBadRequest, "place_id, cpu, gpu and ram_gb are required")
		return
	}
	device, err := h.container.Devices.CreateDevice(r.Context(), h.container.DB, service.CreateDeviceInput{
		PlaceID: *req.PlaceID, InventoryCode: req.InventoryCode, CPU: *req.CPU, GPU: *req.GPU,
		RamGB: *req.RamGB, StorageGB: req.StorageGB, OperatingSystem: req.OperatingSystem, Status: req.Status,
	})
	if err != nil {
		deviceErrors.Write(w, err)
		return
	}
	w.Header().Set("Location", fmt.Sprintf("/api/devices/%d", device.DeviceID))
	httpx.JSON(w, http.StatusCreated, publicDevice(device))
}

func (h deviceHandlers) list(w http.ResponseWriter, r *http.Request) {
	filter, err := deviceFilterFromRequest(r)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	devices, err := h.container.Devices.ListDevices(r.Context(), h.container.DB, filter)
	if err != nil {
		deviceErrors.Write(w, err)
		return
	}
	response := make([]DeviceResponse, 0, len(devices))
	for i := range devices {
		response = append(response, publicDevice(&devices[i]))
	}
	httpx.JSON(w, http.StatusOK, response)
}

func (h deviceHandlers) get(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.ID(w, r, "device")
	if !ok {
		return
	}
	device, err := h.container.Devices.GetDevice(r.Context(), h.container.DB, id)
	if err != nil {
		deviceErrors.Write(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, publicDevice(device))
}

func (h deviceHandlers) update(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.ID(w, r, "device")
	if !ok {
		return
	}
	var req updateDeviceReq
	if err := decodeDeviceJSON(w, r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	input := service.UpdateDeviceInput{
		PlaceID: req.PlaceID, CPU: req.CPU, GPU: req.GPU, RamGB: req.RamGB, Status: req.Status,
		InventoryCodeSet: len(req.InventoryCode) != 0,
		StorageGBSet:     len(req.StorageGB) != 0, OperatingSystemSet: len(req.OperatingSystem) != 0,
	}
	if input.InventoryCodeSet {
		if err := json.Unmarshal(req.InventoryCode, &input.InventoryCode); err != nil {
			httpx.Error(w, http.StatusBadRequest, "inventory_code must be a string or null")
			return
		}
	}
	if input.StorageGBSet {
		if err := json.Unmarshal(req.StorageGB, &input.StorageGB); err != nil {
			httpx.Error(w, http.StatusBadRequest, "storage_gb must be an integer or null")
			return
		}
	}
	if input.OperatingSystemSet {
		if err := json.Unmarshal(req.OperatingSystem, &input.OperatingSystem); err != nil {
			httpx.Error(w, http.StatusBadRequest, "operating_system must be a string or null")
			return
		}
	}
	if input.PlaceID == nil && input.CPU == nil && input.GPU == nil && input.RamGB == nil && input.Status == nil &&
		!input.InventoryCodeSet && !input.StorageGBSet && !input.OperatingSystemSet {
		httpx.Error(w, http.StatusBadRequest, "provide at least one device field")
		return
	}
	device, err := h.container.Devices.UpdateDevice(r.Context(), h.container.DB, id, input)
	if err != nil {
		deviceErrors.Write(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, publicDevice(device))
}

func (h deviceHandlers) delete(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.ID(w, r, "device")
	if !ok {
		return
	}
	if err := h.container.Devices.DeleteDevice(r.Context(), h.container.DB, id); err != nil {
		deviceErrors.Write(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func deviceFilterFromRequest(r *http.Request) (model.DeviceFilter, error) {
	var filter model.DeviceFilter
	query := r.URL.Query()
	var err error
	filter.Limit, filter.Offset, err = httpx.Pagination(query)
	if err != nil {
		return filter, err
	}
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

var deviceErrors = httpx.ErrorStatuses{
	{service.ErrInvalidDeviceID, http.StatusBadRequest},
	{service.ErrInvalidPagination, http.StatusBadRequest},
	{service.ErrInvalidDeviceFilter, http.StatusBadRequest},
	{service.ErrInvalidDeviceData, http.StatusUnprocessableEntity},
	{service.ErrDeviceNotFound, http.StatusNotFound},
	{service.ErrPlaceNotFound, http.StatusNotFound},
	{service.ErrDevicePlaceTaken, http.StatusConflict},
	{service.ErrDeviceInventoryTaken, http.StatusConflict},
	{service.ErrDeviceStateConflict, http.StatusConflict},
	{service.ErrDeviceHasRelations, http.StatusConflict},
}

func decodeDeviceJSON(w http.ResponseWriter, r *http.Request, target any) error {
	return httpx.DecodeObject(w, r, target, "device", "invalid device field type", func(name string, value json.RawMessage) error {
		switch name {
		case "place_id", "cpu", "gpu", "ram_gb", "status":
			if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
				return errors.New("only inventory_code, storage_gb and operating_system may be null")
			}
		case "inventory_code", "storage_gb", "operating_system":
		default:
			return errors.New("unknown device field")
		}
		return nil
	})
}

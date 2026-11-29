package club

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"myproject/internal/api/httpx"
	"myproject/internal/di"
	"myproject/internal/model"
	"myproject/internal/service"
)

type AvailablePlaceResponse struct {
	PlaceID     int64  `json:"place_id"`
	ZoneID      int64  `json:"zone_id"`
	ZoneName    string `json:"zone_name"`
	PlaceNumber int    `json:"place_number"`
	DeviceID    int64  `json:"device_id"`
	CPU         string `json:"cpu"`
	GPU         string `json:"gpu"`
	RamGB       int16  `json:"ram_gb"`
}

type AvailabilityResponse struct {
	StartsAt time.Time                `json:"starts_at"`
	EndsAt   time.Time                `json:"ends_at"`
	Places   []AvailablePlaceResponse `json:"places"`
}

func publicAvailablePlace(place model.AvailablePlace) AvailablePlaceResponse {
	return AvailablePlaceResponse{
		PlaceID: place.PlaceID, ZoneID: place.ZoneID, ZoneName: place.ZoneName,
		PlaceNumber: place.PlaceNumber, DeviceID: place.DeviceID,
		CPU: place.CPU, GPU: place.GPU, RamGB: place.RamGB,
	}
}

type availabilityHandlers struct{ container *di.Container }

func (h availabilityHandlers) find(w http.ResponseWriter, r *http.Request) {
	filter, err := availabilityFilterFromRequest(r)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	result, err := h.container.Availability.FindAvailablePlaces(r.Context(), h.container.DB, filter)
	if err != nil {
		availabilityErrors.Write(w, err)
		return
	}
	response := AvailabilityResponse{
		StartsAt: result.StartsAt, EndsAt: result.EndsAt,
		Places: make([]AvailablePlaceResponse, 0, len(result.Places)),
	}
	for _, place := range result.Places {
		response.Places = append(response.Places, publicAvailablePlace(place))
	}
	httpx.JSON(w, http.StatusOK, response)
}

func availabilityFilterFromRequest(r *http.Request) (service.AvailabilityFilter, error) {
	var filter service.AvailabilityFilter
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return filter, errors.New("invalid query encoding")
	}
	for key, values := range query {
		switch key {
		case "starts_at", "ends_at", "zone_id", "limit", "offset":
		default:
			return filter, errors.New("unknown availability query parameter")
		}
		if len(values) != 1 {
			return filter, errors.New("provide each availability parameter once")
		}
	}
	if len(query["starts_at"]) != 1 || len(query["ends_at"]) != 1 {
		return filter, errors.New("starts_at and ends_at are required")
	}
	filter.StartsAt, err = availabilityTimestamp(query.Get("starts_at"))
	if err != nil {
		return filter, err
	}
	filter.EndsAt, err = availabilityTimestamp(query.Get("ends_at"))
	if err != nil {
		return filter, err
	}
	filter.Limit, filter.Offset, err = httpx.Pagination(r)
	if err != nil {
		return filter, err
	}
	if values, present := query["zone_id"]; present {
		id, err := strconv.ParseInt(values[0], 10, 64)
		if err != nil || id <= 0 {
			return filter, errors.New("zone_id must be a positive integer")
		}
		filter.ZoneID = &id
	}
	return filter, nil
}

func availabilityTimestamp(value string) (time.Time, error) {
	raw, _ := json.Marshal(value)
	if !httpx.ValidTimestamp(raw) {
		return time.Time{}, errors.New("starts_at and ends_at must use RFC3339 with a valid time zone")
	}
	stamp, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}, errors.New("invalid availability timestamp")
	}
	return stamp, nil
}

var availabilityErrors = httpx.ErrorStatuses{
	{service.ErrInvalidAvailabilityInterval, http.StatusBadRequest},
	{service.ErrInvalidAvailabilityFilter, http.StatusBadRequest},
	{service.ErrInvalidPagination, http.StatusBadRequest},
	{service.ErrZoneNotFound, http.StatusNotFound},
}

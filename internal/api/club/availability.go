package club

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"myproject/internal/api/httpx"
	"myproject/internal/di"
	"myproject/internal/model"
	"myproject/internal/service"
)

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
	httpx.JSON(w, http.StatusOK, result)
}

func availabilityFilterFromRequest(r *http.Request) (model.AvailabilityFilter, error) {
	var filter model.AvailabilityFilter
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
	filter.StartsAt, err = httpx.ParseTimestamp(query.Get("starts_at"))
	if err != nil {
		return filter, errors.New("starts_at and ends_at must use RFC3339 with a valid time zone")
	}
	filter.EndsAt, err = httpx.ParseTimestamp(query.Get("ends_at"))
	if err != nil {
		return filter, errors.New("starts_at and ends_at must use RFC3339 with a valid time zone")
	}
	filter.Limit, filter.Offset, err = httpx.Pagination(query)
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

var availabilityErrors = httpx.ErrorStatuses{
	{service.ErrInvalidAvailabilityInterval, http.StatusBadRequest},
	{service.ErrInvalidAvailabilityFilter, http.StatusBadRequest},
	{service.ErrInvalidPagination, http.StatusBadRequest},
	{service.ErrZoneNotFound, http.StatusNotFound},
}

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"myproject/internal/di"
	"myproject/internal/model"
	"myproject/internal/service"
)

var discountTimestampPattern = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]+)?(Z|[+-][0-9]{2}:[0-9]{2})$`)

type createDiscountReq struct {
	ZoneID             *int64          `json:"zone_id"`
	Name               *string         `json:"name"`
	Code               *string         `json:"code"`
	DiscountType       *string         `json:"discount_type"`
	Value              json.RawMessage `json:"value"`
	MaxDiscountAmount  json.RawMessage `json:"max_discount_amount"`
	MinDurationMinutes *int64          `json:"min_duration_minutes"`
	ValidFrom          *time.Time      `json:"valid_from"`
	ValidTo            *time.Time      `json:"valid_to"`
	IsActive           *bool           `json:"is_active"`
}

type updateDiscountReq struct {
	ZoneID             json.RawMessage `json:"zone_id"`
	Name               *string         `json:"name"`
	Code               *string         `json:"code"`
	DiscountType       *string         `json:"discount_type"`
	Value              json.RawMessage `json:"value"`
	MaxDiscountAmount  json.RawMessage `json:"max_discount_amount"`
	MinDurationMinutes json.RawMessage `json:"min_duration_minutes"`
	ValidFrom          *time.Time      `json:"valid_from"`
	ValidTo            json.RawMessage `json:"valid_to"`
	IsActive           *bool           `json:"is_active"`
}

type discountResponse struct {
	DiscountID         int64      `json:"discount_id"`
	ZoneID             *int64     `json:"zone_id"`
	Name               string     `json:"name"`
	Code               string     `json:"code"`
	DiscountType       string     `json:"discount_type"`
	Value              float64    `json:"value"`
	MaxDiscountAmount  *float64   `json:"max_discount_amount"`
	MinDurationMinutes *int64     `json:"min_duration_minutes"`
	ValidFrom          time.Time  `json:"valid_from"`
	ValidTo            *time.Time `json:"valid_to"`
	IsActive           bool       `json:"is_active"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          *time.Time `json:"updated_at"`
}

func publicDiscount(discount *model.Discount) discountResponse {
	response := discountResponse{DiscountID: discount.DiscountID, Name: discount.Name, Code: discount.Code,
		DiscountType: discount.DiscountType, Value: discount.Value, ValidFrom: discount.ValidFrom,
		IsActive: discount.IsActive, CreatedAt: discount.CreatedAt}
	if discount.ZoneID.Valid {
		response.ZoneID = &discount.ZoneID.Int64
	}
	if discount.MaxDiscountAmount.Valid {
		response.MaxDiscountAmount = &discount.MaxDiscountAmount.Float64
	}
	if discount.MinDurationMinutes.Valid {
		response.MinDurationMinutes = &discount.MinDurationMinutes.Int64
	}
	if discount.ValidTo.Valid {
		response.ValidTo = &discount.ValidTo.Time
	}
	if discount.UpdatedAt.Valid {
		response.UpdatedAt = &discount.UpdatedAt.Time
	}
	return response
}

type discountHandlers struct{ container *di.Container }

func registerDiscountRoutes(mux *http.ServeMux, container *di.Container) {
	h := discountHandlers{container: container}
	mux.HandleFunc("POST /api/discounts", h.create)
	mux.HandleFunc("GET /api/discounts", h.list)
	mux.HandleFunc("GET /api/discounts/{id}", h.get)
	mux.HandleFunc("PATCH /api/discounts/{id}", h.update)
	mux.HandleFunc("DELETE /api/discounts/{id}", h.delete)
	mux.HandleFunc("/api/discounts", userMethodNotAllowed("GET, HEAD, POST"))
	mux.HandleFunc("/api/discounts/{id}", userMethodNotAllowed("DELETE, GET, HEAD, PATCH"))
}

func (h discountHandlers) create(w http.ResponseWriter, r *http.Request) {
	var req createDiscountReq
	if err := decodeDiscountJSON(w, r, &req); err != nil {
		writeUserJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Name == nil || req.Code == nil || req.DiscountType == nil || len(req.Value) == 0 || req.ValidFrom == nil {
		writeUserJSONError(w, http.StatusBadRequest, "name, code, discount_type, value and valid_from are required")
		return
	}
	value, err := pricingJSONNumber(req.Value)
	if err != nil {
		writeUserJSONError(w, http.StatusBadRequest, "value must be a JSON number")
		return
	}
	maximum, err := nullablePricingNumber(req.MaxDiscountAmount)
	if err != nil {
		writeUserJSONError(w, http.StatusBadRequest, "max_discount_amount must be a JSON number or null")
		return
	}
	discount, err := h.container.DiscountUseCase.CreateDiscount(r.Context(), h.container.DB, service.CreateDiscountInput{
		ZoneID: req.ZoneID, Name: *req.Name, Code: *req.Code, DiscountType: *req.DiscountType, Value: value,
		MaxDiscountAmount: maximum, MinDurationMinutes: req.MinDurationMinutes,
		ValidFrom: *req.ValidFrom, ValidTo: req.ValidTo, IsActive: req.IsActive,
	})
	if err != nil {
		writeDiscountServiceError(w, err)
		return
	}
	w.Header().Set("Location", fmt.Sprintf("/api/discounts/%d", discount.DiscountID))
	writeUserJSON(w, http.StatusCreated, publicDiscount(discount))
}

func (h discountHandlers) list(w http.ResponseWriter, r *http.Request) {
	filter, err := discountFilterFromRequest(r)
	if err != nil {
		writeUserJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	discounts, err := h.container.DiscountUseCase.ListDiscounts(r.Context(), h.container.DB, filter)
	if err != nil {
		writeDiscountServiceError(w, err)
		return
	}
	response := make([]discountResponse, 0, len(discounts))
	for i := range discounts {
		response = append(response, publicDiscount(&discounts[i]))
	}
	writeUserJSON(w, http.StatusOK, response)
}

func (h discountHandlers) get(w http.ResponseWriter, r *http.Request) {
	id, ok := discountIDFromRequest(w, r)
	if !ok {
		return
	}
	discount, err := h.container.DiscountUseCase.GetDiscount(r.Context(), h.container.DB, id)
	if err != nil {
		writeDiscountServiceError(w, err)
		return
	}
	writeUserJSON(w, http.StatusOK, publicDiscount(discount))
}

func (h discountHandlers) update(w http.ResponseWriter, r *http.Request) {
	id, ok := discountIDFromRequest(w, r)
	if !ok {
		return
	}
	var req updateDiscountReq
	if err := decodeDiscountJSON(w, r, &req); err != nil {
		writeUserJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	input := service.UpdateDiscountInput{Name: req.Name, Code: req.Code, DiscountType: req.DiscountType,
		ValidFrom: req.ValidFrom, IsActive: req.IsActive, ZoneIDSet: len(req.ZoneID) != 0,
		MaxDiscountAmountSet: len(req.MaxDiscountAmount) != 0, MinDurationMinutesSet: len(req.MinDurationMinutes) != 0,
		ValidToSet: len(req.ValidTo) != 0}
	if input.ZoneIDSet {
		if err := json.Unmarshal(req.ZoneID, &input.ZoneID); err != nil {
			writeUserJSONError(w, http.StatusBadRequest, "zone_id must be an integer or null")
			return
		}
	}
	if len(req.Value) != 0 {
		value, err := pricingJSONNumber(req.Value)
		if err != nil {
			writeUserJSONError(w, http.StatusBadRequest, "value must be a JSON number")
			return
		}
		input.Value = &value
	}
	if input.MaxDiscountAmountSet {
		var err error
		input.MaxDiscountAmount, err = nullablePricingNumber(req.MaxDiscountAmount)
		if err != nil {
			writeUserJSONError(w, http.StatusBadRequest, "max_discount_amount must be a JSON number or null")
			return
		}
	}
	if input.MinDurationMinutesSet {
		if err := json.Unmarshal(req.MinDurationMinutes, &input.MinDurationMinutes); err != nil {
			writeUserJSONError(w, http.StatusBadRequest, "min_duration_minutes must be an integer or null")
			return
		}
	}
	if input.ValidToSet {
		if err := json.Unmarshal(req.ValidTo, &input.ValidTo); err != nil {
			writeUserJSONError(w, http.StatusBadRequest, "valid_to must be an RFC3339 timestamp with timezone or null")
			return
		}
	}
	if input.Name == nil && input.Code == nil && input.DiscountType == nil && input.Value == nil &&
		input.ValidFrom == nil && input.IsActive == nil && !input.ZoneIDSet && !input.MaxDiscountAmountSet &&
		!input.MinDurationMinutesSet && !input.ValidToSet {
		writeUserJSONError(w, http.StatusBadRequest, "provide at least one discount field")
		return
	}
	discount, err := h.container.DiscountUseCase.UpdateDiscount(r.Context(), h.container.DB, id, input)
	if err != nil {
		writeDiscountServiceError(w, err)
		return
	}
	writeUserJSON(w, http.StatusOK, publicDiscount(discount))
}

func (h discountHandlers) delete(w http.ResponseWriter, r *http.Request) {
	id, ok := discountIDFromRequest(w, r)
	if !ok {
		return
	}
	if err := h.container.DiscountUseCase.DeleteDiscount(r.Context(), h.container.DB, id); err != nil {
		writeDiscountServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func discountIDFromRequest(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeUserJSONError(w, http.StatusBadRequest, "discount id must be a positive integer")
		return 0, false
	}
	return id, true
}

func discountFilterFromRequest(r *http.Request) (service.DiscountFilter, error) {
	common, err := tariffFilterFromRequest(r)
	filter := service.DiscountFilter{Limit: common.Limit, Offset: common.Offset, ZoneID: common.ZoneID, IsActive: common.IsActive}
	if err != nil {
		return filter, err
	}
	if values, present := r.URL.Query()["discount_type"]; present {
		if len(values) != 1 || (values[0] != "percent" && values[0] != "fixed") {
			return filter, errors.New("provide discount_type once as percent or fixed")
		}
		filter.DiscountType = &values[0]
	}
	return filter, nil
}

func nullablePricingNumber(raw json.RawMessage) (*string, error) {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, nil
	}
	value, err := pricingJSONNumber(raw)
	if err != nil {
		return nil, err
	}
	return &value, nil
}

// Discount scope, cap, minimum duration and expiry are nullable. Keep these
// exceptions local to pricing so the existing modules retain their contracts.
func decodeDiscountJSON(w http.ResponseWriter, r *http.Request, target any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	var raw json.RawMessage
	if err := decoder.Decode(&raw); err != nil {
		return errors.New("invalid or oversized discount JSON body")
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
		return errors.New("invalid discount JSON object")
	}
	for name, value := range fields {
		if (name == "valid_from" || name == "valid_to") && !bytes.Equal(bytes.TrimSpace(value), []byte("null")) && !validDiscountTimestamp(value) {
			return errors.New("timestamps must use RFC3339 with a valid time zone")
		}
		switch name {
		case "name", "code", "discount_type", "value", "valid_from", "is_active":
			if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
				return errors.New("only zone_id, max_discount_amount, min_duration_minutes and valid_to may be null")
			}
		case "zone_id", "max_discount_amount", "min_duration_minutes", "valid_to":
		default:
			return errors.New("unknown discount field")
		}
	}
	decoder = json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return errors.New("invalid discount field type or timestamp")
	}
	return nil
}

// time.UnmarshalJSON accepts a few non-RFC3339 forms through its fallback
// parser, including +24:00 and +02:60. Validate their syntax before decoding.
func validDiscountTimestamp(raw json.RawMessage) bool {
	var value string
	if json.Unmarshal(raw, &value) != nil || !discountTimestampPattern.MatchString(value) {
		return false
	}
	if value[len(value)-1] != 'Z' {
		offset := value[len(value)-6:]
		hours, _ := strconv.Atoi(offset[1:3])
		minutes, _ := strconv.Atoi(offset[4:6])
		if hours > 23 || minutes > 59 {
			return false
		}
	}
	_, err := time.Parse(time.RFC3339Nano, value)
	return err == nil
}

func writeDiscountServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrInvalidDiscountID):
		writeUserJSONError(w, http.StatusBadRequest, service.ErrInvalidDiscountID.Error())
	case errors.Is(err, service.ErrInvalidPagination):
		writeUserJSONError(w, http.StatusBadRequest, service.ErrInvalidPagination.Error())
	case errors.Is(err, service.ErrInvalidDiscountFilter):
		writeUserJSONError(w, http.StatusBadRequest, service.ErrInvalidDiscountFilter.Error())
	case errors.Is(err, service.ErrInvalidDiscountData):
		writeUserJSONError(w, http.StatusUnprocessableEntity, service.ErrInvalidDiscountData.Error())
	case errors.Is(err, service.ErrDiscountNotFound):
		writeUserJSONError(w, http.StatusNotFound, service.ErrDiscountNotFound.Error())
	case errors.Is(err, service.ErrZoneNotFound):
		writeUserJSONError(w, http.StatusNotFound, service.ErrZoneNotFound.Error())
	case errors.Is(err, service.ErrDiscountCodeTaken):
		writeUserJSONError(w, http.StatusConflict, service.ErrDiscountCodeTaken.Error())
	case errors.Is(err, service.ErrDiscountHasRelations):
		writeUserJSONError(w, http.StatusConflict, service.ErrDiscountHasRelations.Error())
	case errors.Is(err, service.ErrDiscountStateConflict):
		writeUserJSONError(w, http.StatusConflict, service.ErrDiscountStateConflict.Error())
	default:
		log.Printf("discount operation failed: %v", err)
		writeUserJSONError(w, http.StatusInternalServerError, "internal server error")
	}
}

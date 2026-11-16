package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"myproject/internal/database"
	"myproject/internal/di"
	"myproject/internal/model"
	"myproject/internal/service"
)

type discountUseCaseStub struct {
	create func(service.CreateDiscountInput) (*model.Discount, error)
	get    func(int64) (*model.Discount, error)
	list   func(service.DiscountFilter) ([]model.Discount, error)
	update func(int64, service.UpdateDiscountInput) (*model.Discount, error)
	delete func(int64) error
}

func (s discountUseCaseStub) CreateDiscount(_ context.Context, _ database.DB, input service.CreateDiscountInput) (*model.Discount, error) {
	return s.create(input)
}
func (s discountUseCaseStub) GetDiscount(_ context.Context, _ database.DB, id int64) (*model.Discount, error) {
	return s.get(id)
}
func (s discountUseCaseStub) ListDiscounts(_ context.Context, _ database.DB, filter service.DiscountFilter) ([]model.Discount, error) {
	return s.list(filter)
}
func (s discountUseCaseStub) UpdateDiscount(_ context.Context, _ database.DB, id int64, input service.UpdateDiscountInput) (*model.Discount, error) {
	return s.update(id, input)
}
func (s discountUseCaseStub) DeleteDiscount(_ context.Context, _ database.DB, id int64) error {
	return s.delete(id)
}

func discountTestMux(stub discountUseCaseStub) *http.ServeMux {
	return newServerMux(&di.Container{DiscountUseCase: stub})
}

func TestDiscountCreatePreservesScopeNullsMoneyTimezoneAndFalse(t *testing.T) {
	for _, tc := range []struct {
		name, optional string
		values         bool
	}{
		{"global omitted", "", false},
		{"global explicit null", `,"zone_id":null,"max_discount_amount":null,"min_duration_minutes":null,"valid_to":null`, false},
		{"zone and limits", `,"zone_id":2,"max_discount_amount":200.29,"min_duration_minutes":60,"valid_to":"2027-01-01T00:00:00Z","is_active":false`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := discountTestMux(discountUseCaseStub{create: func(input service.CreateDiscountInput) (*model.Discount, error) {
				wantTime := time.Date(2026, time.November, 16, 9, 0, 0, 0, time.UTC)
				if input.Name != "VIP discount" || input.Code != "Vip20" || input.DiscountType != "percent" || input.Value != "20.00" ||
					!input.ValidFrom.Equal(wantTime) || (input.ZoneID != nil) != tc.values || (input.MaxDiscountAmount != nil) != tc.values ||
					(input.MinDurationMinutes != nil) != tc.values || (input.ValidTo != nil) != tc.values || (input.IsActive != nil) != tc.values {
					t.Fatalf("incorrect create input: %+v", input)
				}
				if tc.values && (*input.ZoneID != 2 || *input.MaxDiscountAmount != "200.29" || *input.MinDurationMinutes != 60 || *input.IsActive) {
					t.Fatalf("optional values changed: %+v", input)
				}
				return &model.Discount{DiscountID: 9, Name: input.Name, Code: input.Code, DiscountType: input.DiscountType,
					Value: 20, ValidFrom: input.ValidFrom, IsActive: !tc.values}, nil
			}})
			w := pricingRequest(mux, "POST", "/api/discounts", `{"name":"VIP discount","code":"Vip20","discount_type":"percent","value":20.00,"valid_from":"2026-11-16T12:00:00+03:00"`+tc.optional+`}`)
			var result discountResponse
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 201 || result.DiscountID != 9 || result.IsActive == tc.values ||
				w.Header().Get("Location") != "/api/discounts/9" || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
				t.Fatalf("create: %d %v %s", w.Code, w.Header(), w.Body.String())
			}
		})
	}
	mux := discountTestMux(discountUseCaseStub{create: func(input service.CreateDiscountInput) (*model.Discount, error) {
		if input.Value != "20.00000000000000001" || input.MaxDiscountAmount == nil || *input.MaxDiscountAmount != "10.00000000000000001" {
			t.Fatalf("money precision was lost: %+v", input)
		}
		return nil, service.ErrInvalidDiscountData
	}})
	w := pricingRequest(mux, "POST", "/api/discounts", `{"name":"VIP","code":"VIP","discount_type":"percent","value":20.00000000000000001,"max_discount_amount":10.00000000000000001,"valid_from":"2026-11-16T00:00:00Z"}`)
	if w.Code != 422 {
		t.Fatalf("precision rejection: %d %s", w.Code, w.Body.String())
	}
}

func TestDiscountGetFlattensNullableFieldsAndTime(t *testing.T) {
	stamp := time.Date(2026, time.November, 16, 12, 0, 0, 0, time.UTC)
	for _, valid := range []bool{false, true} {
		mux := discountTestMux(discountUseCaseStub{get: func(id int64) (*model.Discount, error) {
			if id != 9 {
				t.Fatalf("wrong ID: %d", id)
			}
			return &model.Discount{DiscountID: id, Name: "VIP", Code: "VIP20", DiscountType: "percent", Value: 20.29,
				ZoneID: sql.NullInt64{Int64: 2, Valid: valid}, MaxDiscountAmount: sql.NullFloat64{Float64: 100.29, Valid: valid},
				MinDurationMinutes: sql.NullInt64{Int64: 60, Valid: valid}, ValidFrom: stamp, ValidTo: sql.NullTime{Time: stamp, Valid: valid},
				CreatedAt: stamp, UpdatedAt: sql.NullTime{Time: stamp, Valid: valid}}, nil
		}})
		w := pricingRequest(mux, "GET", "/api/discounts/9", "")
		var result map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 200 || len(result) != 13 ||
			result["discount_id"] != float64(9) || result["value"] != 20.29 || result["valid_from"] != stamp.Format(time.RFC3339) {
			t.Fatalf("GET DTO: %d %s", w.Code, w.Body.String())
		}
		for field, value := range map[string]any{"zone_id": float64(2), "max_discount_amount": 100.29, "min_duration_minutes": float64(60), "valid_to": stamp.Format(time.RFC3339), "updated_at": stamp.Format(time.RFC3339)} {
			if valid && result[field] != value || !valid && result[field] != nil {
				t.Fatalf("field %s is not a scalar/null: %s", field, w.Body.String())
			}
		}
	}
}

func TestDiscountListFiltersAndEmptyArray(t *testing.T) {
	for _, tc := range []struct {
		query         string
		limit, offset int
		zone          int64
		active        *bool
		kind          string
	}{
		{"", 50, 0, 0, nil, ""}, {"?limit=1&offset=2", 1, 2, 0, nil, ""},
		{"?zone_id=2&is_active=false&discount_type=fixed&limit=100", 100, 0, 2, pricingBool(false), "fixed"},
		{"?is_active=true&discount_type=percent", 50, 0, 0, pricingBool(true), "percent"},
	} {
		mux := discountTestMux(discountUseCaseStub{list: func(filter service.DiscountFilter) ([]model.Discount, error) {
			if filter.Limit != tc.limit || filter.Offset != tc.offset || (filter.ZoneID == nil) != (tc.zone == 0) ||
				(filter.ZoneID != nil && *filter.ZoneID != tc.zone) || (filter.IsActive == nil) != (tc.active == nil) ||
				(filter.IsActive != nil && *filter.IsActive != *tc.active) || (filter.DiscountType == nil) != (tc.kind == "") ||
				(filter.DiscountType != nil && *filter.DiscountType != tc.kind) {
				t.Fatalf("wrong filter: %+v", filter)
			}
			return nil, nil
		}})
		w := pricingRequest(mux, "GET", "/api/discounts"+tc.query, "")
		if w.Code != 200 || strings.TrimSpace(w.Body.String()) != "[]" {
			t.Fatalf("empty list: %d %s", w.Code, w.Body.String())
		}
	}
	mux := discountTestMux(discountUseCaseStub{list: func(service.DiscountFilter) ([]model.Discount, error) {
		return []model.Discount{{DiscountID: 1}, {DiscountID: 2, ZoneID: sql.NullInt64{Int64: 2, Valid: true}}}, nil
	}})
	w := pricingRequest(mux, "GET", "/api/discounts?zone_id=2", "")
	var result []discountResponse
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 200 || len(result) != 2 || result[0].ZoneID != nil || result[1].ZoneID == nil {
		t.Fatalf("global and scoped response: %d %s", w.Code, w.Body.String())
	}
}

func TestDiscountPatchDistinguishesOmittedNullAndProvidedValues(t *testing.T) {
	for _, tc := range []struct {
		body  string
		check func(service.UpdateDiscountInput) bool
	}{
		{`{"discount_type":"fixed","value":20.29}`, func(i service.UpdateDiscountInput) bool {
			return i.DiscountType != nil && *i.DiscountType == "fixed" && i.Value != nil && *i.Value == "20.29" && !i.ZoneIDSet && !i.MaxDiscountAmountSet && !i.MinDurationMinutesSet && !i.ValidToSet && i.Name == nil
		}},
		{`{"zone_id":null,"max_discount_amount":null,"min_duration_minutes":null,"valid_to":null}`, func(i service.UpdateDiscountInput) bool {
			return i.ZoneIDSet && i.ZoneID == nil && i.MaxDiscountAmountSet && i.MaxDiscountAmount == nil && i.MinDurationMinutesSet && i.MinDurationMinutes == nil && i.ValidToSet && i.ValidTo == nil && i.ValidFrom == nil && i.IsActive == nil
		}},
		{`{"zone_id":2,"max_discount_amount":0.00,"min_duration_minutes":60,"valid_to":"2027-01-01T00:00:00Z"}`, func(i service.UpdateDiscountInput) bool {
			return i.ZoneIDSet && i.ZoneID != nil && *i.ZoneID == 2 && i.MaxDiscountAmountSet && i.MaxDiscountAmount != nil && *i.MaxDiscountAmount == "0.00" && i.MinDurationMinutesSet && i.MinDurationMinutes != nil && *i.MinDurationMinutes == 60 && i.ValidToSet && i.ValidTo != nil && i.ValidTo.Year() == 2027
		}},
		{`{"is_active":false}`, func(i service.UpdateDiscountInput) bool {
			return i.IsActive != nil && !*i.IsActive && !i.ZoneIDSet && !i.MaxDiscountAmountSet && !i.MinDurationMinutesSet && !i.ValidToSet && i.Value == nil
		}},
	} {
		mux := discountTestMux(discountUseCaseStub{update: func(id int64, input service.UpdateDiscountInput) (*model.Discount, error) {
			if id != 9 || !tc.check(input) {
				t.Fatalf("PATCH input: id=%d %+v", id, input)
			}
			return &model.Discount{DiscountID: id}, nil
		}})
		w := pricingRequest(mux, "PATCH", "/api/discounts/9", tc.body)
		if w.Code != 200 {
			t.Fatalf("PATCH: %d %s", w.Code, w.Body.String())
		}
	}
}

func TestDiscountDeleteReturnsNoContent(t *testing.T) {
	mux := discountTestMux(discountUseCaseStub{delete: func(id int64) error {
		if id != 9 {
			t.Fatalf("wrong ID: %d", id)
		}
		return nil
	}})
	w := pricingRequest(mux, "DELETE", "/api/discounts/9", "")
	if w.Code != 204 || w.Body.Len() != 0 {
		t.Fatalf("DELETE: %d %s", w.Code, w.Body.String())
	}
}

func TestDiscountInvalidJSONDatesAndQueriesNeverReachService(t *testing.T) {
	mux := discountTestMux(discountUseCaseStub{})
	valid := `{"name":"VIP","code":"VIP20","discount_type":"percent","value":20,"valid_from":"2026-11-16T12:00:00Z"}`
	for _, body := range []string{"", "null", "[]", "{", valid + " {}", `{}`, `{"name":"VIP"}`, strings.Replace(valid, `20,`, `"20",`, 1),
		strings.Replace(valid, `20,`, `true,`, 1), strings.Replace(valid, `20,`, `null,`, 1), strings.Replace(valid, `"VIP"`, `null`, 1),
		strings.Replace(valid, `"2026-11-16T12:00:00Z"`, `null`, 1), strings.Replace(valid, `2026-11-16T12:00:00Z`, `2026-11-16T12:00:00`, 1),
		strings.Replace(valid, `2026-11-16T12:00:00Z`, `2026-11-31T12:00:00Z`, 1),
		strings.TrimSuffix(valid, "}") + `,"zone_id":"2"}`, strings.TrimSuffix(valid, "}") + `,"max_discount_amount":"200"}`,
		strings.TrimSuffix(valid, "}") + `,"min_duration_minutes":1.5}`, strings.TrimSuffix(valid, "}") + `,"valid_to":"not a date"}`,
		strings.TrimSuffix(valid, "}") + `,"unknown":true}`, `{"name":"` + strings.Repeat("x", 1<<20) + `"}`} {
		if w := pricingRequest(mux, "POST", "/api/discounts", body); w.Code != 400 {
			t.Fatalf("invalid POST length %d: %d %s", len(body), w.Code, w.Body.String())
		}
	}
	for _, body := range []string{`{}`, `{"name":null}`, `{"code":null}`, `{"discount_type":null}`, `{"value":null}`, `{"valid_from":null}`, `{"is_active":null}`,
		`{"value":"20"}`, `{"max_discount_amount":true}`, `{"zone_id":"2"}`, `{"min_duration_minutes":"60"}`, `{"valid_to":"2026-11-16T12:00:00"}`, `{"unknown":1}`} {
		if w := pricingRequest(mux, "PATCH", "/api/discounts/9", body); w.Code != 400 {
			t.Fatalf("invalid PATCH %s: %d %s", body, w.Code, w.Body.String())
		}
	}
	for _, id := range []string{"0", "-1", "bad", "9223372036854775808"} {
		for _, method := range []string{"GET", "PATCH", "DELETE"} {
			if w := pricingRequest(mux, method, "/api/discounts/"+id, `{}`); w.Code != 400 {
				t.Fatalf("bad ID %s %s: %d", method, id, w.Code)
			}
		}
	}
	for _, query := range []string{"?limit=0", "?limit=101", "?limit=1&limit=2", "?offset=-1", "?offset=", "?zone_id=0", "?zone_id=", "?zone_id=2&zone_id=3", "?is_active=1", "?is_active=TRUE", "?is_active=true&is_active=false", "?discount_type=", "?discount_type=other", "?discount_type=percent&discount_type=fixed"} {
		if w := pricingRequest(mux, "GET", "/api/discounts"+query, ""); w.Code != 400 {
			t.Fatalf("bad query %s: %d", query, w.Code)
		}
	}
}

func TestDiscountServiceErrorsHaveExpectedPublicStatus(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want int
	}{
		{service.ErrInvalidDiscountID, 400}, {service.ErrInvalidPagination, 400}, {service.ErrInvalidDiscountFilter, 400},
		{service.ErrInvalidDiscountData, 422}, {service.ErrDiscountNotFound, 404}, {service.ErrZoneNotFound, 404},
		{service.ErrDiscountCodeTaken, 409}, {service.ErrDiscountHasRelations, 409}, {service.ErrDiscountStateConflict, 409},
		{errors.New("private SQL and password"), 500},
	} {
		for _, method := range []string{"POST", "GET", "PATCH", "DELETE", "LIST"} {
			t.Run(fmt.Sprintf("%s/%d/%v", method, tc.want, tc.err), func(t *testing.T) {
				mux := discountTestMux(discountUseCaseStub{
					create: func(service.CreateDiscountInput) (*model.Discount, error) { return nil, tc.err },
					get:    func(int64) (*model.Discount, error) { return nil, tc.err },
					list:   func(service.DiscountFilter) ([]model.Discount, error) { return nil, tc.err },
					update: func(int64, service.UpdateDiscountInput) (*model.Discount, error) { return nil, tc.err },
					delete: func(int64) error { return tc.err },
				})
				path, body, verb := "/api/discounts/9", `{"value":20}`, method
				if method == "POST" {
					path, body = "/api/discounts", `{"name":"VIP","code":"VIP20","discount_type":"percent","value":20,"valid_from":"2026-11-16T00:00:00Z"}`
				}
				if method == "LIST" {
					path, body, verb = "/api/discounts", "", "GET"
				}
				w := pricingRequest(mux, verb, path, body)
				if w.Code != tc.want || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") ||
					(tc.want == 500 && (strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), "password"))) {
					t.Fatalf("service error: %d %s", w.Code, w.Body.String())
				}
			})
		}
	}
}

func TestDiscountUnsupportedMethodsHaveAllowAndJSON(t *testing.T) {
	mux := discountTestMux(discountUseCaseStub{})
	for _, tc := range []struct{ path, method, allow string }{
		{"/api/discounts", "PUT", "GET, HEAD, POST"}, {"/api/discounts/9", "POST", "DELETE, GET, HEAD, PATCH"},
		{"/api/discounts", "OPTIONS", "GET, HEAD, POST"},
	} {
		w := pricingRequest(mux, tc.method, tc.path, "")
		if w.Code != 405 || w.Header().Get("Allow") != tc.allow || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
			t.Fatalf("unsupported method: %d %v %s", w.Code, w.Header(), w.Body.String())
		}
	}
}

func TestDiscountTimestampsRequireStrictRFC3339Offsets(t *testing.T) {
	mux := discountTestMux(discountUseCaseStub{
		create: func(input service.CreateDiscountInput) (*model.Discount, error) {
			return &model.Discount{DiscountID: 9, ValidFrom: input.ValidFrom}, nil
		},
		update: func(int64, service.UpdateDiscountInput) (*model.Discount, error) {
			return &model.Discount{DiscountID: 9}, nil
		},
	})
	for _, stamp := range []string{"2026-11-16T12:00:00+24:00", "2026-11-16T12:00:00+02:60", "2026-11-16T12:00:00,5Z", "2026-11-16T1:00:00Z", "2026-11-16T12:00:00"} {
		body := fmt.Sprintf(`{"name":"Test","code":"TEST","discount_type":"percent","value":20,"valid_from":%q}`, stamp)
		if w := pricingRequest(mux, "POST", "/api/discounts", body); w.Code != 400 {
			t.Errorf("invalid timestamp %q accepted: %d", stamp, w.Code)
		}
		body = fmt.Sprintf(`{"valid_to":%q}`, stamp)
		if w := pricingRequest(mux, "PATCH", "/api/discounts/9", body); w.Code != 400 {
			t.Errorf("invalid expiry %q accepted: %d", stamp, w.Code)
		}
	}
	for _, stamp := range []string{"2026-11-16T12:00:00Z", "2026-11-16T12:00:00.123456789+03:00", "2026-11-16T12:00:00-05:30"} {
		body := fmt.Sprintf(`{"name":"Test","code":"TEST","discount_type":"percent","value":20,"valid_from":%q}`, stamp)
		if w := pricingRequest(mux, "POST", "/api/discounts", body); w.Code != 201 {
			t.Errorf("valid timestamp %q rejected: %d", stamp, w.Code)
		}
	}
}

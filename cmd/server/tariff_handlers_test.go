package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"myproject/internal/database"
	"myproject/internal/di"
	"myproject/internal/model"
	"myproject/internal/service"
)

type tariffUseCaseStub struct {
	create func(service.CreateTariffInput) (*model.Tariff, error)
	get    func(int64) (*model.Tariff, error)
	list   func(service.TariffFilter) ([]model.Tariff, error)
	update func(int64, service.UpdateTariffInput) (*model.Tariff, error)
	delete func(int64) error
}

func (s tariffUseCaseStub) CreateTariff(_ context.Context, _ database.DB, input service.CreateTariffInput) (*model.Tariff, error) {
	return s.create(input)
}
func (s tariffUseCaseStub) GetTariff(_ context.Context, _ database.DB, id int64) (*model.Tariff, error) {
	return s.get(id)
}
func (s tariffUseCaseStub) ListTariffs(_ context.Context, _ database.DB, filter service.TariffFilter) ([]model.Tariff, error) {
	return s.list(filter)
}
func (s tariffUseCaseStub) UpdateTariff(_ context.Context, _ database.DB, id int64, input service.UpdateTariffInput) (*model.Tariff, error) {
	return s.update(id, input)
}
func (s tariffUseCaseStub) DeleteTariff(_ context.Context, _ database.DB, id int64) error {
	return s.delete(id)
}

func tariffTestMux(stub tariffUseCaseStub) *http.ServeMux {
	return newServerMux(&di.Container{TariffUseCase: stub})
}

func pricingRequest(mux *http.ServeMux, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	return w
}

func TestTariffCreatePreservesMoneyAndOptionalFalse(t *testing.T) {
	for _, explicitFalse := range []bool{false, true} {
		mux := tariffTestMux(tariffUseCaseStub{create: func(input service.CreateTariffInput) (*model.Tariff, error) {
			if input.ZoneID != 2 || input.Name != "Hour" || input.DurationMinutes != 60 || input.Price != "150.00" ||
				(input.IsActive != nil) != explicitFalse || (input.IsActive != nil && *input.IsActive) {
				t.Fatalf("incorrect create input: %+v", input)
			}
			return &model.Tariff{TariffID: 7, ZoneID: input.ZoneID, Name: input.Name, DurationMinutes: 60, Price: 150, IsActive: !explicitFalse}, nil
		}})
		body := `{"zone_id":2,"name":"Hour","duration_minutes":60,"price":150.00`
		if explicitFalse {
			body += `,"is_active":false`
		}
		w := pricingRequest(mux, "POST", "/api/tariffs", body+`}`)
		var result tariffResponse
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 201 ||
			w.Header().Get("Location") != "/api/tariffs/7" || result.TariffID != 7 || result.IsActive == explicitFalse ||
			!strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
			t.Fatalf("creation: %d %v %s", w.Code, w.Header(), w.Body.String())
		}
	}
	// The service must see the original excess precision, rather than float64's
	// rounded value of 1, so it can reject invalid monetary input.
	mux := tariffTestMux(tariffUseCaseStub{create: func(input service.CreateTariffInput) (*model.Tariff, error) {
		if input.Price != "1.00000000000000001" {
			t.Fatalf("lost monetary precision: %q", input.Price)
		}
		return nil, service.ErrInvalidTariffData
	}})
	w := pricingRequest(mux, "POST", "/api/tariffs", `{"zone_id":2,"name":"Hour","duration_minutes":60,"price":1.00000000000000001}`)
	if w.Code != 422 {
		t.Fatalf("excess precision status: %d %s", w.Code, w.Body.String())
	}
}

func TestTariffGetReturnsPublicDTOAndNullableTimestamp(t *testing.T) {
	stamp := time.Date(2026, time.November, 16, 12, 0, 0, 0, time.UTC)
	for _, valid := range []bool{false, true} {
		mux := tariffTestMux(tariffUseCaseStub{get: func(id int64) (*model.Tariff, error) {
			if id != 7 {
				t.Fatalf("wrong ID: %d", id)
			}
			return &model.Tariff{TariffID: id, ZoneID: 2, Name: "Hour", DurationMinutes: 60, Price: 150.29,
				CreatedAt: stamp, UpdatedAt: sql.NullTime{Time: stamp, Valid: valid}}, nil
		}})
		w := pricingRequest(mux, "GET", "/api/tariffs/7", "")
		var result map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 200 || len(result) != 8 ||
			result["price"] != 150.29 || result["tariff_id"] != float64(7) || result["created_at"] != stamp.Format(time.RFC3339) ||
			(valid && result["updated_at"] != stamp.Format(time.RFC3339)) || (!valid && result["updated_at"] != nil) {
			t.Fatalf("GET DTO: %d %s", w.Code, w.Body.String())
		}
	}
}

func TestTariffListPassesFiltersAndProducesEmptyArray(t *testing.T) {
	for _, tc := range []struct {
		query         string
		limit, offset int
		zone          int64
		active        *bool
	}{
		{"", 50, 0, 0, nil}, {"?limit=1&offset=2", 1, 2, 0, nil},
		{"?zone_id=2&is_active=false&limit=100", 100, 0, 2, pricingBool(false)},
		{"?is_active=true", 50, 0, 0, pricingBool(true)},
	} {
		mux := tariffTestMux(tariffUseCaseStub{list: func(filter service.TariffFilter) ([]model.Tariff, error) {
			if filter.Limit != tc.limit || filter.Offset != tc.offset || (filter.ZoneID == nil) != (tc.zone == 0) ||
				(filter.ZoneID != nil && *filter.ZoneID != tc.zone) || (filter.IsActive == nil) != (tc.active == nil) ||
				(filter.IsActive != nil && *filter.IsActive != *tc.active) {
				t.Fatalf("wrong filter: %+v", filter)
			}
			return nil, nil
		}})
		w := pricingRequest(mux, "GET", "/api/tariffs"+tc.query, "")
		if w.Code != 200 || strings.TrimSpace(w.Body.String()) != "[]" {
			t.Fatalf("empty list: %d %s", w.Code, w.Body.String())
		}
	}
	mux := tariffTestMux(tariffUseCaseStub{list: func(service.TariffFilter) ([]model.Tariff, error) {
		return []model.Tariff{{TariffID: 1, IsActive: true}, {TariffID: 2, IsActive: false}}, nil
	}})
	w := pricingRequest(mux, "GET", "/api/tariffs", "")
	var result []tariffResponse
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 200 || len(result) != 2 || result[1].IsActive {
		t.Fatalf("all activity states: %d %s", w.Code, w.Body.String())
	}
}

func pricingBool(value bool) *bool { return &value }

func TestTariffPatchPreservesOmittedFieldsAndExactMoney(t *testing.T) {
	for _, tc := range []struct {
		body  string
		check func(service.UpdateTariffInput) bool
	}{
		{`{"price":200.29}`, func(i service.UpdateTariffInput) bool {
			return i.Price != nil && *i.Price == "200.29" && i.Name == nil && i.ZoneID == nil && i.DurationMinutes == nil && i.IsActive == nil
		}},
		{`{"is_active":false}`, func(i service.UpdateTariffInput) bool {
			return i.IsActive != nil && !*i.IsActive && i.Price == nil && i.ZoneID == nil
		}},
		{`{"name":"New","zone_id":3,"duration_minutes":120}`, func(i service.UpdateTariffInput) bool {
			return i.Name != nil && *i.Name == "New" && i.ZoneID != nil && *i.ZoneID == 3 && i.DurationMinutes != nil && *i.DurationMinutes == 120 && i.Price == nil
		}},
	} {
		mux := tariffTestMux(tariffUseCaseStub{update: func(id int64, input service.UpdateTariffInput) (*model.Tariff, error) {
			if id != 7 || !tc.check(input) {
				t.Fatalf("PATCH input: id=%d %+v", id, input)
			}
			return &model.Tariff{TariffID: 7}, nil
		}})
		w := pricingRequest(mux, "PATCH", "/api/tariffs/7", tc.body)
		if w.Code != 200 {
			t.Fatalf("PATCH: %d %s", w.Code, w.Body.String())
		}
	}
}

func TestTariffDeleteReturnsNoContent(t *testing.T) {
	mux := tariffTestMux(tariffUseCaseStub{delete: func(id int64) error {
		if id != 7 {
			t.Fatalf("wrong ID: %d", id)
		}
		return nil
	}})
	w := pricingRequest(mux, "DELETE", "/api/tariffs/7", "")
	if w.Code != 204 || w.Body.Len() != 0 {
		t.Fatalf("DELETE: %d %s", w.Code, w.Body.String())
	}
}

func TestTariffBadJSONAndParametersNeverReachService(t *testing.T) {
	mux := tariffTestMux(tariffUseCaseStub{})
	valid := `{"zone_id":2,"name":"Hour","duration_minutes":60,"price":150}`
	for _, body := range []string{"", "null", "[]", "{", valid + " {}", `{}`, `{"zone_id":2}`, strings.Replace(valid, `150`, `"150"`, 1),
		strings.Replace(valid, `150`, `true`, 1), strings.Replace(valid, `150`, `{}`, 1), strings.Replace(valid, `150`, `null`, 1),
		strings.Replace(valid, `60`, `1.5`, 1), strings.Replace(valid, `"Hour"`, `null`, 1), strings.TrimSuffix(valid, "}") + `,"unknown":1}`,
		`{"zone_id":2,"name":"` + strings.Repeat("x", 1<<20) + `","duration_minutes":60,"price":150}`} {
		w := pricingRequest(mux, "POST", "/api/tariffs", body)
		if w.Code != 400 {
			t.Fatalf("bad create length %d: %d %s", len(body), w.Code, w.Body.String())
		}
	}
	for _, body := range []string{`{}`, `{"price":null}`, `{"is_active":null}`, `{"name":null}`, `{"zone_id":null}`, `{"duration_minutes":null}`, `{"price":"150"}`, `{"unknown":1}`} {
		if w := pricingRequest(mux, "PATCH", "/api/tariffs/7", body); w.Code != 400 {
			t.Fatalf("bad PATCH %s: %d", body, w.Code)
		}
	}
	for _, id := range []string{"0", "-1", "bad", "9223372036854775808"} {
		for _, method := range []string{"GET", "PATCH", "DELETE"} {
			if w := pricingRequest(mux, method, "/api/tariffs/"+id, `{}`); w.Code != 400 {
				t.Fatalf("bad ID %s %s: %d", method, id, w.Code)
			}
		}
	}
	for _, query := range []string{"?limit=0", "?limit=101", "?limit=bad", "?limit=1&limit=2", "?offset=-1", "?offset=", "?offset=0&offset=1", "?zone_id=0", "?zone_id=bad", "?zone_id=", "?zone_id=2&zone_id=3", "?is_active=", "?is_active=1", "?is_active=TRUE", "?is_active=false&is_active=true"} {
		if w := pricingRequest(mux, "GET", "/api/tariffs"+query, ""); w.Code != 400 {
			t.Fatalf("bad query %s: %d", query, w.Code)
		}
	}
}

func TestTariffServiceErrorsHaveExpectedPublicStatus(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want int
	}{
		{service.ErrInvalidTariffID, 400}, {service.ErrInvalidPagination, 400}, {service.ErrInvalidTariffFilter, 400},
		{service.ErrInvalidTariffData, 422}, {service.ErrTariffNotFound, 404}, {service.ErrZoneNotFound, 404},
		{service.ErrTariffTaken, 409}, {service.ErrTariffHasRelations, 409}, {service.ErrTariffStateConflict, 409},
		{errors.New("private SQL and password"), 500},
	} {
		for _, method := range []string{"POST", "GET", "PATCH", "DELETE", "LIST"} {
			t.Run(fmt.Sprintf("%s/%d/%v", method, tc.want, tc.err), func(t *testing.T) {
				mux := tariffTestMux(tariffUseCaseStub{
					create: func(service.CreateTariffInput) (*model.Tariff, error) { return nil, tc.err },
					get:    func(int64) (*model.Tariff, error) { return nil, tc.err },
					list:   func(service.TariffFilter) ([]model.Tariff, error) { return nil, tc.err },
					update: func(int64, service.UpdateTariffInput) (*model.Tariff, error) { return nil, tc.err },
					delete: func(int64) error { return tc.err },
				})
				path, body, verb := "/api/tariffs/7", `{"price":150}`, method
				if method == "POST" {
					path, body = "/api/tariffs", `{"zone_id":2,"name":"Hour","duration_minutes":60,"price":150}`
				}
				if method == "LIST" {
					path, body, verb = "/api/tariffs", "", "GET"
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

func TestTariffUnsupportedMethodsHaveAllowAndJSON(t *testing.T) {
	mux := tariffTestMux(tariffUseCaseStub{})
	for _, tc := range []struct{ path, method, allow string }{
		{"/api/tariffs", "PUT", "GET, HEAD, POST"}, {"/api/tariffs/7", "POST", "DELETE, GET, HEAD, PATCH"},
		{"/api/tariffs", "OPTIONS", "GET, HEAD, POST"},
	} {
		w := pricingRequest(mux, tc.method, tc.path, "")
		if w.Code != 405 || w.Header().Get("Allow") != tc.allow || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
			t.Fatalf("unsupported method: %d %v %s", w.Code, w.Header(), w.Body.String())
		}
	}
}

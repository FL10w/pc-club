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

type zoneUseCaseStub struct {
	create func(service.CreateZoneInput) (*model.Zone, error)
	list   func(int, int) ([]model.Zone, error)
	get    func(int64) (*model.Zone, error)
	update func(int64, service.UpdateZoneInput) (*model.Zone, error)
	delete func(int64) error
}

func (s zoneUseCaseStub) CreateZone(_ context.Context, _ database.DB, input service.CreateZoneInput) (*model.Zone, error) {
	return s.create(input)
}
func (s zoneUseCaseStub) ListZones(_ context.Context, _ database.DB, limit, offset int) ([]model.Zone, error) {
	return s.list(limit, offset)
}
func (s zoneUseCaseStub) GetZone(_ context.Context, _ database.DB, id int64) (*model.Zone, error) {
	return s.get(id)
}
func (s zoneUseCaseStub) UpdateZone(_ context.Context, _ database.DB, id int64, input service.UpdateZoneInput) (*model.Zone, error) {
	return s.update(id, input)
}
func (s zoneUseCaseStub) DeleteZone(_ context.Context, _ database.DB, id int64) error {
	return s.delete(id)
}

func zoneTestMux(stub zoneUseCaseStub) *http.ServeMux {
	return newServerMux(&di.Container{ZoneUseCase: stub})
}

func zoneRequest(mux *http.ServeMux, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	return w
}

func TestZoneCreatePreservesDefaultsAndReturnsLocation(t *testing.T) {
	for _, tc := range []struct {
		name, body  string
		inactive    bool
		description *string
	}{
		{name: "defaults", body: `{"name":"VIP-зал"}`},
		{name: "explicit null", body: `{"name":"VIP-зал","description":null}`},
		{name: "inactive", body: `{"name":"VIP-зал","is_active":false}`, inactive: true},
		{name: "description", body: `{"name":"VIP-зал","description":"Fast PCs"}`, description: zoneString("Fast PCs")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := zoneTestMux(zoneUseCaseStub{create: func(input service.CreateZoneInput) (*model.Zone, error) {
				if input.Name != "VIP-зал" || (input.IsActive == nil) != !tc.inactive ||
					(input.IsActive != nil && *input.IsActive) {
					t.Fatalf("creation defaults changed before service: %+v", input)
				}
				if (input.Description == nil) != (tc.description == nil) ||
					(input.Description != nil && *input.Description != *tc.description) {
					t.Fatalf("description changed: %+v", input.Description)
				}
				zone := &model.Zone{ZoneID: 7, Name: input.Name, IsActive: !tc.inactive}
				if input.Description != nil {
					zone.Description = sql.NullString{String: *input.Description, Valid: true}
				}
				return zone, nil
			}})
			w := zoneRequest(mux, http.MethodPost, "/api/zones", tc.body)
			if w.Code != http.StatusCreated || w.Header().Get("Location") != "/api/zones/7" {
				t.Fatalf("wrong create result: %d %s %v", w.Code, w.Body.String(), w.Header())
			}
			var result zoneResponse
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.ZoneID != 7 || result.Name != "VIP-зал" || result.IsActive == tc.inactive {
				t.Fatalf("unexpected JSON: %s", w.Body.String())
			}
		})
	}
}

func TestZoneGetReturnsPublicFieldsAndJSONNulls(t *testing.T) {
	stamp := time.Date(2026, time.November, 16, 0, 0, 0, 0, time.UTC)
	for _, valid := range []bool{false, true} {
		mux := zoneTestMux(zoneUseCaseStub{get: func(id int64) (*model.Zone, error) {
			if id != 7 {
				t.Fatalf("wrong zone ID: %d", id)
			}
			return &model.Zone{
				ZoneID: 7, Name: "VIP", IsActive: false, CreatedAt: stamp,
				Description: sql.NullString{String: "Description", Valid: valid},
				UpdatedAt:   sql.NullTime{Time: stamp, Valid: valid},
			}, nil
		}})
		w := zoneRequest(mux, http.MethodGet, "/api/zones/7", "")
		var result map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != http.StatusOK || len(result) != 6 ||
			result["zone_id"] != float64(7) || result["is_active"] != false || result["created_at"] != stamp.Format(time.RFC3339) {
			t.Fatalf("wrong public zone response: %d %s", w.Code, w.Body.String())
		}
		if valid && (result["description"] != "Description" || result["updated_at"] != stamp.Format(time.RFC3339)) {
			t.Fatalf("nullable fields must be scalars: %s", w.Body.String())
		}
		if !valid && (result["description"] != nil || result["updated_at"] != nil) {
			t.Fatalf("absent values must be JSON null: %s", w.Body.String())
		}
	}
}

func TestZoneListPaginationAndEmptyArray(t *testing.T) {
	for _, tc := range []struct {
		query         string
		limit, offset int
	}{
		{"", 50, 0}, {"?limit=1&offset=2", 1, 2}, {"?limit=100", 100, 0},
	} {
		mux := zoneTestMux(zoneUseCaseStub{list: func(limit, offset int) ([]model.Zone, error) {
			if limit != tc.limit || offset != tc.offset {
				t.Fatalf("wrong pagination: %d/%d", limit, offset)
			}
			return nil, nil
		}})
		w := zoneRequest(mux, http.MethodGet, "/api/zones"+tc.query, "")
		if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "[]" {
			t.Fatalf("empty list must be []: %d %s", w.Code, w.Body.String())
		}
	}
	mux := zoneTestMux(zoneUseCaseStub{list: func(int, int) ([]model.Zone, error) {
		return []model.Zone{{ZoneID: 1, Name: "General"}, {ZoneID: 2, Name: "VIP"}}, nil
	}})
	w := zoneRequest(mux, http.MethodGet, "/api/zones", "")
	var zones []zoneResponse
	if err := json.Unmarshal(w.Body.Bytes(), &zones); err != nil || w.Code != http.StatusOK || len(zones) != 2 || zones[0].ZoneID != 1 || zones[1].ZoneID != 2 {
		t.Fatalf("wrong list: %d %s", w.Code, w.Body.String())
	}
}

func TestZonePatchDistinguishesOmittedNullAndFalse(t *testing.T) {
	for _, tc := range []struct {
		body  string
		check func(service.UpdateZoneInput) bool
	}{
		{`{"name":"Tournament"}`, func(input service.UpdateZoneInput) bool {
			return input.Name != nil && *input.Name == "Tournament" && !input.DescriptionSet && input.Description == nil && input.IsActive == nil
		}},
		{`{"is_active":false}`, func(input service.UpdateZoneInput) bool {
			return input.IsActive != nil && !*input.IsActive && input.Name == nil && !input.DescriptionSet
		}},
		{`{"description":null}`, func(input service.UpdateZoneInput) bool {
			return input.DescriptionSet && input.Description == nil && input.Name == nil && input.IsActive == nil
		}},
		{`{"description":"Updated"}`, func(input service.UpdateZoneInput) bool {
			return input.DescriptionSet && input.Description != nil && *input.Description == "Updated" && input.Name == nil && input.IsActive == nil
		}},
		{`{"description":""}`, func(input service.UpdateZoneInput) bool {
			return input.DescriptionSet && input.Description != nil && *input.Description == ""
		}},
	} {
		mux := zoneTestMux(zoneUseCaseStub{update: func(id int64, input service.UpdateZoneInput) (*model.Zone, error) {
			if id != 7 || !tc.check(input) {
				t.Fatalf("partial PATCH fields changed: %+v", input)
			}
			return &model.Zone{ZoneID: 7, Name: "Updated"}, nil
		}})
		w := zoneRequest(mux, http.MethodPatch, "/api/zones/7", tc.body)
		if w.Code != http.StatusOK {
			t.Fatalf("PATCH %s: %d %s", tc.body, w.Code, w.Body.String())
		}
	}
}

func TestZoneDeleteReturnsNoContent(t *testing.T) {
	mux := zoneTestMux(zoneUseCaseStub{delete: func(id int64) error {
		if id != 7 {
			t.Fatalf("wrong delete ID: %d", id)
		}
		return nil
	}})
	w := zoneRequest(mux, http.MethodDelete, "/api/zones/7", "")
	if w.Code != http.StatusNoContent || w.Body.Len() != 0 {
		t.Fatalf("DELETE must return empty 204: %d %s", w.Code, w.Body.String())
	}
}

func TestZoneInvalidInputsNeverReachService(t *testing.T) {
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/zones/0", ""},
		{http.MethodGet, "/api/zones/-1", ""},
		{http.MethodPatch, "/api/zones/no", `{}`},
		{http.MethodDelete, "/api/zones/9223372036854775808", ""},
		{http.MethodGet, "/api/zones?limit=0", ""},
		{http.MethodGet, "/api/zones?limit=101", ""},
		{http.MethodGet, "/api/zones?limit=1.5", ""},
		{http.MethodGet, "/api/zones?limit=1&limit=2", ""},
		{http.MethodGet, "/api/zones?offset=-1", ""},
		{http.MethodGet, "/api/zones?offset=abc", ""},
		{http.MethodGet, "/api/zones?offset=0&offset=1", ""},
		{http.MethodPost, "/api/zones", ""},
		{http.MethodPost, "/api/zones", `null`},
		{http.MethodPost, "/api/zones", `[]`},
		{http.MethodPost, "/api/zones", `{"name":`},
		{http.MethodPost, "/api/zones", `{"name":"VIP"} {}`},
		{http.MethodPost, "/api/zones", `{"name":"VIP"} trailing`},
		{http.MethodPost, "/api/zones", `{"name":null}`},
		{http.MethodPost, "/api/zones", `{"name":1}`},
		{http.MethodPost, "/api/zones", `{"name":"VIP","description":1}`},
		{http.MethodPost, "/api/zones", `{"name":"VIP","is_active":null}`},
		{http.MethodPost, "/api/zones", `{"name":"VIP","is_active":"false"}`},
		{http.MethodPost, "/api/zones", `{"name":"VIP","zone_id":4}`},
		{http.MethodPatch, "/api/zones/7", `{}`},
		{http.MethodPatch, "/api/zones/7", `{"name":null}`},
		{http.MethodPatch, "/api/zones/7", `{"description":false}`},
		{http.MethodPatch, "/api/zones/7", `{"description":[]}`},
		{http.MethodPatch, "/api/zones/7", `{"description":{}}`},
		{http.MethodPatch, "/api/zones/7", `{"is_active":null}`},
		{http.MethodPatch, "/api/zones/7", `{"updated_at":"2026-01-01"}`},
		{http.MethodPatch, "/api/zones/7", `{"Description":null}`},
		{http.MethodPost, "/api/zones", `{"name":"VIP","description":"` + strings.Repeat("x", 1<<20) + `"}`},
	} {
		w := zoneRequest(zoneTestMux(zoneUseCaseStub{}), tc.method, tc.path, tc.body)
		if w.Code != http.StatusBadRequest || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
			t.Fatalf("%s %s: expected JSON 400, got %d %s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
}

func TestZoneValidationAndServiceErrorsHavePublicStatuses(t *testing.T) {
	for _, body := range []string{`{}`, `{"name":""}`, `{"name":"   "}`, `{"name":"` + strings.Repeat("я", 81) + `"}`} {
		mux := zoneTestMux(zoneUseCaseStub{create: func(service.CreateZoneInput) (*model.Zone, error) {
			return nil, service.ErrInvalidZoneData
		}})
		w := zoneRequest(mux, http.MethodPost, "/api/zones", body)
		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("expected business validation 422, got %d %s", w.Code, w.Body.String())
		}
	}
	for _, tc := range []struct {
		err  error
		want int
	}{
		{service.ErrInvalidZoneID, http.StatusBadRequest},
		{service.ErrInvalidPagination, http.StatusBadRequest},
		{service.ErrInvalidZoneData, http.StatusUnprocessableEntity},
		{service.ErrZoneNotFound, http.StatusNotFound},
		{service.ErrZoneNameTaken, http.StatusConflict},
		{service.ErrZoneHasRelations, http.StatusConflict},
		{errors.New("private SQL table/password details"), http.StatusInternalServerError},
	} {
		for _, method := range []string{http.MethodPost, http.MethodGet, http.MethodPatch, http.MethodDelete} {
			t.Run(fmt.Sprintf("%s/%d", method, tc.want), func(t *testing.T) {
				mux := zoneTestMux(zoneUseCaseStub{
					create: func(service.CreateZoneInput) (*model.Zone, error) { return nil, tc.err },
					get:    func(int64) (*model.Zone, error) { return nil, tc.err },
					update: func(int64, service.UpdateZoneInput) (*model.Zone, error) { return nil, tc.err },
					delete: func(int64) error { return tc.err },
				})
				path, body := "/api/zones/7", `{"name":"VIP"}`
				if method == http.MethodPost {
					path = "/api/zones"
				}
				w := zoneRequest(mux, method, path, body)
				if w.Code != tc.want || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
					t.Fatalf("error %v: %d %s", tc.err, w.Code, w.Body.String())
				}
				if strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), "password") {
					t.Fatalf("internal error leaked: %s", w.Body.String())
				}
			})
		}
	}
}

func TestZoneUnsupportedMethodsHaveAllowAndJSON(t *testing.T) {
	for _, tc := range []struct{ method, path, allow string }{
		{http.MethodPut, "/api/zones/7", "DELETE, GET, HEAD, PATCH"},
		{http.MethodPost, "/api/zones/7", "DELETE, GET, HEAD, PATCH"},
		{http.MethodOptions, "/api/zones/7", "DELETE, GET, HEAD, PATCH"},
		{http.MethodDelete, "/api/zones", "GET, HEAD, POST"},
		{http.MethodPatch, "/api/zones", "GET, HEAD, POST"},
	} {
		w := zoneRequest(zoneTestMux(zoneUseCaseStub{}), tc.method, tc.path, "")
		if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != tc.allow ||
			!strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
			t.Fatalf("%s %s: %d Allow=%q %s", tc.method, tc.path, w.Code, w.Header().Get("Allow"), w.Body.String())
		}
	}
}

func zoneString(value string) *string { return &value }

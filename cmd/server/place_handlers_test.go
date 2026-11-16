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

type placeUseCaseStub struct {
	create func(service.CreatePlaceInput) (*model.Place, error)
	get    func(int64) (*model.Place, error)
	list   func(service.PlaceFilter) ([]model.Place, error)
	update func(int64, service.UpdatePlaceInput) (*model.Place, error)
	delete func(int64) error
}

func (s placeUseCaseStub) CreatePlace(_ context.Context, _ database.DB, input service.CreatePlaceInput) (*model.Place, error) {
	return s.create(input)
}
func (s placeUseCaseStub) GetPlace(_ context.Context, _ database.DB, id int64) (*model.Place, error) {
	return s.get(id)
}
func (s placeUseCaseStub) ListPlaces(_ context.Context, _ database.DB, filter service.PlaceFilter) ([]model.Place, error) {
	return s.list(filter)
}
func (s placeUseCaseStub) UpdatePlace(_ context.Context, _ database.DB, id int64, input service.UpdatePlaceInput) (*model.Place, error) {
	return s.update(id, input)
}
func (s placeUseCaseStub) DeletePlace(_ context.Context, _ database.DB, id int64) error {
	return s.delete(id)
}

func placeTestMux(stub placeUseCaseStub) *http.ServeMux {
	return newServerMux(&di.Container{PlaceUseCase: stub})
}

func placeRequest(mux *http.ServeMux, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	return w
}

func TestPlaceCreatePreservesDefaultStatusAndReturnsObjectAndLocation(t *testing.T) {
	for _, status := range []string{"", "active", "maintenance", "retired"} {
		t.Run("status="+status, func(t *testing.T) {
			body := `{"zone_id":3,"place_number":5}`
			if status != "" {
				body = fmt.Sprintf(`{"zone_id":3,"place_number":5,"status":%q}`, status)
			}
			mux := placeTestMux(placeUseCaseStub{create: func(input service.CreatePlaceInput) (*model.Place, error) {
				if input.ZoneID != 3 || input.PlaceNumber != 5 || (input.Status == nil) != (status == "") ||
					(input.Status != nil && *input.Status != status) {
					t.Fatalf("creation input changed: %+v", input)
				}
				storedStatus := status
				if storedStatus == "" {
					storedStatus = "active"
				}
				return &model.Place{PlaceID: 12, ZoneID: 3, PlaceNumber: 5, Status: storedStatus}, nil
			}})
			w := placeRequest(mux, http.MethodPost, "/api/places", body)
			var result placeResponse
			if w.Code != http.StatusCreated || w.Header().Get("Location") != "/api/places/12" ||
				!strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
				t.Fatalf("wrong create response: %d %v %s", w.Code, w.Header(), w.Body.String())
			}
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.PlaceID != 12 || result.ZoneID != 3 ||
				result.PlaceNumber != 5 || (status == "" && result.Status != "active") || (status != "" && result.Status != status) {
				t.Fatalf("incorrect public place: %s", w.Body.String())
			}
		})
	}
}

func TestPlaceGetReturnsPublicFieldsAndNullableTimestamp(t *testing.T) {
	stamp := time.Date(2026, time.November, 16, 12, 0, 0, 0, time.UTC)
	for _, valid := range []bool{false, true} {
		mux := placeTestMux(placeUseCaseStub{get: func(id int64) (*model.Place, error) {
			if id != 12 {
				t.Fatalf("wrong place ID: %d", id)
			}
			return &model.Place{PlaceID: 12, ZoneID: 3, PlaceNumber: 5, Status: "maintenance", CreatedAt: stamp,
				UpdatedAt: sql.NullTime{Time: stamp, Valid: valid}}, nil
		}})
		w := placeRequest(mux, http.MethodGet, "/api/places/12", "")
		var result map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != http.StatusOK || len(result) != 6 ||
			result["place_id"] != float64(12) || result["zone_id"] != float64(3) || result["place_number"] != float64(5) ||
			result["status"] != "maintenance" || result["created_at"] != stamp.Format(time.RFC3339) {
			t.Fatalf("incorrect place JSON: %d %s", w.Code, w.Body.String())
		}
		if valid && result["updated_at"] != stamp.Format(time.RFC3339) || !valid && result["updated_at"] != nil {
			t.Fatalf("timestamp is not a JSON string/null: %s", w.Body.String())
		}
	}
}

func TestPlaceListPaginationFiltersAndEmptyArray(t *testing.T) {
	for _, tc := range []struct {
		query         string
		limit, offset int
		zoneID        int64
		status        string
	}{
		{"", 50, 0, 0, ""},
		{"?limit=1&offset=2", 1, 2, 0, ""},
		{"?limit=100&zone_id=3", 100, 0, 3, ""},
		{"?status=maintenance", 50, 0, 0, "maintenance"},
		{"?zone_id=3&status=retired&limit=10&offset=1", 10, 1, 3, "retired"},
	} {
		mux := placeTestMux(placeUseCaseStub{list: func(filter service.PlaceFilter) ([]model.Place, error) {
			if filter.Limit != tc.limit || filter.Offset != tc.offset ||
				(filter.ZoneID == nil) != (tc.zoneID == 0) || (filter.ZoneID != nil && *filter.ZoneID != tc.zoneID) ||
				(filter.Status == nil) != (tc.status == "") || (filter.Status != nil && *filter.Status != tc.status) {
				t.Fatalf("incorrect list arguments: %+v", filter)
			}
			return nil, nil
		}})
		w := placeRequest(mux, http.MethodGet, "/api/places"+tc.query, "")
		if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "[]" {
			t.Fatalf("empty list must be []: %d %s", w.Code, w.Body.String())
		}
	}
	mux := placeTestMux(placeUseCaseStub{list: func(service.PlaceFilter) ([]model.Place, error) {
		return []model.Place{{PlaceID: 1, ZoneID: 2, PlaceNumber: 7, Status: "active"}, {PlaceID: 3, ZoneID: 2, PlaceNumber: 8, Status: "retired"}}, nil
	}})
	w := placeRequest(mux, http.MethodGet, "/api/places", "")
	var places []placeResponse
	if err := json.Unmarshal(w.Body.Bytes(), &places); err != nil || w.Code != http.StatusOK || len(places) != 2 ||
		places[0].PlaceID != 1 || places[1].PlaceID != 3 {
		t.Fatalf("incorrect place list: %d %s", w.Code, w.Body.String())
	}
}

func TestPlacePatchPreservesFieldPresenceAndReturnsUpdatedPlace(t *testing.T) {
	for _, tc := range []struct {
		body  string
		check func(service.UpdatePlaceInput) bool
	}{
		{`{"status":"maintenance"}`, func(input service.UpdatePlaceInput) bool {
			return input.ZoneID == nil && input.PlaceNumber == nil && input.Status != nil && *input.Status == "maintenance"
		}},
		{`{"zone_id":4}`, func(input service.UpdatePlaceInput) bool {
			return input.ZoneID != nil && *input.ZoneID == 4 && input.PlaceNumber == nil && input.Status == nil
		}},
		{`{"place_number":8}`, func(input service.UpdatePlaceInput) bool {
			return input.ZoneID == nil && input.PlaceNumber != nil && *input.PlaceNumber == 8 && input.Status == nil
		}},
		{`{"zone_id":4,"place_number":8,"status":"retired"}`, func(input service.UpdatePlaceInput) bool {
			return input.ZoneID != nil && *input.ZoneID == 4 && input.PlaceNumber != nil && *input.PlaceNumber == 8 && input.Status != nil && *input.Status == "retired"
		}},
	} {
		mux := placeTestMux(placeUseCaseStub{update: func(id int64, input service.UpdatePlaceInput) (*model.Place, error) {
			if id != 12 || !tc.check(input) {
				t.Fatalf("PATCH field presence changed: id=%d input=%+v", id, input)
			}
			return &model.Place{PlaceID: 12, ZoneID: 4, PlaceNumber: 8, Status: "retired"}, nil
		}})
		w := placeRequest(mux, http.MethodPatch, "/api/places/12", tc.body)
		var result placeResponse
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != http.StatusOK || result.PlaceID != 12 || result.Status != "retired" {
			t.Fatalf("incorrect PATCH response: %d %s", w.Code, w.Body.String())
		}
	}
}

func TestPlaceDeleteReturnsNoContent(t *testing.T) {
	mux := placeTestMux(placeUseCaseStub{delete: func(id int64) error {
		if id != 12 {
			t.Fatalf("wrong delete ID: %d", id)
		}
		return nil
	}})
	w := placeRequest(mux, http.MethodDelete, "/api/places/12", "")
	if w.Code != http.StatusNoContent || w.Body.Len() != 0 {
		t.Fatalf("DELETE must have an empty 204 response: %d %s", w.Code, w.Body.String())
	}
}

func TestPlaceInvalidRequestsNeverReachService(t *testing.T) {
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/places/0", ""},
		{http.MethodGet, "/api/places/-1", ""},
		{http.MethodPatch, "/api/places/abc", `{"status":"active"}`},
		{http.MethodDelete, "/api/places/9223372036854775808", ""},
		{http.MethodGet, "/api/places?limit=0", ""},
		{http.MethodGet, "/api/places?limit=101", ""},
		{http.MethodGet, "/api/places?limit=1.5", ""},
		{http.MethodGet, "/api/places?limit=1&limit=2", ""},
		{http.MethodGet, "/api/places?offset=-1", ""},
		{http.MethodGet, "/api/places?offset=abc", ""},
		{http.MethodGet, "/api/places?offset=0&offset=1", ""},
		{http.MethodGet, "/api/places?zone_id=", ""},
		{http.MethodGet, "/api/places?zone_id=0", ""},
		{http.MethodGet, "/api/places?zone_id=-1", ""},
		{http.MethodGet, "/api/places?zone_id=abc", ""},
		{http.MethodGet, "/api/places?zone_id=9223372036854775808", ""},
		{http.MethodGet, "/api/places?zone_id=1&zone_id=2", ""},
		{http.MethodGet, "/api/places?status=", ""},
		{http.MethodGet, "/api/places?status=broken", ""},
		{http.MethodGet, "/api/places?status=ACTIVE", ""},
		{http.MethodGet, "/api/places?status=active&status=retired", ""},
		{http.MethodPost, "/api/places", ""},
		{http.MethodPost, "/api/places", `null`},
		{http.MethodPost, "/api/places", `[]`},
		{http.MethodPost, "/api/places", `{}`},
		{http.MethodPost, "/api/places", `{"zone_id":3}`},
		{http.MethodPost, "/api/places", `{"place_number":5}`},
		{http.MethodPost, "/api/places", `{"zone_id":`},
		{http.MethodPost, "/api/places", `{"zone_id":3,"place_number":5} {}`},
		{http.MethodPost, "/api/places", `{"zone_id":3,"place_number":5} trailing`},
		{http.MethodPost, "/api/places", `{"zone_id":null,"place_number":5}`},
		{http.MethodPost, "/api/places", `{"zone_id":3,"place_number":null}`},
		{http.MethodPost, "/api/places", `{"zone_id":3,"place_number":5,"status":null}`},
		{http.MethodPost, "/api/places", `{"zone_id":"3","place_number":5}`},
		{http.MethodPost, "/api/places", `{"zone_id":3,"place_number":5.5}`},
		{http.MethodPost, "/api/places", `{"zone_id":3,"place_number":true}`},
		{http.MethodPost, "/api/places", `{"zone_id":3,"place_number":5,"status":1}`},
		{http.MethodPost, "/api/places", `{"zone_id":3,"place_number":5,"device_id":1}`},
		{http.MethodPost, "/api/places", `{"zone_id":9223372036854775808,"place_number":5}`},
		{http.MethodPatch, "/api/places/12", `{}`},
		{http.MethodPatch, "/api/places/12", `{"zone_id":null}`},
		{http.MethodPatch, "/api/places/12", `{"place_number":null}`},
		{http.MethodPatch, "/api/places/12", `{"status":null}`},
		{http.MethodPatch, "/api/places/12", `{"status":[]}`},
		{http.MethodPatch, "/api/places/12", `{"place_id":1}`},
		{http.MethodPatch, "/api/places/12", `{"created_at":"2026-01-01"}`},
		{http.MethodPost, "/api/places", `{"zone_id":3,"place_number":5,"status":"` + strings.Repeat("x", 1<<20) + `"}`},
	} {
		w := placeRequest(placeTestMux(placeUseCaseStub{}), tc.method, tc.path, tc.body)
		if w.Code != http.StatusBadRequest || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
			t.Fatalf("%s %s expected JSON 400, got %d %s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
}

func TestPlaceServiceErrorsHavePublicStatusesWithoutInternalDetails(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want int
	}{
		{service.ErrInvalidPlaceID, 400},
		{service.ErrInvalidPagination, 400},
		{service.ErrInvalidPlaceFilter, 400},
		{service.ErrInvalidPlaceData, 422},
		{service.ErrZoneNotFound, 404},
		{service.ErrPlaceNotFound, 404},
		{service.ErrPlaceNumberTaken, 409},
		{service.ErrPlaceHasRelations, 409},
		{service.ErrPlaceStateConflict, 409},
		{service.ErrPlaceHistoryConflict, 409},
		{errors.New("private SQL details and credentials"), 500},
	} {
		for _, method := range []string{http.MethodPost, http.MethodGet, http.MethodPatch, http.MethodDelete} {
			t.Run(fmt.Sprintf("%s/%d/%s", method, tc.want, tc.err), func(t *testing.T) {
				wrapped := fmt.Errorf("private database operation: %w", tc.err)
				mux := placeTestMux(placeUseCaseStub{
					create: func(service.CreatePlaceInput) (*model.Place, error) { return nil, wrapped },
					get:    func(int64) (*model.Place, error) { return nil, wrapped },
					list:   func(service.PlaceFilter) ([]model.Place, error) { return nil, wrapped },
					update: func(int64, service.UpdatePlaceInput) (*model.Place, error) { return nil, wrapped },
					delete: func(int64) error { return wrapped },
				})
				path, body := "/api/places/12", ""
				if method == http.MethodPost {
					path, body = "/api/places", `{"zone_id":3,"place_number":5}`
				} else if method == http.MethodPatch {
					body = `{"status":"maintenance"}`
				}
				w := placeRequest(mux, method, path, body)
				if w.Code != tc.want || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") || strings.Contains(w.Body.String(), "private") {
					t.Fatalf("incorrect error response: %d %s", w.Code, w.Body.String())
				}
				if tc.want == 500 && !strings.Contains(w.Body.String(), "internal server error") {
					t.Fatalf("internal error must be generic: %s", w.Body.String())
				}
				if method == http.MethodGet {
					w = placeRequest(mux, method, "/api/places", "")
					if w.Code != tc.want || strings.Contains(w.Body.String(), "private") {
						t.Fatalf("incorrect list error response: %d %s", w.Code, w.Body.String())
					}
				}
			})
		}
	}
}

func TestPlaceUnsupportedMethodsHaveAllowAndJSON(t *testing.T) {
	for _, tc := range []struct{ method, path, allow string }{
		{http.MethodPatch, "/api/places", "GET, HEAD, POST"},
		{http.MethodDelete, "/api/places", "GET, HEAD, POST"},
		{http.MethodOptions, "/api/places", "GET, HEAD, POST"},
		{http.MethodPost, "/api/places/12", "DELETE, GET, HEAD, PATCH"},
		{http.MethodPut, "/api/places/12", "DELETE, GET, HEAD, PATCH"},
	} {
		w := placeRequest(placeTestMux(placeUseCaseStub{}), tc.method, tc.path, "")
		if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != tc.allow || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
			t.Fatalf("incorrect method rejection: %s %s: %d %v %s", tc.method, tc.path, w.Code, w.Header(), w.Body.String())
		}
	}
}

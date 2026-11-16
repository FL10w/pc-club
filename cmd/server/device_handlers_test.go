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

type deviceUseCaseStub struct {
	create func(service.CreateDeviceInput) (*model.Device, error)
	get    func(int64) (*model.Device, error)
	list   func(service.DeviceFilter) ([]model.Device, error)
	update func(int64, service.UpdateDeviceInput) (*model.Device, error)
	delete func(int64) error
}

func (s deviceUseCaseStub) CreateDevice(_ context.Context, _ database.DB, input service.CreateDeviceInput) (*model.Device, error) {
	return s.create(input)
}
func (s deviceUseCaseStub) GetDevice(_ context.Context, _ database.DB, id int64) (*model.Device, error) {
	return s.get(id)
}
func (s deviceUseCaseStub) ListDevices(_ context.Context, _ database.DB, filter service.DeviceFilter) ([]model.Device, error) {
	return s.list(filter)
}
func (s deviceUseCaseStub) UpdateDevice(_ context.Context, _ database.DB, id int64, input service.UpdateDeviceInput) (*model.Device, error) {
	return s.update(id, input)
}
func (s deviceUseCaseStub) DeleteDevice(_ context.Context, _ database.DB, id int64) error {
	return s.delete(id)
}

func deviceTestMux(stub deviceUseCaseStub) *http.ServeMux {
	return newServerMux(&di.Container{DeviceUseCase: stub})
}

func deviceRequest(mux *http.ServeMux, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	return w
}

func TestDeviceCreatePreservesDefaultsNullsAndReturnsLocation(t *testing.T) {
	for _, tc := range []struct {
		name, optional string
		nonnull        bool
	}{
		{"omitted", "", false},
		{"explicit null", `,"inventory_code":null,"storage_gb":null,"operating_system":null`, false},
		{"values", `,"inventory_code":"PC-005","storage_gb":1000,"operating_system":"Windows 11","status":"maintenance"`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := deviceTestMux(deviceUseCaseStub{create: func(input service.CreateDeviceInput) (*model.Device, error) {
				if input.PlaceID != 5 || input.CPU != "CPU" || input.GPU != "GPU" || input.RamGB != 32 ||
					(input.InventoryCode != nil) != tc.nonnull || (input.StorageGB != nil) != tc.nonnull ||
					(input.OperatingSystem != nil) != tc.nonnull || (input.Status != nil) != tc.nonnull {
					t.Fatalf("incorrect create input: %+v", input)
				}
				device := &model.Device{DeviceID: 10, PlaceID: input.PlaceID, CPU: input.CPU, GPU: input.GPU, RamGB: 32, Status: "working"}
				if tc.nonnull {
					if *input.InventoryCode != "PC-005" || *input.StorageGB != 1000 || *input.OperatingSystem != "Windows 11" || *input.Status != "maintenance" {
						t.Fatalf("optional values changed: %+v", input)
					}
					device.InventoryCode = sql.NullString{String: *input.InventoryCode, Valid: true}
					device.StorageGB = sql.NullInt64{Int64: *input.StorageGB, Valid: true}
					device.OperatingSystem = sql.NullString{String: *input.OperatingSystem, Valid: true}
					device.Status = *input.Status
				}
				return device, nil
			}})
			w := deviceRequest(mux, "POST", "/api/devices", `{"place_id":5,"cpu":"CPU","gpu":"GPU","ram_gb":32`+tc.optional+`}`)
			var result deviceResponse
			if w.Code != 201 || w.Header().Get("Location") != "/api/devices/10" || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
				t.Fatalf("create: %d %v %s", w.Code, w.Header(), w.Body.String())
			}
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.DeviceID != 10 || result.PlaceID != 5 || result.RamGB != 32 ||
				(result.InventoryCode != nil) != tc.nonnull || (!tc.nonnull && result.Status != "working") {
				t.Fatalf("incorrect create response: %s", w.Body.String())
			}
		})
	}
}

func TestDeviceGetFlattensNullableFieldsAndTimestamps(t *testing.T) {
	stamp := time.Date(2026, time.November, 16, 12, 0, 0, 0, time.UTC)
	for _, valid := range []bool{false, true} {
		mux := deviceTestMux(deviceUseCaseStub{get: func(id int64) (*model.Device, error) {
			if id != 10 {
				t.Fatalf("wrong device ID: %d", id)
			}
			return &model.Device{DeviceID: 10, PlaceID: 5, CPU: "CPU", GPU: "GPU", RamGB: 32, Status: "working", CreatedAt: stamp,
				InventoryCode: sql.NullString{String: "PC-005", Valid: valid}, StorageGB: sql.NullInt64{Int64: 1000, Valid: valid},
				OperatingSystem: sql.NullString{String: "Windows 11", Valid: valid}, UpdatedAt: sql.NullTime{Time: stamp, Valid: valid}}, nil
		}})
		w := deviceRequest(mux, "GET", "/api/devices/10", "")
		var result map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 200 || len(result) != 11 ||
			result["device_id"] != float64(10) || result["place_id"] != float64(5) || result["ram_gb"] != float64(32) || result["created_at"] != stamp.Format(time.RFC3339) {
			t.Fatalf("GET fields: %d %s", w.Code, w.Body.String())
		}
		for field, expected := range map[string]any{"inventory_code": "PC-005", "storage_gb": float64(1000), "operating_system": "Windows 11", "updated_at": stamp.Format(time.RFC3339)} {
			if valid && result[field] != expected || !valid && result[field] != nil {
				t.Fatalf("field %s was not a JSON value/null: %s", field, w.Body.String())
			}
		}
	}
}

func TestDeviceListPaginationFiltersAndEmptyArray(t *testing.T) {
	for _, tc := range []struct {
		query         string
		limit, offset int
		placeID       int64
		status        string
	}{
		{"", 50, 0, 0, ""}, {"?limit=1&offset=2", 1, 2, 0, ""},
		{"?place_id=5&limit=100", 100, 0, 5, ""}, {"?status=maintenance", 50, 0, 0, "maintenance"},
		{"?place_id=5&status=retired&offset=1", 50, 1, 5, "retired"},
	} {
		mux := deviceTestMux(deviceUseCaseStub{list: func(filter service.DeviceFilter) ([]model.Device, error) {
			if filter.Limit != tc.limit || filter.Offset != tc.offset || (filter.PlaceID == nil) != (tc.placeID == 0) ||
				(filter.PlaceID != nil && *filter.PlaceID != tc.placeID) || (filter.Status == nil) != (tc.status == "") ||
				(filter.Status != nil && *filter.Status != tc.status) {
				t.Fatalf("incorrect device filter: %+v", filter)
			}
			return nil, nil
		}})
		w := deviceRequest(mux, "GET", "/api/devices"+tc.query, "")
		if w.Code != 200 || strings.TrimSpace(w.Body.String()) != "[]" {
			t.Fatalf("empty list: %d %s", w.Code, w.Body.String())
		}
	}
	mux := deviceTestMux(deviceUseCaseStub{list: func(service.DeviceFilter) ([]model.Device, error) {
		return []model.Device{{DeviceID: 1, PlaceID: 5, Status: "working"}, {DeviceID: 3, PlaceID: 7, Status: "retired"}}, nil
	}})
	w := deviceRequest(mux, "GET", "/api/devices", "")
	var result []deviceResponse
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 200 || len(result) != 2 || result[0].DeviceID != 1 || result[1].DeviceID != 3 {
		t.Fatalf("nonempty list: %d %s", w.Code, w.Body.String())
	}
}

func TestDevicePatchPreservesOmittedNullAndProvidedValues(t *testing.T) {
	for _, tc := range []struct {
		body  string
		check func(service.UpdateDeviceInput) bool
	}{
		{`{"gpu":"New GPU","ram_gb":64}`, func(i service.UpdateDeviceInput) bool {
			return i.GPU != nil && *i.GPU == "New GPU" && i.RamGB != nil && *i.RamGB == 64 && i.CPU == nil && i.PlaceID == nil && i.Status == nil && !i.InventoryCodeSet && !i.StorageGBSet && !i.OperatingSystemSet
		}},
		{`{"inventory_code":null,"storage_gb":null,"operating_system":null}`, func(i service.UpdateDeviceInput) bool {
			return i.InventoryCodeSet && i.InventoryCode == nil && i.StorageGBSet && i.StorageGB == nil && i.OperatingSystemSet && i.OperatingSystem == nil && i.CPU == nil && i.GPU == nil && i.PlaceID == nil && i.RamGB == nil && i.Status == nil
		}},
		{`{"inventory_code":"","storage_gb":2000,"operating_system":""}`, func(i service.UpdateDeviceInput) bool {
			return i.InventoryCodeSet && i.InventoryCode != nil && *i.InventoryCode == "" && i.StorageGBSet && i.StorageGB != nil && *i.StorageGB == 2000 && i.OperatingSystemSet && i.OperatingSystem != nil && *i.OperatingSystem == ""
		}},
		{`{"place_id":7,"status":"maintenance","cpu":"New CPU"}`, func(i service.UpdateDeviceInput) bool {
			return i.PlaceID != nil && *i.PlaceID == 7 && i.Status != nil && *i.Status == "maintenance" && i.CPU != nil && *i.CPU == "New CPU" && i.GPU == nil && i.RamGB == nil && !i.InventoryCodeSet && !i.StorageGBSet && !i.OperatingSystemSet
		}},
	} {
		mux := deviceTestMux(deviceUseCaseStub{update: func(id int64, input service.UpdateDeviceInput) (*model.Device, error) {
			if id != 10 || !tc.check(input) {
				t.Fatalf("PATCH changed presence/null/value: id=%d input=%+v", id, input)
			}
			return &model.Device{DeviceID: 10, PlaceID: 7, Status: "maintenance"}, nil
		}})
		w := deviceRequest(mux, "PATCH", "/api/devices/10", tc.body)
		var result deviceResponse
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 200 || result.DeviceID != 10 || result.PlaceID != 7 {
			t.Fatalf("PATCH response: %d %s", w.Code, w.Body.String())
		}
	}
}

func TestDeviceDeleteReturnsNoContent(t *testing.T) {
	mux := deviceTestMux(deviceUseCaseStub{delete: func(id int64) error {
		if id != 10 {
			t.Fatalf("wrong delete ID: %d", id)
		}
		return nil
	}})
	w := deviceRequest(mux, "DELETE", "/api/devices/10", "")
	if w.Code != 204 || w.Body.Len() != 0 {
		t.Fatalf("DELETE response: %d %s", w.Code, w.Body.String())
	}
}

func TestDeviceInvalidInputsNeverReachService(t *testing.T) {
	mux := deviceTestMux(deviceUseCaseStub{})
	for _, method := range []string{"GET", "PATCH", "DELETE"} {
		for _, id := range []string{"0", "-1", "abc", "9223372036854775808"} {
			if w := deviceRequest(mux, method, "/api/devices/"+id, `{"status":"working"}`); w.Code != 400 {
				t.Fatalf("%s invalid ID %s: %d", method, id, w.Code)
			}
		}
	}
	for _, body := range []string{"", "null", "[]", "1", `"text"`, "{", `{} {}`, `{"unknown":1}`, `{"place_id":"5"}`, `{"ram_gb":1.5}`, `{"status":null}`, `{"cpu":null}`, `{"gpu":false}`, `{"place_id":null}`, `{"ram_gb":null}`, `{"CPU":"case mismatch"}`} {
		for _, method := range []string{"POST", "PATCH"} {
			path := "/api/devices"
			if method == "PATCH" {
				path += "/10"
			}
			if w := deviceRequest(mux, method, path, body); w.Code != 400 {
				t.Fatalf("%s invalid JSON %q: %d %s", method, body, w.Code, w.Body.String())
			}
		}
	}
	for _, body := range []string{`{}`, `{"place_id":5,"cpu":"CPU","gpu":"GPU"}`, `{"place_id":5,"ram_gb":32,"gpu":"GPU"}`} {
		if w := deviceRequest(mux, "POST", "/api/devices", body); w.Code != 400 {
			t.Fatalf("POST missing required field: %d %s", w.Code, w.Body.String())
		}
	}
	for _, body := range []string{`{}`, `{"storage_gb":1.5}`, `{"storage_gb":"1000"}`, `{"inventory_code":5}`, `{"operating_system":false}`} {
		if w := deviceRequest(mux, "PATCH", "/api/devices/10", body); w.Code != 400 {
			t.Fatalf("PATCH invalid optional field %s: %d %s", body, w.Code, w.Body.String())
		}
	}
	for _, query := range []string{"limit=0", "limit=101", "limit=a", "limit=1&limit=2", "offset=-1", "offset=", "offset=0&offset=1", "place_id=0", "place_id=-1", "place_id=", "place_id=x", "place_id=1&place_id=2", "place_id=9223372036854775808", "status=", "status=active", "status=WORKING", "status=working&status=working"} {
		if w := deviceRequest(mux, "GET", "/api/devices?"+query, ""); w.Code != 400 {
			t.Fatalf("invalid filter %s: %d %s", query, w.Code, w.Body.String())
		}
	}
	oversized := `{"place_id":5,"cpu":"` + strings.Repeat("a", 1<<20) + `","gpu":"GPU","ram_gb":32}`
	if w := deviceRequest(mux, "POST", "/api/devices", oversized); w.Code != 400 {
		t.Fatalf("oversized device JSON: %d", w.Code)
	}
}

func TestDeviceServiceErrorsHaveExpectedPublicStatuses(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want int
	}{
		{service.ErrInvalidDeviceID, 400}, {service.ErrInvalidPagination, 400}, {service.ErrInvalidDeviceFilter, 400},
		{service.ErrInvalidDeviceData, 422}, {service.ErrDeviceNotFound, 404}, {service.ErrPlaceNotFound, 404},
		{service.ErrDevicePlaceTaken, 409}, {service.ErrDeviceInventoryTaken, 409}, {service.ErrDeviceStateConflict, 409},
		{service.ErrDeviceHasRelations, 409}, {errors.New("internal SQL: secret-password"), 500},
	} {
		failure := fmt.Errorf("private database details: %w", tc.err)
		mux := deviceTestMux(deviceUseCaseStub{
			create: func(service.CreateDeviceInput) (*model.Device, error) { return nil, failure },
			get:    func(int64) (*model.Device, error) { return nil, failure },
			list:   func(service.DeviceFilter) ([]model.Device, error) { return nil, failure },
			update: func(int64, service.UpdateDeviceInput) (*model.Device, error) { return nil, failure },
			delete: func(int64) error { return failure },
		})
		for _, req := range []struct{ method, path, body string }{
			{"POST", "/api/devices", `{"place_id":5,"cpu":"CPU","gpu":"GPU","ram_gb":32}`},
			{"GET", "/api/devices", ""}, {"GET", "/api/devices/10", ""},
			{"PATCH", "/api/devices/10", `{"status":"maintenance"}`}, {"DELETE", "/api/devices/10", ""},
		} {
			w := deviceRequest(mux, req.method, req.path, req.body)
			var result map[string]string
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != tc.want || result["error"] == "" ||
				strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), "secret-password") {
				t.Fatalf("%s error mapping: got %d want %d body=%s", req.method, w.Code, tc.want, w.Body.String())
			}
		}
	}
}

func TestDeviceUnsupportedMethodsHaveAllowAndJSON(t *testing.T) {
	mux := deviceTestMux(deviceUseCaseStub{})
	for _, tc := range []struct{ method, path, allow string }{
		{"PUT", "/api/devices", "GET, HEAD, POST"}, {"PATCH", "/api/devices", "GET, HEAD, POST"},
		{"POST", "/api/devices/10", "DELETE, GET, HEAD, PATCH"}, {"PUT", "/api/devices/10", "DELETE, GET, HEAD, PATCH"},
		{"OPTIONS", "/api/devices/10", "DELETE, GET, HEAD, PATCH"},
	} {
		w := deviceRequest(mux, tc.method, tc.path, "")
		if w.Code != 405 || w.Header().Get("Allow") != tc.allow || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
			t.Fatalf("%s %s: %d %v %s", tc.method, tc.path, w.Code, w.Header(), w.Body.String())
		}
	}
}

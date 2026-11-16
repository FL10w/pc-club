package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"myproject/internal/database"
	"myproject/internal/di"
	"myproject/internal/model"
	"myproject/internal/service"
)

type availabilityUseCaseStub struct {
	find func(service.AvailabilityFilter) (*service.AvailabilityResult, error)
}

func (s availabilityUseCaseStub) FindAvailablePlaces(_ context.Context, _ database.DB, filter service.AvailabilityFilter) (*service.AvailabilityResult, error) {
	return s.find(filter)
}

func availabilityTestMux(stub availabilityUseCaseStub) *http.ServeMux {
	return newServerMux(&di.Container{AvailabilityUseCase: stub})
}

func availabilityRequest(mux *http.ServeMux, method, target string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(method, target, nil))
	return w
}

func availabilityQuery(starts, ends string) string {
	query := url.Values{"starts_at": {starts}, "ends_at": {ends}}
	return "/api/places/available?" + query.Encode()
}

func TestAvailabilitySearchReturnsCompletePublicObjectAndForwardsFilters(t *testing.T) {
	start := time.Date(2030, time.November, 20, 15, 0, 0, 123456000, time.UTC)
	end := start.Add(2 * time.Hour)
	path := availabilityQuery("2030-11-20T18:00:00.123456+03:00", "2030-11-20T12:00:00.123456-05:00") + "&zone_id=4&limit=10&offset=2"
	mux := availabilityTestMux(availabilityUseCaseStub{find: func(filter service.AvailabilityFilter) (*service.AvailabilityResult, error) {
		if !filter.StartsAt.Equal(start) || !filter.EndsAt.Equal(end) || filter.ZoneID == nil || *filter.ZoneID != 4 || filter.Limit != 10 || filter.Offset != 2 {
			t.Fatalf("incorrect search arguments: %+v", filter)
		}
		return &service.AvailabilityResult{StartsAt: start, EndsAt: end, Places: []model.AvailablePlace{
			{PlaceID: 5, ZoneID: 4, ZoneName: "VIP", PlaceNumber: 3, DeviceID: 10, CPU: "Test CPU", GPU: "Test GPU", RamGB: 32},
		}}, nil
	}})
	w := availabilityRequest(mux, "GET", path)
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("wrong availability response: %d %v %s", w.Code, w.Header(), w.Body.String())
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || len(body) != 3 || string(body["starts_at"]) != `"2030-11-20T15:00:00.123456Z"` || string(body["ends_at"]) != `"2030-11-20T17:00:00.123456Z"` {
		t.Fatalf("wrong interval JSON: %s, err=%v", w.Body.String(), err)
	}
	var places []map[string]any
	if err := json.Unmarshal(body["places"], &places); err != nil || len(places) != 1 || len(places[0]) != 8 ||
		places[0]["place_id"] != float64(5) || places[0]["zone_id"] != float64(4) || places[0]["zone_name"] != "VIP" || places[0]["place_number"] != float64(3) ||
		places[0]["device_id"] != float64(10) || places[0]["cpu"] != "Test CPU" || places[0]["gpu"] != "Test GPU" || places[0]["ram_gb"] != float64(32) {
		t.Fatalf("incorrect place details: %s, err=%v", body["places"], err)
	}
}

func TestAvailabilityDefaultsAndEmptyListRemainJSONArray(t *testing.T) {
	start := time.Date(2030, time.November, 20, 18, 0, 0, 0, time.UTC)
	for _, records := range [][]model.AvailablePlace{nil, {}} {
		mux := availabilityTestMux(availabilityUseCaseStub{find: func(filter service.AvailabilityFilter) (*service.AvailabilityResult, error) {
			if filter.ZoneID != nil || filter.Limit != 50 || filter.Offset != 0 {
				t.Fatalf("incorrect search defaults: %+v", filter)
			}
			return &service.AvailabilityResult{StartsAt: start, EndsAt: start.Add(time.Hour), Places: records}, nil
		}})
		w := availabilityRequest(mux, "GET", availabilityQuery(start.Format(time.RFC3339), start.Add(time.Hour).Format(time.RFC3339)))
		var body map[string]json.RawMessage
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != 200 || string(body["places"]) != "[]" {
			t.Fatalf("empty list must be places:[]: %d %s", w.Code, w.Body.String())
		}
	}
}

func TestAvailabilityRejectsMalformedQueriesBeforeCallingService(t *testing.T) {
	valid := availabilityQuery("2030-11-20T18:00:00Z", "2030-11-20T20:00:00Z")
	for _, path := range []string{
		"/api/places/available", "/api/places/available?starts_at=2030-11-20T18:00:00Z", "/api/places/available?ends_at=2030-11-20T20:00:00Z",
		valid + "&starts_at=2030-11-21T00:00:00Z", valid + "&ends_at=2030-11-21T00:00:00Z",
		valid + "&zone_id=0", valid + "&zone_id=-1", valid + "&zone_id=abc", valid + "&zone_id=", valid + "&zone_id=9223372036854775808", valid + "&zone_id=1&zone_id=2",
		valid + "&limit=0", valid + "&limit=101", valid + "&limit=", valid + "&limit=abc", valid + "&limit=1&limit=2",
		valid + "&offset=-1", valid + "&offset=", valid + "&offset=abc", valid + "&offset=0&offset=1",
		valid + "&extra=1", valid + "&status=active", valid + "&=1", valid + "&limit=%ZZ", valid + "&offset=0;other=1",
		availabilityQuery("", "2030-11-20T20:00:00Z"), availabilityQuery("2030-11-20T18:00:00Z", ""),
	} {
		t.Run(path, func(t *testing.T) {
			called := false
			mux := availabilityTestMux(availabilityUseCaseStub{find: func(service.AvailabilityFilter) (*service.AvailabilityResult, error) {
				called = true
				return nil, service.ErrInvalidAvailabilityInterval
			}})
			w := availabilityRequest(mux, "GET", path)
			if w.Code != 400 || called || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
				t.Fatalf("invalid query reached service: called=%v status=%d body=%s", called, w.Code, w.Body.String())
			}
		})
	}
}

func TestAvailabilityRequiresStrictRFC3339Timezones(t *testing.T) {
	for _, stamp := range []string{
		"not-a-date", "2030-11-20T18:00:00", "2030-11-20", "2030-11-20T18:00:00+24:00", "2030-11-20T18:00:00+03:60",
		"2030-11-20T18:00:00,5Z", "2030-11-20T8:00:00Z", "2030-02-30T18:00:00Z", "10000-11-20T18:00:00Z",
	} {
		for _, invalidStart := range []bool{false, true} {
			start, end := "2030-11-20T18:00:00Z", "2030-11-20T20:00:00Z"
			if invalidStart {
				start = stamp
			} else {
				end = stamp
			}
			called := false
			mux := availabilityTestMux(availabilityUseCaseStub{find: func(service.AvailabilityFilter) (*service.AvailabilityResult, error) {
				called = true
				return nil, service.ErrInvalidAvailabilityInterval
			}})
			w := availabilityRequest(mux, "GET", availabilityQuery(start, end))
			if w.Code != 400 || called {
				t.Fatalf("invalid timestamp %q accepted: called=%v status=%d", stamp, called, w.Code)
			}
		}
	}
}

func TestAvailabilityMapsServiceErrorsWithoutLeakingDatabaseDetails(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
	}{
		{service.ErrInvalidAvailabilityInterval, 400}, {service.ErrInvalidAvailabilityFilter, 400}, {service.ErrInvalidPagination, 400},
		{service.ErrZoneNotFound, 404}, {errors.New("private SQL and connection password"), 500},
	} {
		t.Run(fmt.Sprint(tc.status, "/", tc.err), func(t *testing.T) {
			mux := availabilityTestMux(availabilityUseCaseStub{find: func(service.AvailabilityFilter) (*service.AvailabilityResult, error) {
				return nil, fmt.Errorf("wrapped: %w", tc.err)
			}})
			w := availabilityRequest(mux, "GET", availabilityQuery("2030-11-20T18:00:00Z", "2030-11-20T20:00:00Z"))
			if w.Code != tc.status || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") || (tc.status == 500 && (strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), "password"))) {
				t.Fatalf("incorrect public error: %d %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestAvailabilityStaticRouteOnlyAcceptsGetAndHead(t *testing.T) {
	for _, method := range []string{"POST", "PATCH", "DELETE", "PUT", "OPTIONS", "TRACE", "BREW"} {
		mux := availabilityTestMux(availabilityUseCaseStub{})
		w := availabilityRequest(mux, method, "/api/places/available")
		if w.Code != 405 || w.Header().Get("Allow") != "GET, HEAD" || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
			t.Fatalf("unsupported method %s: %d %v %s", method, w.Code, w.Header(), w.Body.String())
		}
	}
	for _, method := range []string{"GET", "HEAD"} {
		called := false
		mux := availabilityTestMux(availabilityUseCaseStub{find: func(f service.AvailabilityFilter) (*service.AvailabilityResult, error) {
			called = true
			return &service.AvailabilityResult{StartsAt: f.StartsAt, EndsAt: f.EndsAt}, nil
		}})
		w := availabilityRequest(mux, method, availabilityQuery("2030-11-20T18:00:00Z", "2030-11-20T20:00:00Z"))
		if w.Code != 200 || !called {
			t.Fatalf("supported method %s: %d called=%v", method, w.Code, called)
		}
	}
}

func TestAvailabilityStaticRoutePreservesPlaceCRUDRouting(t *testing.T) {
	for _, method := range []string{"GET", "PATCH", "DELETE"} {
		called := false
		stub := placeUseCaseStub{
			get: func(id int64) (*model.Place, error) { called = id == 12; return &model.Place{PlaceID: id}, nil },
			update: func(id int64, _ service.UpdatePlaceInput) (*model.Place, error) {
				called = id == 12
				return &model.Place{PlaceID: id}, nil
			},
			delete: func(id int64) error { called = id == 12; return nil },
		}
		mux := newServerMux(&di.Container{PlaceUseCase: stub})
		w := placeRequest(mux, method, "/api/places/12", `{"status":"maintenance"}`)
		want := 200
		if method == "DELETE" {
			want = 204
		}
		if w.Code != want || !called {
			t.Fatalf("normal place %s route changed: status=%d called=%v", method, w.Code, called)
		}
	}
	// The existing fallback on a real place still advertises the CRUD methods.
	w := availabilityRequest(newServerMux(&di.Container{}), "POST", "/api/places/12")
	if w.Code != 405 || w.Header().Get("Allow") != "DELETE, GET, HEAD, PATCH" {
		t.Fatalf("place method fallback changed: %d %v", w.Code, w.Header())
	}
}

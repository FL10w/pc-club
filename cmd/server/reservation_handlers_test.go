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

type reservationUseCaseStub struct {
	create  func(service.CreateReservationInput) (*model.Reservation, error)
	get     func(int64) (*model.Reservation, error)
	list    func(service.ReservationFilter) ([]model.Reservation, error)
	update  func(int64, service.UpdateReservationInput) (*model.Reservation, error)
	confirm func(int64) (*model.Reservation, error)
	cancel  func(int64) (*model.Reservation, error)
}

func (s reservationUseCaseStub) CreateReservation(_ context.Context, _ database.DB, input service.CreateReservationInput) (*model.Reservation, error) {
	return s.create(input)
}
func (s reservationUseCaseStub) GetReservation(_ context.Context, _ database.DB, id int64) (*model.Reservation, error) {
	return s.get(id)
}
func (s reservationUseCaseStub) ListReservations(_ context.Context, _ database.DB, filter service.ReservationFilter) ([]model.Reservation, error) {
	return s.list(filter)
}
func (s reservationUseCaseStub) UpdateReservation(_ context.Context, _ database.DB, id int64, input service.UpdateReservationInput) (*model.Reservation, error) {
	return s.update(id, input)
}
func (s reservationUseCaseStub) ConfirmReservation(_ context.Context, _ database.DB, id int64) (*model.Reservation, error) {
	return s.confirm(id)
}
func (s reservationUseCaseStub) CancelReservation(_ context.Context, _ database.DB, id int64) (*model.Reservation, error) {
	return s.cancel(id)
}

func reservationTestMux(stub reservationUseCaseStub) *http.ServeMux {
	return newServerMux(&di.Container{ReservationUseCase: stub})
}

func reservationRequest(mux *http.ServeMux, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	return w
}

func TestReservationCreateReturnsLocationAndPreservesNoteAndTimezone(t *testing.T) {
	for _, tc := range []struct {
		name, optional string
		wantNote       *string
	}{
		{name: "omitted"}, {name: "null", optional: `,"note":null`},
		{name: "value", optional: `,"note":"Window seat"`, wantNote: func() *string { value := "Window seat"; return &value }()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := reservationTestMux(reservationUseCaseStub{create: func(input service.CreateReservationInput) (*model.Reservation, error) {
				wantStart := time.Date(2030, 11, 20, 15, 0, 0, 0, time.UTC)
				wantEnd := wantStart.Add(time.Hour)
				if input.UserID != 3 || input.PlaceID != 5 || !input.StartsAt.Equal(wantStart) || !input.EndsAt.Equal(wantEnd) ||
					(input.Note == nil) != (tc.wantNote == nil) || (input.Note != nil && *input.Note != *tc.wantNote) {
					t.Fatalf("incorrect create input: %+v", input)
				}
				return &model.Reservation{ReservationID: 9, UserID: 3, PlaceID: 5, StartsAt: input.StartsAt, EndsAt: input.EndsAt, Status: "pending"}, nil
			}})
			body := `{"user_id":3,"place_id":5,"starts_at":"2030-11-20T18:00:00+03:00","ends_at":"2030-11-20T16:00:00Z"` + tc.optional + `}`
			w := reservationRequest(mux, "POST", "/api/reservations", body)
			var response reservationResponse
			if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || w.Code != 201 || response.ReservationID != 9 || response.Status != "pending" ||
				w.Header().Get("Location") != "/api/reservations/9" || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
				t.Fatalf("create response: %d %v %s", w.Code, w.Header(), w.Body.String())
			}
		})
	}
}

func TestReservationGetReturnsPublicDTOWithNullableFields(t *testing.T) {
	stamp := time.Date(2030, 11, 20, 15, 0, 0, 0, time.UTC)
	for _, valid := range []bool{false, true} {
		mux := reservationTestMux(reservationUseCaseStub{get: func(id int64) (*model.Reservation, error) {
			if id != 9 {
				t.Fatalf("wrong ID %d", id)
			}
			return &model.Reservation{ReservationID: id, UserID: 3, PlaceID: 5, StartsAt: stamp, EndsAt: stamp.Add(time.Hour), Status: "confirmed",
				Note: sql.NullString{String: "Window", Valid: valid}, CreatedAt: stamp, UpdatedAt: sql.NullTime{Time: stamp, Valid: valid}}, nil
		}})
		w := reservationRequest(mux, "GET", "/api/reservations/9", "")
		var response map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || w.Code != 200 || len(response) != 9 ||
			response["reservation_id"] != float64(9) || response["user_id"] != float64(3) || response["status"] != "confirmed" ||
			response["starts_at"] != stamp.Format(time.RFC3339) ||
			(valid && (response["note"] != "Window" || response["updated_at"] != stamp.Format(time.RFC3339))) ||
			(!valid && (response["note"] != nil || response["updated_at"] != nil)) {
			t.Fatalf("DTO: %d %s", w.Code, w.Body.String())
		}
	}
}

func TestReservationListPassesFiltersAndReturnsEmptyArray(t *testing.T) {
	for _, status := range []string{"pending", "confirmed", "cancelled", "completed", "no_show"} {
		mux := reservationTestMux(reservationUseCaseStub{list: func(filter service.ReservationFilter) ([]model.Reservation, error) {
			if filter.Limit != 10 || filter.Offset != 2 || filter.UserID == nil || *filter.UserID != 3 || filter.PlaceID == nil || *filter.PlaceID != 5 || filter.Status == nil || *filter.Status != status {
				t.Fatalf("incorrect filters: %+v", filter)
			}
			return nil, nil
		}})
		w := reservationRequest(mux, "GET", "/api/reservations?user_id=3&place_id=5&status="+status+"&limit=10&offset=2", "")
		if w.Code != 200 || strings.TrimSpace(w.Body.String()) != "[]" {
			t.Fatalf("empty list: %d %s", w.Code, w.Body.String())
		}
	}
	mux := reservationTestMux(reservationUseCaseStub{list: func(filter service.ReservationFilter) ([]model.Reservation, error) {
		if filter.Limit != 50 || filter.Offset != 0 || filter.UserID != nil || filter.PlaceID != nil || filter.Status != nil {
			t.Fatalf("incorrect default filters: %+v", filter)
		}
		return []model.Reservation{{ReservationID: 9, Status: "pending"}}, nil
	}})
	w := reservationRequest(mux, "GET", "/api/reservations", "")
	var response []reservationResponse
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || w.Code != 200 || len(response) != 1 || response[0].ReservationID != 9 {
		t.Fatalf("list response: %d %s", w.Code, w.Body.String())
	}
}

func TestReservationPatchPreservesPresenceAndExplicitNull(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		check      func(service.UpdateReservationInput) bool
	}{
		{"place", `{"place_id":7}`, func(input service.UpdateReservationInput) bool {
			return input.PlaceID != nil && *input.PlaceID == 7 && input.StartsAt == nil && input.EndsAt == nil && !input.NoteSet && input.Status == nil
		}},
		{"times", `{"starts_at":"2030-11-20T18:00:00+03:00","ends_at":"2030-11-20T16:00:00Z"}`, func(input service.UpdateReservationInput) bool {
			return input.PlaceID == nil && input.StartsAt != nil && input.EndsAt != nil && input.EndsAt.Sub(*input.StartsAt) == time.Hour && !input.NoteSet && input.Status == nil
		}},
		{"null", `{"note":null}`, func(input service.UpdateReservationInput) bool {
			return input.NoteSet && input.Note == nil && input.PlaceID == nil && input.StartsAt == nil && input.EndsAt == nil && input.Status == nil
		}},
		{"empty note", `{"note":""}`, func(input service.UpdateReservationInput) bool {
			return input.NoteSet && input.Note != nil && *input.Note == "" && input.PlaceID == nil && input.Status == nil
		}},
		{"completed", `{"status":"completed"}`, func(input service.UpdateReservationInput) bool {
			return input.Status != nil && *input.Status == "completed" && input.PlaceID == nil && !input.NoteSet
		}},
		{"no_show", `{"status":"no_show"}`, func(input service.UpdateReservationInput) bool {
			return input.Status != nil && *input.Status == "no_show" && input.PlaceID == nil && !input.NoteSet
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := reservationTestMux(reservationUseCaseStub{update: func(id int64, input service.UpdateReservationInput) (*model.Reservation, error) {
				if id != 9 || !tc.check(input) {
					t.Fatalf("wrong PATCH: id=%d input=%+v", id, input)
				}
				return &model.Reservation{ReservationID: id, Status: "pending"}, nil
			}})
			w := reservationRequest(mux, "PATCH", "/api/reservations/9", tc.body)
			if w.Code != 200 {
				t.Fatalf("PATCH: %d %s", w.Code, w.Body.String())
			}
		})
	}
	// The service owns the allowed transition and time rules, including rejecting
	// terminal outcomes combined with ordinary edits.
	mux := reservationTestMux(reservationUseCaseStub{update: func(_ int64, input service.UpdateReservationInput) (*model.Reservation, error) {
		if input.Status == nil || input.PlaceID == nil {
			t.Fatal("semantic fields were lost")
		}
		return nil, service.ErrInvalidReservationData
	}})
	if w := reservationRequest(mux, "PATCH", "/api/reservations/9", `{"status":"completed","place_id":2}`); w.Code != 422 {
		t.Fatalf("semantic PATCH error: %d %s", w.Code, w.Body.String())
	}
}

func TestReservationActionsAcceptOnlyEmptyBodyOrObject(t *testing.T) {
	for _, action := range []string{"confirm", "cancel"} {
		for _, body := range []string{"", " \n ", "{}", " { } "} {
			called := false
			run := func(id int64) (*model.Reservation, error) {
				called = true
				if id != 9 {
					t.Fatalf("wrong action ID: %d", id)
				}
				status := "confirmed"
				if action == "cancel" {
					status = "cancelled"
				}
				return &model.Reservation{ReservationID: id, Status: status}, nil
			}
			mux := reservationTestMux(reservationUseCaseStub{confirm: run, cancel: run})
			w := reservationRequest(mux, "POST", "/api/reservations/9/"+action, body)
			var response reservationResponse
			if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || w.Code != 200 || !called || response.ReservationID != 9 {
				t.Fatalf("action %s body=%q: %d called=%v %s", action, body, w.Code, called, w.Body.String())
			}
		}
		for _, body := range []string{"null", "[]", "true", `{"status":"confirmed"}`, `{"actor_user_id":3}`, "{} {}", "{", strings.Repeat(" ", (1<<20)+1)} {
			mux := reservationTestMux(reservationUseCaseStub{})
			w := reservationRequest(mux, "POST", "/api/reservations/9/"+action, body)
			if w.Code != 400 {
				t.Fatalf("invalid action body %q: %d", body[:min(len(body), 80)], w.Code)
			}
		}
	}
}

func TestReservationRejectsInvalidJSONIDsAndQueriesBeforeService(t *testing.T) {
	mux := reservationTestMux(reservationUseCaseStub{})
	for _, body := range []string{
		"", "null", "[]", "true", "{}", "{", "{} {}",
		`{"place_id":5,"starts_at":"2030-11-20T18:00:00Z","ends_at":"2030-11-20T19:00:00Z"}`,
		`{"user_id":3,"starts_at":"2030-11-20T18:00:00Z","ends_at":"2030-11-20T19:00:00Z"}`,
		`{"user_id":3,"place_id":5,"ends_at":"2030-11-20T19:00:00Z"}`,
		`{"user_id":3,"place_id":5,"starts_at":"2030-11-20T18:00:00Z"}`,
		`{"user_id":null}`, `{"user_id":"3"}`, `{"place_id":null}`, `{"starts_at":null}`, `{"ends_at":null}`,
		`{"user_id":3,"place_id":5,"starts_at":"2030-11-20T18:00:00Z","ends_at":"2030-11-20T19:00:00Z","note":1}`,
		`{"user_id":3,"place_id":5,"starts_at":"2030-11-20T18:00:00Z","ends_at":"2030-11-20T19:00:00Z","status":"confirmed"}`,
		`{"user_id":3,"place_id":5,"starts_at":"2030-11-20T18:00:00Z","ends_at":"2030-11-20T19:00:00Z","actor_user_id":3}`,
		`{"User_ID":3}`, `{"unknown":1}`, `{"note":"` + strings.Repeat("a", 1<<20) + `"}`,
	} {
		w := reservationRequest(mux, "POST", "/api/reservations", body)
		if w.Code != 400 || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
			t.Fatalf("invalid create %q: %d %s", body[:min(len(body), 120)], w.Code, w.Body.String())
		}
	}
	for _, body := range []string{`{}`, `{"user_id":3}`, `{"place_id":null}`, `{"starts_at":null}`, `{"ends_at":null}`, `{"status":null}`, `{"note":false}`, `{"is_active":false}`, `{"status":3}`} {
		if w := reservationRequest(mux, "PATCH", "/api/reservations/9", body); w.Code != 400 {
			t.Fatalf("invalid PATCH %s: %d", body, w.Code)
		}
	}
	for _, id := range []string{"0", "-1", "bad", "9223372036854775808"} {
		for _, method := range []string{"GET", "PATCH"} {
			if w := reservationRequest(mux, method, "/api/reservations/"+id, `{}`); w.Code != 400 {
				t.Fatalf("invalid ID %s %s: %d", method, id, w.Code)
			}
		}
		for _, action := range []string{"confirm", "cancel"} {
			if w := reservationRequest(mux, "POST", "/api/reservations/"+id+"/"+action, ""); w.Code != 400 {
				t.Fatalf("invalid action ID %s/%s: %d", id, action, w.Code)
			}
		}
	}
	for _, query := range []string{
		"?limit=0", "?limit=101", "?limit=", "?limit=a", "?limit=1&limit=2", "?offset=-1", "?offset=", "?offset=0&offset=1",
		"?user_id=0", "?user_id=-1", "?user_id=", "?user_id=bad", "?user_id=9223372036854775808", "?user_id=1&user_id=2",
		"?place_id=0", "?place_id=-1", "?place_id=", "?place_id=bad", "?place_id=1&place_id=2",
		"?status=", "?status=active", "?status=pending&status=confirmed", "?unknown=1", "?limit=%ZZ", "?offset=0;extra=1",
	} {
		if w := reservationRequest(mux, "GET", "/api/reservations"+query, ""); w.Code != 400 {
			t.Fatalf("invalid query %s: %d", query, w.Code)
		}
	}
}

func TestReservationRequiresStrictRFC3339Dates(t *testing.T) {
	mux := reservationTestMux(reservationUseCaseStub{})
	for _, stamp := range []string{"not-a-date", "2030-11-20T18:00:00", "2030-11-20", "2030-02-30T18:00:00Z", "2030-11-20T18:00:00+24:00", "2030-11-20T18:00:00+03:60", "2030-11-20T18:00:00,5Z", "2030-11-20T8:00:00Z", "10000-11-20T18:00:00Z"} {
		for _, field := range []string{"starts_at", "ends_at"} {
			body := fmt.Sprintf(`{"%s":%q}`, field, stamp)
			if w := reservationRequest(mux, "PATCH", "/api/reservations/9", body); w.Code != 400 {
				t.Fatalf("invalid timestamp %s: %d %s", body, w.Code, w.Body.String())
			}
		}
	}
}

func TestReservationServiceErrorsHaveCorrectPublicStatuses(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want int
	}{
		{service.ErrInvalidReservationID, 400}, {service.ErrInvalidReservationFilter, 400}, {service.ErrInvalidPagination, 400},
		{service.ErrInvalidReservationData, 422}, {service.ErrInvalidReservationInterval, 422}, {service.ErrReservationUserInactive, 422},
		{service.ErrReservationNotFound, 404}, {service.ErrUserNotFound, 404}, {service.ErrPlaceNotFound, 404}, {service.ErrZoneNotFound, 404},
		{service.ErrReservationConflict, 409}, {service.ErrReservationStateConflict, 409}, {service.ErrReservationUnavailable, 409},
		{errors.New("private SQL and connection password"), 500},
	} {
		for _, operation := range []string{"create", "get", "list", "update", "confirm", "cancel"} {
			t.Run(fmt.Sprintf("%s/%d/%v", operation, tc.want, tc.err), func(t *testing.T) {
				failure := fmt.Errorf("wrapped: %w", tc.err)
				mux := reservationTestMux(reservationUseCaseStub{
					create:  func(service.CreateReservationInput) (*model.Reservation, error) { return nil, failure },
					get:     func(int64) (*model.Reservation, error) { return nil, failure },
					list:    func(service.ReservationFilter) ([]model.Reservation, error) { return nil, failure },
					update:  func(int64, service.UpdateReservationInput) (*model.Reservation, error) { return nil, failure },
					confirm: func(int64) (*model.Reservation, error) { return nil, failure },
					cancel:  func(int64) (*model.Reservation, error) { return nil, failure },
				})
				method, path, body := "GET", "/api/reservations/9", ""
				switch operation {
				case "create":
					method, path, body = "POST", "/api/reservations", `{"user_id":3,"place_id":5,"starts_at":"2030-11-20T18:00:00Z","ends_at":"2030-11-20T19:00:00Z"}`
				case "list":
					path = "/api/reservations"
				case "update":
					method, body = "PATCH", `{"note":null}`
				case "confirm", "cancel":
					method, path = "POST", path+"/"+operation
				}
				w := reservationRequest(mux, method, path, body)
				if w.Code != tc.want || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") ||
					(tc.want == 500 && (strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), "password"))) {
					t.Fatalf("public status: %d %s", w.Code, w.Body.String())
				}
			})
		}
	}
}

func TestReservationUnsupportedMethodsHaveAllowWithoutDelete(t *testing.T) {
	mux := reservationTestMux(reservationUseCaseStub{})
	for _, tc := range []struct{ method, path, allow string }{
		{"PATCH", "/api/reservations", "GET, HEAD, POST"}, {"DELETE", "/api/reservations", "GET, HEAD, POST"},
		{"POST", "/api/reservations/9", "GET, HEAD, PATCH"}, {"DELETE", "/api/reservations/9", "GET, HEAD, PATCH"},
		{"GET", "/api/reservations/9/confirm", "POST"}, {"PATCH", "/api/reservations/9/cancel", "POST"},
		{"BREW", "/api/reservations/9", "GET, HEAD, PATCH"}, {"OPTIONS", "/api/reservations/9/cancel", "POST"},
	} {
		w := reservationRequest(mux, tc.method, tc.path, "")
		if w.Code != 405 || w.Header().Get("Allow") != tc.allow || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
			t.Fatalf("method %s %s: %d %v %s", tc.method, tc.path, w.Code, w.Header(), w.Body.String())
		}
	}
}

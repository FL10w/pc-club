package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"myproject/internal/database"
	"myproject/internal/di"
	"myproject/internal/model"
	"myproject/internal/service"
)

type sessionAPIStub struct {
	service.SessionUseCase
	startReserved func(int64, int64, int64, int, string, string, int64) (*model.Session, error)
	get           func(int64) (*model.Session, error)
	list          func(service.SessionFilter) ([]model.Session, error)
	complete      func(int64) error
}

func (s sessionAPIStub) StartSessionWithReservation(_ context.Context, _ database.DB, userID, placeID, tariffID int64, duration int, discount, method string, reservationID int64) (*model.Session, error) {
	return s.startReserved(userID, placeID, tariffID, duration, discount, method, reservationID)
}

func (s sessionAPIStub) GetSession(_ context.Context, _ database.DB, id int64) (*model.Session, error) {
	return s.get(id)
}

func (s sessionAPIStub) ListSessions(_ context.Context, _ database.DB, filter service.SessionFilter) ([]model.Session, error) {
	return s.list(filter)
}

func (s sessionAPIStub) CompleteSession(_ context.Context, _ database.DB, id int64) error {
	return s.complete(id)
}

func sessionTestRequest(stub sessionAPIStub, method, path, body string) *httptest.ResponseRecorder {
	mux := newServerMux(&di.Container{SessionUseCase: stub})
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	return w
}

func TestSessionAPIStartsWithReservationAndKeepsLegacyResponse(t *testing.T) {
	stub := sessionAPIStub{startReserved: func(userID, placeID, tariffID int64, duration int, discount, method string, reservationID int64) (*model.Session, error) {
		if userID != 5 || placeID != 2 || tariffID != 3 || duration != 60 || discount != "VIP20" || method != "balance" || reservationID != 8 {
			t.Fatal("reservation session arguments were not forwarded")
		}
		return &model.Session{SessionID: 17}, nil
	}}
	w := sessionTestRequest(stub, "POST", "/api/sessions", `{"user_id":5,"place_id":2,"tariff_id":3,"duration_minutes":60,"discount_code":"VIP20","payment_method":"balance","reservation_id":8}`)
	var response map[string]int64
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || w.Code != 200 || len(response) != 1 || response["session_id"] != 17 || w.Header().Get("Location") != "/api/sessions/17" {
		t.Fatalf("start: %d %s %v", w.Code, w.Body.String(), w.Header())
	}
}

func TestSessionAPIGetReturnsStoredSnapshotWithNullableFields(t *testing.T) {
	stamp := time.Date(2030, 11, 20, 15, 0, 0, 0, time.UTC)
	for _, valid := range []bool{false, true} {
		stub := sessionAPIStub{get: func(id int64) (*model.Session, error) {
			if id != 17 {
				t.Fatalf("get ID = %d", id)
			}
			return &model.Session{
				SessionID: id, UserID: 5, PlaceID: 2, TariffID: 3,
				ReservationID: sql.NullInt64{Int64: 8, Valid: valid}, DiscountID: sql.NullInt64{Int64: 9, Valid: valid},
				DurationMinutes: 60, StartedAt: stamp, PlannedEndAt: stamp.Add(time.Hour),
				EndedAt:   sql.NullTime{Time: stamp.Add(30 * time.Minute), Valid: valid},
				BasePrice: 300, DiscountAmount: 60, TotalPrice: 240, Status: "active", CreatedAt: stamp,
				UpdatedAt: sql.NullTime{Time: stamp, Valid: valid},
			}, nil
		}}
		w := sessionTestRequest(stub, "GET", "/api/sessions/17", "")
		var response map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || w.Code != 200 || len(response) != 16 || response["base_price"] != float64(300) || response["discount_amount"] != float64(60) || response["total_price"] != float64(240) {
			t.Fatalf("get: %d %s", w.Code, w.Body.String())
		}
		for _, field := range []string{"reservation_id", "discount_id", "ended_at", "updated_at"} {
			if (response[field] != nil) != valid {
				t.Fatalf("nullable %s: %s", field, w.Body.String())
			}
		}
		if valid && (response["reservation_id"] != float64(8) || response["discount_id"] != float64(9) || response["ended_at"] != stamp.Add(30*time.Minute).Format(time.RFC3339)) {
			t.Fatalf("nullable values: %s", w.Body.String())
		}
	}
}

func TestSessionAPIListForwardsEveryFilterAndNormalizesEmptyResults(t *testing.T) {
	for _, status := range []string{"active", "completed", "cancelled"} {
		stub := sessionAPIStub{list: func(filter service.SessionFilter) ([]model.Session, error) {
			if filter.Limit != 10 || filter.Offset != 2 || filter.UserID == nil || *filter.UserID != 5 ||
				filter.PlaceID == nil || *filter.PlaceID != 2 || filter.TariffID == nil || *filter.TariffID != 3 ||
				filter.ReservationID == nil || *filter.ReservationID != 8 || filter.Status == nil || *filter.Status != status {
				t.Fatalf("wrong filters: %+v", filter)
			}
			return nil, nil
		}}
		w := sessionTestRequest(stub, "GET", "/api/sessions?user_id=5&place_id=2&tariff_id=3&reservation_id=8&status="+status+"&limit=10&offset=2", "")
		if w.Code != 200 || strings.TrimSpace(w.Body.String()) != "[]" {
			t.Fatalf("list: %d %s", w.Code, w.Body.String())
		}
	}
	stub := sessionAPIStub{list: func(filter service.SessionFilter) ([]model.Session, error) {
		if filter.Limit != 50 || filter.Offset != 0 || filter.UserID != nil || filter.PlaceID != nil || filter.TariffID != nil || filter.ReservationID != nil || filter.Status != nil {
			t.Fatalf("incorrect defaults: %+v", filter)
		}
		return []model.Session{{SessionID: 17}, {SessionID: 16}}, nil
	}}
	w := sessionTestRequest(stub, "GET", "/api/sessions", "")
	var response []sessionResponse
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || w.Code != 200 || len(response) != 2 || response[0].SessionID != 17 || response[1].SessionID != 16 {
		t.Fatalf("list order: %d %s", w.Code, w.Body.String())
	}
}

func TestSessionAPICompleteAcceptsEmptyActionAndReturnsStatus(t *testing.T) {
	for _, body := range []string{"", " \r\n ", "{}", " { } "} {
		called := false
		stub := sessionAPIStub{complete: func(id int64) error {
			called = true
			if id != 17 {
				t.Fatalf("complete ID = %d", id)
			}
			return nil
		}}
		w := sessionTestRequest(stub, "POST", "/api/sessions/17/complete", body)
		if w.Code != 200 || !called || strings.TrimSpace(w.Body.String()) != `{"status":"completed"}` {
			t.Fatalf("complete: %d %s", w.Code, w.Body.String())
		}
	}
}

func TestSessionAPIRejectsMalformedInputsWithoutCallingUseCase(t *testing.T) {
	stub := sessionAPIStub{}
	for _, body := range []string{
		"", "null", "[]", "false", "{", "{} {}", `{"unknown":1}`, `{"user_id":null}`, `{"user_id":"1"}`,
		`{"duration_minutes":1.5}`, `{"reservation_id":null}`, `{"reservation_id":0}`, `{"reservation_id":-1}`,
		`{"reservation_id":"8"}`, `{"reservation_id":9223372036854775808}`, `{"payment_method":null}`,
		`{"discount_code":"` + strings.Repeat("a", 1<<20) + `"}`,
	} {
		w := sessionTestRequest(stub, "POST", "/api/sessions", body)
		if w.Code != 400 {
			t.Fatalf("invalid start %q: %d %s", body[:min(len(body), 100)], w.Code, w.Body.String())
		}
	}
	for _, id := range []string{"bad", "0", "-1", "9223372036854775808"} {
		for _, action := range []struct{ method, suffix string }{{"GET", ""}, {"POST", "/complete"}} {
			if w := sessionTestRequest(stub, action.method, "/api/sessions/"+id+action.suffix, ""); w.Code != 400 {
				t.Fatalf("invalid ID %s%s: %d", id, action.suffix, w.Code)
			}
		}
	}
	for _, body := range []string{"null", "[]", "false", `{"status":"completed"}`, `{"ended_at":null}`, "{} {}", "{", strings.Repeat(" ", (1<<20)+1)} {
		if w := sessionTestRequest(stub, "POST", "/api/sessions/17/complete", body); w.Code != 400 {
			t.Fatalf("invalid completion %q: %d", body[:min(len(body), 100)], w.Code)
		}
	}
}

func TestSessionAPIRejectsUnknownDuplicateAndInvalidFilters(t *testing.T) {
	for _, query := range []string{
		"?limit=0", "?limit=101", "?limit=", "?limit=a", "?limit=1&limit=2", "?offset=-1", "?offset=", "?offset=0&offset=1",
		"?user_id=0", "?user_id=-1", "?user_id=", "?user_id=bad", "?user_id=9223372036854775808", "?user_id=1&user_id=2",
		"?place_id=0", "?place_id=-1", "?place_id=", "?place_id=bad", "?place_id=1&place_id=2",
		"?tariff_id=0", "?tariff_id=-1", "?tariff_id=", "?tariff_id=bad", "?tariff_id=1&tariff_id=2",
		"?reservation_id=0", "?reservation_id=-1", "?reservation_id=", "?reservation_id=bad", "?reservation_id=1&reservation_id=2",
		"?status=", "?status=pending", "?status=active&status=completed", "?unknown=1", "?limit=%ZZ", "?offset=0;extra=1",
	} {
		if w := sessionTestRequest(sessionAPIStub{}, "GET", "/api/sessions"+query, ""); w.Code != 400 {
			t.Fatalf("invalid query %s: %d", query, w.Code)
		}
	}
}

func TestSessionAPIErrorsAreMappedAndDoNotExposeWrappedDetails(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want int
	}{
		{service.ErrInvalidUserID, 400}, {service.ErrInvalidSessionInput, 400}, {service.ErrInvalidSessionID, 400}, {service.ErrInvalidReservationID, 400}, {service.ErrInvalidSessionFilter, 400}, {service.ErrInvalidPagination, 400},
		{service.ErrUserNotFound, 404}, {service.ErrTariffNotFound, 404}, {service.ErrSessionNotFound, 404}, {service.ErrReservationNotFound, 404},
		{service.ErrAlreadyActiveSession, 409}, {service.ErrPlaceUnavailable, 409}, {service.ErrSessionPaymentConflict, 409}, {service.ErrSessionNotActive, 409}, {service.ErrSessionConflict, 409}, {service.ErrReservationNotApplicable, 409},
		{service.ErrDurationMismatch, 422}, {service.ErrDiscountNotApplicable, 422}, {service.ErrInvalidPaymentMethod, 422}, {service.ErrPlaceNotFound, 422}, {service.ErrUserBlocked, 422}, {service.ErrTariffNotApplicable, 422}, {service.ErrInvalidSessionPrice, 422}, {service.ErrInsufficientBalance, 422},
		{errors.New("private database password"), 500},
	} {
		for _, operation := range []string{"get", "list", "complete", "reserved start"} {
			t.Run(fmt.Sprintf("%s/%v", operation, tc.err), func(t *testing.T) {
				failure := fmt.Errorf("private database password: %w", tc.err)
				stub := sessionAPIStub{
					get:      func(int64) (*model.Session, error) { return nil, failure },
					list:     func(service.SessionFilter) ([]model.Session, error) { return nil, failure },
					complete: func(int64) error { return failure },
					startReserved: func(int64, int64, int64, int, string, string, int64) (*model.Session, error) {
						return nil, failure
					},
				}
				method, path, body := "GET", "/api/sessions/17", ""
				switch operation {
				case "list":
					path = "/api/sessions"
				case "complete":
					method, path = "POST", path+"/complete"
				case "reserved start":
					method, path, body = "POST", "/api/sessions", `{"reservation_id":8}`
				}
				w := sessionTestRequest(stub, method, path, body)
				if w.Code != tc.want || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") || strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), "password") {
					t.Fatalf("public error: %d %s", w.Code, w.Body.String())
				}
			})
		}
	}
}

func TestSessionAPIUnsupportedMethodsHaveAllowHeaders(t *testing.T) {
	for _, tc := range []struct{ method, path, allow string }{
		{"DELETE", "/api/sessions", "GET, HEAD, POST"}, {"PATCH", "/api/sessions", "GET, HEAD, POST"},
		{"POST", "/api/sessions/17", "GET, HEAD"}, {"DELETE", "/api/sessions/17", "GET, HEAD"},
		{"GET", "/api/sessions/17/complete", "POST"}, {"PATCH", "/api/sessions/17/complete", "POST"},
	} {
		w := sessionTestRequest(sessionAPIStub{}, tc.method, tc.path, "")
		if w.Code != 405 || w.Header().Get("Allow") != tc.allow || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
			t.Fatalf("unsupported %s %s: %d %v", tc.method, tc.path, w.Code, w.Header())
		}
	}
}

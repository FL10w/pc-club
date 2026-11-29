package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"myproject/internal/api"
	"myproject/internal/database"
	"myproject/internal/di"
	"myproject/internal/model"
	"myproject/internal/service"
)

func request(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	return w
}

func checkError(t *testing.T, w *httptest.ResponseRecorder, status int, message string) {
	t.Helper()
	var body map[string]string
	if w.Code != status || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") ||
		json.Unmarshal(w.Body.Bytes(), &body) != nil || !maps.Equal(body, map[string]string{"error": message}) {
		t.Fatalf("want %d JSON error %q, got %d %s", status, message, w.Code, w.Body.String())
	}
}

func TestPatchRejectsInvalidBody(t *testing.T) {
	mux := api.New(nil)
	for _, tc := range []struct{ name, body, message string }{
		{"malformed", `{`, "invalid or oversized reservation JSON body"},
		{"oversized", `{"note":"` + strings.Repeat("x", 1<<20) + `"}`, "invalid or oversized reservation JSON body"},
		{"array", `[]`, "JSON body must be an object"},
		{"second object", `{} {}`, "provide exactly one JSON object"},
		{"trailing junk", `{} !`, "provide exactly one JSON object"},
		{"unknown field", `{"extra":true}`, "unknown reservation field"},
		{"wrong type", `{"place_id":"1"}`, "invalid reservation field type or unknown field"},
		{"non-nullable", `{"place_id":null}`, "only note may be null"},
		{"empty patch", `{}`, "provide at least one reservation field"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkError(t, request(mux, "PATCH", "/api/reservations/1", tc.body), 400, tc.message)
		})
	}
}

func TestIDsAndMethods(t *testing.T) {
	mux := api.New(nil)
	for _, id := range []string{"abc", "0", "-1", "9223372036854775808"} {
		checkError(t, request(mux, "GET", "/api/places/"+id, ""), 400, "place id must be a positive integer")
	}
	const available = "/api/places/available"
	checkError(t, request(mux, "GET", available, ""), 400, "starts_at and ends_at are required")
	for _, tc := range []struct{ method, path, allow string }{
		{"PUT", "/api/places", "GET, HEAD, POST"},
		{"POST", "/api/places/1", "DELETE, GET, HEAD, PATCH"},
		{"POST", available, "GET, HEAD"},
		{"PATCH", available, "GET, HEAD"},
		{"DELETE", available, "GET, HEAD"},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			w := request(mux, tc.method, tc.path, "")
			checkError(t, w, 405, "method not allowed")
			if got := w.Header().Get("Allow"); got != tc.allow {
				t.Errorf("Allow = %q, want %q", got, tc.allow)
			}
		})
	}
}

func TestQueryTimestampsRejectNonRFC3339(t *testing.T) {
	mux := api.New(nil)
	const valid = "2030-02-28T12:00:00Z"
	for _, invalid := range []string{"2030-02-30T11:00:00Z", "2030-02-28T11:00:00", "2030-02-28T11:00:00,5Z", "2030-02-28T11:00:00+24:00", "2030-02-28T11:00:00+03:60"} {
		t.Run(invalid, func(t *testing.T) {
			available := url.Values{"starts_at": {valid}, "ends_at": {invalid}}
			checkError(t, request(mux, "GET", "/api/places/available?"+available.Encode(), ""), 400, "starts_at and ends_at must use RFC3339 with a valid time zone")
			report := url.Values{"from": {invalid}, "to": {valid}}
			checkError(t, request(mux, "GET", "/api/reports/zone-utilization?"+report.Encode(), ""), 400, "from and to are required RFC3339 timestamps with a valid time zone")
		})
	}
}

type patchProbe struct {
	service.ReservationUseCase
	input service.UpdateReservationInput
	id    int64
	err   error
}

func (p *patchProbe) UpdateReservation(_ context.Context, _ database.DB, id int64, input service.UpdateReservationInput) (*model.Reservation, error) {
	p.id, p.input = id, input
	return &model.Reservation{ReservationID: id}, p.err
}

func TestPatchDistinguishesOmissionFromNull(t *testing.T) {
	for _, tc := range []struct {
		body string
		want service.UpdateReservationInput
	}{
		{`{"place_id":2}`, service.UpdateReservationInput{PlaceID: new(int64(2))}},
		{`{"note":null}`, service.UpdateReservationInput{NoteSet: true}},
		{`{"note":""}`, service.UpdateReservationInput{NoteSet: true, Note: new("")}},
	} {
		p := &patchProbe{}
		w := request(api.New(&di.Container{Reservations: p}), "PATCH", "/api/reservations/7", tc.body)
		if w.Code != 200 || p.id != 7 || !reflect.DeepEqual(p.input, tc.want) {
			t.Errorf("PATCH %s: status=%d id=%d input=%+v", tc.body, w.Code, p.id, p.input)
		}
	}
}

func TestPublicErrors(t *testing.T) {
	private := errors.New("private database detail")
	for _, tc := range []struct {
		err                 error
		status              int
		message, retryAfter string
	}{
		{errors.Join(service.ErrTransactionRetryable, private), 503, service.ErrTransactionRetryable.Error(), "1"},
		{errors.Join(service.ErrReservationConflict, private), 409, service.ErrReservationConflict.Error(), ""},
		{private, 500, "internal server error", ""},
	} {
		mux := api.New(&di.Container{Reservations: &patchProbe{err: tc.err}})
		w := request(mux, "PATCH", "/api/reservations/7", `{"note":null}`)
		checkError(t, w, tc.status, tc.message)
		if got := w.Header().Get("Retry-After"); got != tc.retryAfter {
			t.Errorf("%d: Retry-After = %q, want %q", tc.status, got, tc.retryAfter)
		}
	}
}

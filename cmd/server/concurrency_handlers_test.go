package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"myproject/internal/di"
	"myproject/internal/model"
	"myproject/internal/service"
)

func TestConcurrencyHTTPDistinguishesTemporaryErrorsFromBusinessConflicts(t *testing.T) {
	for _, tc := range []struct {
		name       string
		err        error
		status     int
		retryAfter string
	}{
		{"temporary", errors.Join(service.ErrTransactionRetryable, errors.New("private PostgreSQL host/password and deadlock detail")), 503, "1"},
		{"permanent booking overlap", service.ErrReservationConflict, 409, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bookingErr, sessionErr := tc.err, tc.err
			if tc.status == 409 {
				bookingErr, sessionErr = service.ErrReservationConflict, service.ErrPlaceUnavailable
			}
			booking := reservationUseCaseStub{
				create:  func(service.CreateReservationInput) (*model.Reservation, error) { return nil, bookingErr },
				update:  func(int64, service.UpdateReservationInput) (*model.Reservation, error) { return nil, bookingErr },
				confirm: func(int64) (*model.Reservation, error) { return nil, bookingErr },
				cancel:  func(int64) (*model.Reservation, error) { return nil, bookingErr },
			}
			session := sessionAPIStub{
				startReserved: func(int64, int64, int64, int, string, string, int64) (*model.Session, error) { return nil, sessionErr },
				complete:      func(int64) error { return sessionErr },
			}
			mux := newServerMux(&di.Container{ReservationUseCase: booking, SessionUseCase: session})
			for _, request := range []struct{ method, path, body string }{
				{"POST", "/api/reservations", `{"user_id":1,"place_id":2,"starts_at":"2030-11-20T15:00:00Z","ends_at":"2030-11-20T16:00:00Z"}`},
				{"PATCH", "/api/reservations/1", `{"note":"Update"}`},
				{"POST", "/api/reservations/1/confirm", ""},
				{"POST", "/api/reservations/1/cancel", ""},
				{"POST", "/api/sessions", `{"user_id":1,"place_id":2,"tariff_id":3,"duration_minutes":60,"payment_method":"balance","reservation_id":4}`},
				{"POST", "/api/sessions/1/complete", ""},
			} {
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, httptest.NewRequest(request.method, request.path, strings.NewReader(request.body)))
				if w.Code != tc.status || w.Header().Get("Retry-After") != tc.retryAfter {
					t.Fatalf("%s %s: status=%d Retry-After=%q body=%s", request.method, request.path, w.Code, w.Header().Get("Retry-After"), w.Body.String())
				}
				var body map[string]string
				if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body["error"] == "" {
					t.Fatalf("expected JSON error: %s", w.Body.String())
				}
				if strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), "PostgreSQL") || strings.Contains(w.Body.String(), "password") {
					t.Fatalf("database details leaked: %s", w.Body.String())
				}
				if tc.status == http.StatusServiceUnavailable && body["error"] != service.ErrTransactionRetryable.Error() {
					t.Fatalf("unstable public temporary error: %s", w.Body.String())
				}
			}
		})
	}
}

func TestOpenAPIConcurrencyErrorsKeepRetryableAndBusinessOutcomesSeparate(t *testing.T) {
	doc := docsTestDocument(t)
	paths := doc["paths"].(map[string]any)
	for _, route := range []struct{ path, method string }{
		{"/api/reservations", "post"},
		{"/api/reservations/{id}", "patch"},
		{"/api/reservations/{id}/confirm", "post"},
		{"/api/reservations/{id}/cancel", "post"},
		{"/api/sessions", "post"},
		{"/api/sessions/{id}/complete", "post"},
	} {
		op := paths[route.path].(map[string]any)[route.method].(map[string]any)
		responses := op["responses"].(map[string]any)
		if responses["409"] == nil || responses["503"].(map[string]any)["$ref"] != "#/components/responses/TransactionRetryable" {
			t.Fatalf("missing separate conflict/retry responses on %s %s", route.method, route.path)
		}
	}
	response := doc["components"].(map[string]any)["responses"].(map[string]any)["TransactionRetryable"].(map[string]any)
	if response["headers"].(map[string]any)["Retry-After"].(map[string]any)["example"] != float64(1) {
		t.Fatal("OpenAPI must describe Retry-After: 1")
	}
	message := response["content"].(map[string]any)["application/json"].(map[string]any)["example"].(map[string]any)["error"]
	if message != service.ErrTransactionRetryable.Error() {
		t.Fatalf("OpenAPI temporary error differs from the public response: %v", message)
	}
}

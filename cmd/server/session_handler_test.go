package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"myproject/internal/database"
	"myproject/internal/di"
	"myproject/internal/model"
	"myproject/internal/service"
)

type sessionHandlerStub struct {
	service.SessionUseCase
	start func(int64, int64, int64, int, string, string) (*model.Session, error)
}

func (s sessionHandlerStub) StartSession(_ context.Context, _ database.DB, userID, placeID, tariffID int64, duration int, discount, method string) (*model.Session, error) {
	return s.start(userID, placeID, tariffID, duration, discount, method)
}

func TestSessionHandlerPassesWalletRequest(t *testing.T) {
	stub := sessionHandlerStub{start: func(userID, placeID, tariffID int64, duration int, discount, method string) (*model.Session, error) {
		if userID != 5 || placeID != 2 || tariffID != 3 || duration != 60 || discount != "VIP20" || method != "balance" {
			t.Fatal("session request was not forwarded to the use case correctly")
		}
		return &model.Session{SessionID: 17}, nil
	}}
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/sessions", strings.NewReader(
		`{"user_id":5,"place_id":2,"tariff_id":3,"duration_minutes":60,"discount_code":"VIP20","payment_method":"balance"}`))
	handleSession(&di.Container{SessionUseCase: stub}).ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.HasPrefix(response.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("unexpected HTTP response: %d %s", response.Code, response.Body.String())
	}
	var result map[string]int64
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || result["session_id"] != 17 {
		t.Fatalf("unexpected session response: %s", response.Body.String())
	}
}

func TestSessionHandlerErrorStatuses(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		status int
	}{
		{"insufficient balance", service.ErrInsufficientBalance, http.StatusUnprocessableEntity},
		{"wrapped insufficient balance", errors.Join(errors.New("ledger"), service.ErrInsufficientBalance), http.StatusUnprocessableEntity},
		{"already active", service.ErrAlreadyActiveSession, http.StatusConflict},
		{"place occupied", service.ErrPlaceUnavailable, http.StatusConflict},
		{"payment conflict", service.ErrSessionPaymentConflict, http.StatusConflict},
		{"missing user", service.ErrUserNotFound, http.StatusNotFound},
		{"missing tariff", service.ErrTariffNotFound, http.StatusNotFound},
		{"invalid user ID", service.ErrInvalidUserID, http.StatusBadRequest},
		{"invalid session", service.ErrInvalidSessionInput, http.StatusBadRequest},
		{"blocked user", service.ErrUserBlocked, http.StatusUnprocessableEntity},
		{"inapplicable tariff", service.ErrTariffNotApplicable, http.StatusUnprocessableEntity},
		{"invalid price", service.ErrInvalidSessionPrice, http.StatusUnprocessableEntity},
		{"invalid discount", service.ErrDiscountNotApplicable, http.StatusUnprocessableEntity},
		{"database unavailable", errors.New("private database connection details"), http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := sessionHandlerStub{start: func(int64, int64, int64, int, string, string) (*model.Session, error) {
				return nil, tc.err
			}}
			response := httptest.NewRecorder()
			handleSession(&di.Container{SessionUseCase: stub}).ServeHTTP(response,
				httptest.NewRequest(http.MethodPost, "/api/sessions", strings.NewReader(`{}`)))
			if response.Code != tc.status {
				t.Fatalf("HTTP status = %d, want %d", response.Code, tc.status)
			}
			if tc.status == http.StatusInternalServerError && strings.Contains(response.Body.String(), "private") {
				t.Fatal("internal database error was exposed to the client")
			}
		})
	}
}

func TestSessionHandlerRejectsBadRequests(t *testing.T) {
	for _, tc := range []struct {
		method, body string
		status       int
	}{
		{http.MethodGet, "", http.StatusMethodNotAllowed},
		{http.MethodPost, "{", http.StatusBadRequest},
	} {
		response := httptest.NewRecorder()
		handleSession(&di.Container{}).ServeHTTP(response,
			httptest.NewRequest(tc.method, "/api/sessions", strings.NewReader(tc.body)))
		if response.Code != tc.status {
			t.Fatalf("HTTP status = %d, want %d", response.Code, tc.status)
		}
		if tc.status == http.StatusMethodNotAllowed && response.Header().Get("Allow") != http.MethodPost {
			t.Fatal("missing Allow: POST")
		}
	}
}

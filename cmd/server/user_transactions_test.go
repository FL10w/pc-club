package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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

type transactionsBalanceStub struct {
	service.BalanceUseCase
	list func(int64, int, int) ([]model.BalanceTransaction, error)
}

func (s transactionsBalanceStub) ListTransactions(_ context.Context, _ database.DB, userID int64, limit, offset int) ([]model.BalanceTransaction, error) {
	return s.list(userID, limit, offset)
}

func transactionsMux(stub transactionsBalanceStub) *http.ServeMux {
	mux := http.NewServeMux()
	registerUserRoutes(mux, &di.Container{BalanceUseCase: stub})
	return mux
}

func transactionRequest(mux *http.ServeMux, method, path string) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest(method, path, nil))
	return response
}

func TestTransactionsRouteReturnsPublicFieldsAndNullablePayment(t *testing.T) {
	newest := time.Date(2026, time.November, 15, 13, 0, 0, 0, time.UTC)
	entries := []model.BalanceTransaction{
		{TransactionID: 17, UserID: 5, TransactionType: "adjustment", Amount: 0.29, BalanceAfter: 300.29, CreatedAt: newest},
		{TransactionID: 16, UserID: 5, PaymentID: sql.NullInt64{Int64: 13, Valid: true}, TransactionType: "session_payment", Amount: -200, BalanceAfter: 300, CreatedAt: newest},
		{TransactionID: 15, UserID: 5, PaymentID: sql.NullInt64{Int64: 12, Valid: true}, TransactionType: "topup", Amount: 500, BalanceAfter: 500, CreatedAt: newest.Add(-time.Hour)},
	}
	mux := transactionsMux(transactionsBalanceStub{list: func(userID int64, limit, offset int) ([]model.BalanceTransaction, error) {
		if userID != 5 || limit != 50 || offset != 0 {
			t.Fatalf("unexpected history arguments: %d/%d/%d", userID, limit, offset)
		}
		return entries, nil
	}})
	response := transactionRequest(mux, http.MethodGet, "/api/users/5/transactions")
	if response.Code != http.StatusOK || !strings.HasPrefix(response.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("unexpected history response: %d %s", response.Code, response.Body.String())
	}
	var got []map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("history length = %d, want 3", len(got))
	}
	for i, entry := range entries {
		if len(got[i]) != 7 || got[i]["transaction_id"] != float64(entry.TransactionID) ||
			got[i]["user_id"] != float64(5) || got[i]["transaction_type"] != entry.TransactionType ||
			got[i]["amount"] != entry.Amount || got[i]["balance_after"] != entry.BalanceAfter ||
			got[i]["created_at"] != entry.CreatedAt.Format(time.RFC3339) {
			t.Fatalf("history row changed or omitted fields: %v", got[i])
		}
	}
	if value, present := got[0]["payment_id"]; !present || value != nil {
		t.Fatalf("SQL NULL payment_id must be present as JSON null: %v", got[0])
	}
	if got[1]["payment_id"] != float64(13) || got[2]["payment_id"] != float64(12) {
		t.Fatalf("payment IDs changed: %v", got)
	}
}

func TestTransactionsRoutePaginationAndEmptyHistory(t *testing.T) {
	for _, tc := range []struct {
		name, query   string
		limit, offset int
		entries       []model.BalanceTransaction
	}{
		{"defaults with nil result", "", 50, 0, nil},
		{"explicit page", "?limit=2&offset=3", 2, 3, []model.BalanceTransaction{}},
		{"maximum page", "?limit=100&offset=0", 100, 0, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := transactionsMux(transactionsBalanceStub{list: func(userID int64, limit, offset int) ([]model.BalanceTransaction, error) {
				if userID != 5 || limit != tc.limit || offset != tc.offset {
					t.Fatalf("unexpected history arguments: %d/%d/%d", userID, limit, offset)
				}
				return tc.entries, nil
			}})
			response := transactionRequest(mux, http.MethodGet, "/api/users/5/transactions"+tc.query)
			if response.Code != http.StatusOK || strings.TrimSpace(response.Body.String()) != "[]" {
				t.Fatalf("empty history must be []: %d %s", response.Code, response.Body.String())
			}
		})
	}
}

func TestTransactionsRouteRejectsInvalidIDOrPaginationBeforeService(t *testing.T) {
	for _, path := range []string{
		"/api/users/0/transactions", "/api/users/-1/transactions", "/api/users/abc/transactions",
		"/api/users/9223372036854775808/transactions",
		"/api/users/5/transactions?limit=0", "/api/users/5/transactions?limit=-1",
		"/api/users/5/transactions?limit=101", "/api/users/5/transactions?limit=abc",
		"/api/users/5/transactions?limit=", "/api/users/5/transactions?limit=1&limit=2",
		"/api/users/5/transactions?limit=9999999999999999999999",
		"/api/users/5/transactions?offset=-1", "/api/users/5/transactions?offset=abc",
		"/api/users/5/transactions?offset=", "/api/users/5/transactions?offset=1&offset=2",
		"/api/users/5/transactions?offset=9999999999999999999999",
	} {
		t.Run(path, func(t *testing.T) {
			mux := transactionsMux(transactionsBalanceStub{list: func(int64, int, int) ([]model.BalanceTransaction, error) {
				t.Fatal("invalid input reached the service")
				return nil, nil
			}})
			response := transactionRequest(mux, http.MethodGet, path)
			if response.Code != http.StatusBadRequest {
				t.Fatalf("HTTP status = %d, want 400; body=%s", response.Code, response.Body.String())
			}
		})
	}
}

func TestTransactionsRouteMapsServiceErrors(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		status int
	}{
		{"missing user", service.ErrUserNotFound, http.StatusNotFound},
		{"wrapped missing user", errors.Join(errors.New("lookup"), service.ErrUserNotFound), http.StatusNotFound},
		{"invalid ID", service.ErrInvalidUserID, http.StatusBadRequest},
		{"invalid pagination", service.ErrInvalidPagination, http.StatusBadRequest},
		{"database error", errors.New("private PostgreSQL connection details"), http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := transactionsMux(transactionsBalanceStub{list: func(int64, int, int) ([]model.BalanceTransaction, error) {
				return nil, tc.err
			}})
			response := transactionRequest(mux, http.MethodGet, "/api/users/5/transactions")
			if response.Code != tc.status || !strings.HasPrefix(response.Header().Get("Content-Type"), "application/json") {
				t.Fatalf("unexpected HTTP error: %d %s", response.Code, response.Body.String())
			}
			var got map[string]string
			if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if tc.status == http.StatusInternalServerError && got["error"] != "internal server error" {
				t.Fatalf("internal database details leaked: %s", response.Body.String())
			}
		})
	}
}

func TestTransactionsRouteRejectsWrites(t *testing.T) {
	for _, method := range []string{http.MethodPost, http.MethodPatch, http.MethodDelete, http.MethodPut} {
		t.Run(method, func(t *testing.T) {
			response := transactionRequest(transactionsMux(transactionsBalanceStub{}), method, "/api/users/5/transactions")
			if response.Code != http.StatusMethodNotAllowed || response.Header().Get("Allow") != "GET, HEAD" {
				t.Fatalf("write method was not rejected: %d Allow=%q", response.Code, response.Header().Get("Allow"))
			}
		})
	}
}

package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"myproject/internal/database"
	"myproject/internal/di"
	"myproject/internal/model"
	"myproject/internal/service"
)

type orderPaymentStub struct {
	service.OrderUseCase
	pay func(int64, string) (*model.OrderDetails, error)
}

func (s orderPaymentStub) PayOrder(_ context.Context, _ database.DB, id int64, method string) (*model.OrderDetails, error) {
	return s.pay(id, method)
}

func orderPaymentMux(stub orderPaymentStub) *http.ServeMux {
	mux := http.NewServeMux()
	registerOrderRoutes(mux, &di.Container{OrderUseCase: stub})
	return mux
}

func TestOrderPaymentRouteForwardsAllSupportedMethods(t *testing.T) {
	for _, method := range []string{"cash", "card", "balance"} {
		t.Run(method, func(t *testing.T) {
			called := false
			mux := orderPaymentMux(orderPaymentStub{pay: func(id int64, gotMethod string) (*model.OrderDetails, error) {
				called = true
				if id != 9 || gotMethod != method {
					t.Fatalf("unexpected payment arguments: %d/%q", id, gotMethod)
				}
				order := orderFixtureResponse()
				order.Order.Status = "paid"
				order.Order.PaidAt = sql.NullTime{Time: order.Order.CreatedAt, Valid: true}
				return order, nil
			}})
			response := orderRequest(mux, http.MethodPost, "/api/orders/9/pay", `{"payment_method":"`+method+`"}`)
			if !called || response.Code != http.StatusOK || !strings.HasPrefix(response.Header().Get("Content-Type"), "application/json") {
				t.Fatalf("unexpected payment response: called=%v status=%d body=%s", called, response.Code, response.Body.String())
			}
			var result orderResponse
			if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || result.OrderID != 9 ||
				result.Status != "paid" || result.PaidAt == nil || result.TotalAmount != 201.25 || len(result.Items) != 2 {
				t.Fatalf("paid order DTO lost data: %s, error=%v", response.Body.String(), err)
			}
		})
	}
}

func TestOrderPaymentRouteRejectsInvalidRequestsBeforeService(t *testing.T) {
	for _, tc := range []struct {
		name, path, body string
	}{
		{"zero ID", "/api/orders/0/pay", `{"payment_method":"cash"}`},
		{"negative ID", "/api/orders/-1/pay", `{"payment_method":"cash"}`},
		{"nonnumeric ID", "/api/orders/no/pay", `{"payment_method":"cash"}`},
		{"overflow ID", "/api/orders/9223372036854775808/pay", `{"payment_method":"cash"}`},
		{"malformed JSON", "/api/orders/9/pay", `{`},
		{"empty body", "/api/orders/9/pay", ``},
		{"non-object", "/api/orders/9/pay", `[]`},
		{"null object", "/api/orders/9/pay", `null`},
		{"null method", "/api/orders/9/pay", `{"payment_method":null}`},
		{"wrong method type", "/api/orders/9/pay", `{"payment_method":5}`},
		{"unknown method field", "/api/orders/9/pay", `{"method":"cash"}`},
		{"client amount", "/api/orders/9/pay", `{"payment_method":"cash","amount":1}`},
		{"client status", "/api/orders/9/pay", `{"payment_method":"cash","status":"paid"}`},
		{"client price", "/api/orders/9/pay", `{"payment_method":"cash","unit_price":1}`},
		{"multiple objects", "/api/orders/9/pay", `{"payment_method":"cash"}{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := orderPaymentMux(orderPaymentStub{pay: func(int64, string) (*model.OrderDetails, error) {
				t.Fatal("invalid request reached the payment service")
				return nil, nil
			}})
			response := orderRequest(mux, http.MethodPost, tc.path, tc.body)
			if response.Code != http.StatusBadRequest {
				t.Fatalf("HTTP status = %d, want 400; body=%s", response.Code, response.Body.String())
			}
		})
	}
}

func TestOrderPaymentRouteMapsDomainAndStorageErrors(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		err        error
		status     int
	}{
		{"missing method", `{}`, service.ErrInvalidPaymentMethod, http.StatusUnprocessableEntity},
		{"invalid method", `{"payment_method":"free"}`, service.ErrInvalidPaymentMethod, http.StatusUnprocessableEntity},
		{"missing order", `{"payment_method":"cash"}`, service.ErrOrderNotFound, http.StatusNotFound},
		{"insufficient funds", `{"payment_method":"balance"}`, service.ErrInsufficientBalance, http.StatusUnprocessableEntity},
		{"wrapped shortage", `{"payment_method":"balance"}`, errors.Join(errors.New("private context"), service.ErrInsufficientBalance), http.StatusUnprocessableEntity},
		{"insufficient stock", `{"payment_method":"cash"}`, service.ErrOrderInsufficientStock, http.StatusUnprocessableEntity},
		{"inactive product", `{"payment_method":"cash"}`, service.ErrOrderProductInactive, http.StatusUnprocessableEntity},
		{"zero total", `{"payment_method":"cash"}`, service.ErrOrderZeroTotal, http.StatusUnprocessableEntity},
		{"already paid", `{"payment_method":"cash"}`, service.ErrOrderStateConflict, http.StatusConflict},
		{"concurrent payment", `{"payment_method":"cash"}`, service.ErrOrderPaymentConflict, http.StatusConflict},
		{"storage error", `{"payment_method":"cash"}`, errors.New("private PostgreSQL details"), http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := orderPaymentMux(orderPaymentStub{pay: func(int64, string) (*model.OrderDetails, error) {
				return nil, tc.err
			}})
			response := orderRequest(mux, http.MethodPost, "/api/orders/9/pay", tc.body)
			if response.Code != tc.status || !strings.HasPrefix(response.Header().Get("Content-Type"), "application/json") {
				t.Fatalf("unexpected HTTP error: %d %s", response.Code, response.Body.String())
			}
			var result map[string]string
			if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if result["error"] == "" || strings.Contains(response.Body.String(), "private") {
				t.Fatalf("missing safe error or leaked internal details: %s", response.Body.String())
			}
		})
	}
}

func TestOrderPaymentRouteOnlyAcceptsPost(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodPatch, http.MethodDelete, http.MethodPut} {
		response := orderRequest(orderPaymentMux(orderPaymentStub{}), method, "/api/orders/9/pay", "")
		if response.Code != http.StatusMethodNotAllowed || response.Header().Get("Allow") != http.MethodPost {
			t.Fatalf("method %s: unexpected HTTP status=%d Allow=%q", method, response.Code, response.Header().Get("Allow"))
		}
	}
}

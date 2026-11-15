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

type orderUseCaseStub struct {
	service.OrderUseCase
	create func(service.CreateOrderInput) (*model.OrderDetails, error)
	get    func(int64) (*model.OrderDetails, error)
	list   func(int, int) ([]model.OrderDetails, error)
	user   func(int64, int, int) ([]model.OrderDetails, error)
	update func(int64, service.UpdateOrderInput) (*model.OrderDetails, error)
	cancel func(int64) error
}

func (s orderUseCaseStub) CreateOrder(_ context.Context, _ database.DB, input service.CreateOrderInput) (*model.OrderDetails, error) {
	return s.create(input)
}
func (s orderUseCaseStub) GetOrder(_ context.Context, _ database.DB, id int64) (*model.OrderDetails, error) {
	return s.get(id)
}
func (s orderUseCaseStub) ListOrders(_ context.Context, _ database.DB, limit, offset int) ([]model.OrderDetails, error) {
	return s.list(limit, offset)
}
func (s orderUseCaseStub) ListUserOrders(_ context.Context, _ database.DB, id int64, limit, offset int) ([]model.OrderDetails, error) {
	return s.user(id, limit, offset)
}
func (s orderUseCaseStub) UpdateOrder(_ context.Context, _ database.DB, id int64, input service.UpdateOrderInput) (*model.OrderDetails, error) {
	return s.update(id, input)
}
func (s orderUseCaseStub) CancelOrder(_ context.Context, _ database.DB, id int64) error {
	return s.cancel(id)
}

func orderTestMux(stub orderUseCaseStub) *http.ServeMux {
	mux := http.NewServeMux()
	registerOrderRoutes(mux, &di.Container{OrderUseCase: stub})
	return mux
}

func orderRequest(mux *http.ServeMux, method, path, body string) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest(method, path, strings.NewReader(body)))
	return response
}

func orderFixtureResponse() *model.OrderDetails {
	stamp := time.Date(2026, time.November, 15, 12, 0, 0, 0, time.UTC)
	return &model.OrderDetails{
		Order: model.FoodOrder{OrderID: 9, UserID: 5, Status: "new", CreatedAt: stamp},
		Items: []model.OrderItem{
			{OrderItemID: 20, OrderID: 9, ProductID: 1, Quantity: 2, UnitPrice: 80.50, CreatedAt: stamp},
			{OrderItemID: 21, OrderID: 9, ProductID: 2, Quantity: 1, UnitPrice: 40.25, CreatedAt: stamp},
		},
		TotalAmount: 201.25,
	}
}

func TestOrderCreateForwardsMultipleItemsAndReturnsSnapshot(t *testing.T) {
	mux := orderTestMux(orderUseCaseStub{create: func(input service.CreateOrderInput) (*model.OrderDetails, error) {
		if input.UserID != 5 || len(input.Items) != 2 || input.Items[0].ProductID != 1 || input.Items[0].Quantity != 2 ||
			input.Items[1].ProductID != 2 || input.Items[1].Quantity != 1 || input.Note == nil || *input.Note != "deliver" {
			t.Fatalf("order request was changed: %+v", input)
		}
		return orderFixtureResponse(), nil
	}})
	response := orderRequest(mux, http.MethodPost, "/api/orders", `{"user_id":5,"items":[{"product_id":1,"quantity":2},{"product_id":2,"quantity":1}],"note":"deliver"}`)
	if response.Code != http.StatusCreated || response.Header().Get("Location") != "/api/orders/9" ||
		!strings.HasPrefix(response.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("unexpected create response: %d %s", response.Code, response.Body.String())
	}
	var result orderResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || result.TotalAmount != 201.25 ||
		len(result.Items) != 2 || result.Items[0].UnitPrice != 80.50 || result.Items[1].Quantity != 1 {
		t.Fatalf("stored prices or order items were lost: %s", response.Body.String())
	}
}

func TestOrderGetNullableFieldsAndItemDates(t *testing.T) {
	for _, valid := range []bool{false, true} {
		t.Run(map[bool]string{false: "null", true: "present"}[valid], func(t *testing.T) {
			fixture := orderFixtureResponse()
			stamp := fixture.Order.CreatedAt
			fixture.Order.SessionID = sql.NullInt64{Int64: 3, Valid: valid}
			fixture.Order.Note = sql.NullString{String: "note", Valid: valid}
			fixture.Order.UpdatedAt = sql.NullTime{Time: stamp, Valid: valid}
			fixture.Order.PaidAt = sql.NullTime{Time: stamp, Valid: valid}
			fixture.Order.CompletedAt = sql.NullTime{Time: stamp, Valid: valid}
			fixture.Items[0].UpdatedAt = sql.NullTime{Time: stamp, Valid: valid}
			mux := orderTestMux(orderUseCaseStub{get: func(id int64) (*model.OrderDetails, error) {
				if id != 9 {
					t.Fatalf("wrong order ID: %d", id)
				}
				return fixture, nil
			}})
			response := orderRequest(mux, http.MethodGet, "/api/orders/9", "")
			var result map[string]any
			if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || response.Code != http.StatusOK || len(result) != 11 {
				t.Fatalf("incorrect order response: %d %s", response.Code, response.Body.String())
			}
			for _, field := range []string{"session_id", "note", "updated_at", "paid_at", "completed_at"} {
				value, exists := result[field]
				if !exists || (value == nil) == valid {
					t.Fatalf("wrong nullable field %s: %#v", field, value)
				}
			}
			if valid && (result["session_id"] != float64(3) || result["note"] != "note" || result["paid_at"] != stamp.Format(time.RFC3339)) {
				t.Fatalf("nullable values changed: %v", result)
			}
			items := result["items"].([]any)
			first := items[0].(map[string]any)
			if len(first) != 7 || (first["updated_at"] == nil) == valid || first["unit_price"] != 80.50 {
				t.Fatalf("incorrect item fields: %v", first)
			}
		})
	}
}

func TestOrderListAndUserHistoryPagination(t *testing.T) {
	for _, tc := range []struct {
		path          string
		limit, offset int
		userID        int64
	}{
		{"/api/orders", 50, 0, 0},
		{"/api/orders?limit=2&offset=4", 2, 4, 0},
		{"/api/users/5/orders", 50, 0, 5},
		{"/api/users/5/orders?limit=100&offset=1", 100, 1, 5},
	} {
		t.Run(tc.path, func(t *testing.T) {
			stub := orderUseCaseStub{
				list: func(limit, offset int) ([]model.OrderDetails, error) {
					if tc.userID != 0 || limit != tc.limit || offset != tc.offset {
						t.Fatal("wrong global order pagination")
					}
					return nil, nil
				},
				user: func(id int64, limit, offset int) ([]model.OrderDetails, error) {
					if id != tc.userID || limit != tc.limit || offset != tc.offset {
						t.Fatal("wrong user history scope or pagination")
					}
					return []model.OrderDetails{}, nil
				},
			}
			response := orderRequest(orderTestMux(stub), http.MethodGet, tc.path, "")
			if response.Code != http.StatusOK || strings.TrimSpace(response.Body.String()) != "[]" {
				t.Fatalf("empty list should be []: %d %s", response.Code, response.Body.String())
			}
		})
	}
	fixture := orderFixtureResponse()
	fixture.Items = nil
	response := orderRequest(orderTestMux(orderUseCaseStub{list: func(int, int) ([]model.OrderDetails, error) {
		return []model.OrderDetails{*fixture}, nil
	}}), http.MethodGet, "/api/orders", "")
	var got []orderResponse
	if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil || len(got) != 1 || got[0].Items == nil || len(got[0].Items) != 0 {
		t.Fatalf("list order items must be an array: %s", response.Body.String())
	}
}

func TestOrderPatchAndCancellation(t *testing.T) {
	for _, body := range []string{`{"items":[{"product_id":2,"quantity":3}]}`, `{"note":"changed"}`} {
		stub := orderUseCaseStub{update: func(id int64, input service.UpdateOrderInput) (*model.OrderDetails, error) {
			if id != 9 || (input.Items == nil && input.Note == nil) {
				t.Fatal("PATCH was not forwarded")
			}
			if input.Items != nil && (len(input.Items) != 1 || input.Items[0].ProductID != 2 || input.Items[0].Quantity != 3) {
				t.Fatal("PATCH composition changed")
			}
			return orderFixtureResponse(), nil
		}}
		response := orderRequest(orderTestMux(stub), http.MethodPatch, "/api/orders/9", body)
		if response.Code != http.StatusOK {
			t.Fatalf("PATCH failed: %d %s", response.Code, response.Body.String())
		}
	}
	response := orderRequest(orderTestMux(orderUseCaseStub{cancel: func(id int64) error {
		if id != 9 {
			t.Fatal("wrong order cancelled")
		}
		return nil
	}}), http.MethodDelete, "/api/orders/9", "")
	if response.Code != http.StatusNoContent || response.Body.Len() != 0 {
		t.Fatalf("cancel should return an empty 204: %d %s", response.Code, response.Body.String())
	}
}

func TestOrderHTTPRejectsInvalidRequestsBeforeService(t *testing.T) {
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodPost, "/api/orders", `{"user_id":5,"items":[{"product_id":1,"quantity":2,"unit_price":1}]}`},
		{http.MethodPost, "/api/orders", `{"user_id":5,"status":"paid","items":[]}`},
		{http.MethodPost, "/api/orders", `{"user_id":5,"session_id":1,"items":[]}`},
		{http.MethodPost, "/api/orders", `{"user_id":5,"items":null}`},
		{http.MethodPost, "/api/orders", `{"user_id":5,"items":[{"product_id":1,"quantity":1.5}]}`},
		{http.MethodPost, "/api/orders", `{} {}`},
		{http.MethodPost, "/api/orders", `[]`},
		{http.MethodPatch, "/api/orders/9", `{}`},
		{http.MethodPatch, "/api/orders/9", `{"user_id":2}`},
		{http.MethodPatch, "/api/orders/9", `{"note":null}`},
		{http.MethodGet, "/api/orders/0", ""},
		{http.MethodGet, "/api/orders/abc", ""},
		{http.MethodGet, "/api/orders/9223372036854775808", ""},
		{http.MethodDelete, "/api/orders/-1", ""},
		{http.MethodGet, "/api/orders?limit=0", ""},
		{http.MethodGet, "/api/orders?limit=101", ""},
		{http.MethodGet, "/api/orders?offset=-1", ""},
		{http.MethodGet, "/api/orders?limit=1&limit=2", ""},
		{http.MethodGet, "/api/orders?offset=999999999999999999999", ""},
		{http.MethodGet, "/api/users/0/orders", ""},
		{http.MethodGet, "/api/users/5/orders?limit=abc", ""},
		{http.MethodGet, "/api/users/5/orders?offset=-1", ""},
	} {
		response := orderRequest(orderTestMux(orderUseCaseStub{}), tc.method, tc.path, tc.body)
		if response.Code != http.StatusBadRequest {
			t.Errorf("%s %s: got %d, want 400", tc.method, tc.path, response.Code)
		}
	}
}

func TestOrderHTTPMapsErrorsAndHidesDatabaseDetails(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
	}{
		{service.ErrInvalidOrderID, http.StatusBadRequest},
		{service.ErrInvalidUserID, http.StatusBadRequest},
		{service.ErrInvalidPagination, http.StatusBadRequest},
		{service.ErrInvalidOrderInput, http.StatusUnprocessableEntity},
		{service.ErrOrderProductInactive, http.StatusUnprocessableEntity},
		{service.ErrOrderInsufficientStock, http.StatusUnprocessableEntity},
		{service.ErrOrderTotalLimit, http.StatusUnprocessableEntity},
		{service.ErrOrderNotFound, http.StatusNotFound},
		{service.ErrUserNotFound, http.StatusNotFound},
		{service.ErrProductNotFound, http.StatusNotFound},
		{service.ErrOrderStateConflict, http.StatusConflict},
		{errors.Join(errors.New("wrapped"), service.ErrOrderStateConflict), http.StatusConflict},
		{errors.New("private PostgreSQL connection details"), http.StatusInternalServerError},
	} {
		response := orderRequest(orderTestMux(orderUseCaseStub{get: func(int64) (*model.OrderDetails, error) {
			return nil, tc.err
		}}), http.MethodGet, "/api/orders/9", "")
		if response.Code != tc.status {
			t.Errorf("%v: got HTTP %d, want %d", tc.err, response.Code, tc.status)
		}
		if tc.status == http.StatusInternalServerError && strings.Contains(response.Body.String(), "private") {
			t.Fatal("internal database details reached the client")
		}
	}
	response := orderRequest(orderTestMux(orderUseCaseStub{user: func(int64, int, int) ([]model.OrderDetails, error) {
		return nil, service.ErrUserNotFound
	}}), http.MethodGet, "/api/users/5/orders", "")
	if response.Code != http.StatusNotFound {
		t.Fatalf("missing user history should be 404: %d", response.Code)
	}
}

func TestOrderHTTPRejectsUnsupportedMethods(t *testing.T) {
	for _, tc := range []struct{ method, path, allow string }{
		{http.MethodDelete, "/api/orders", "GET, HEAD, POST"},
		{http.MethodPut, "/api/orders/9", "DELETE, GET, HEAD, PATCH"},
		{http.MethodPost, "/api/users/5/orders", "GET, HEAD"},
	} {
		response := orderRequest(orderTestMux(orderUseCaseStub{}), tc.method, tc.path, "")
		if response.Code != http.StatusMethodNotAllowed || response.Header().Get("Allow") != tc.allow {
			t.Fatalf("unsupported method response: %d Allow=%q", response.Code, response.Header().Get("Allow"))
		}
	}
}

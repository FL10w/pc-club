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

type productUseCaseStub struct {
	service.ProductUseCase
	create  func(service.CreateProductInput) (*model.Product, error)
	list    func(int, int) ([]model.Product, error)
	get     func(int64) (*model.Product, error)
	update  func(int64, service.UpdateProductInput) (*model.Product, error)
	delete  func(int64) error
	restock func(int64, int) (*model.Product, error)
}

func (s productUseCaseStub) CreateProduct(_ context.Context, _ database.DB, input service.CreateProductInput) (*model.Product, error) {
	return s.create(input)
}
func (s productUseCaseStub) ListProducts(_ context.Context, _ database.DB, limit, offset int) ([]model.Product, error) {
	return s.list(limit, offset)
}
func (s productUseCaseStub) GetProduct(_ context.Context, _ database.DB, id int64) (*model.Product, error) {
	return s.get(id)
}
func (s productUseCaseStub) UpdateProduct(_ context.Context, _ database.DB, id int64, input service.UpdateProductInput) (*model.Product, error) {
	return s.update(id, input)
}
func (s productUseCaseStub) DeleteProduct(_ context.Context, _ database.DB, id int64) error {
	return s.delete(id)
}
func (s productUseCaseStub) RestockProduct(_ context.Context, _ database.DB, id int64, quantity int) (*model.Product, error) {
	return s.restock(id, quantity)
}

func productTestMux(stub productUseCaseStub) *http.ServeMux {
	mux := http.NewServeMux()
	registerProductRoutes(mux, &di.Container{ProductUseCase: stub})
	return mux
}

func productRequest(mux *http.ServeMux, method, path, body string) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest(method, path, strings.NewReader(body)))
	return response
}

func TestProductCreateAcceptsZeroPriceAndReturnsCreated(t *testing.T) {
	mux := productTestMux(productUseCaseStub{create: func(input service.CreateProductInput) (*model.Product, error) {
		if input.SKU != "DRINK-1" || input.Name != "Water" || input.Category != "Drinks" || input.Price != 0 ||
			input.StockQuantity != 4 || input.Description == nil || *input.Description != "still" || input.IsActive == nil || *input.IsActive {
			t.Fatalf("create input changed: %+v", input)
		}
		return &model.Product{ProductID: 7, SKU: input.SKU, Price: 0, StockQuantity: input.StockQuantity}, nil
	}})
	response := productRequest(mux, http.MethodPost, "/api/products",
		`{"sku":"DRINK-1","name":"Water","category":"Drinks","description":"still","price":0,"stock_quantity":4,"is_active":false}`)
	if response.Code != http.StatusCreated || response.Header().Get("Location") != "/api/products/7" {
		t.Fatalf("unexpected create response: %d %s", response.Code, response.Body.String())
	}
	var result map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || result["product_id"] != float64(7) || result["stock_quantity"] != float64(4) {
		t.Fatalf("unexpected product response: %s", response.Body.String())
	}
}

func TestProductGetReturnsStockAndNullableFields(t *testing.T) {
	stamp := time.Date(2026, time.November, 15, 12, 0, 0, 0, time.UTC)
	for _, valid := range []bool{false, true} {
		mux := productTestMux(productUseCaseStub{get: func(id int64) (*model.Product, error) {
			if id != 7 {
				t.Fatalf("wrong product ID %d", id)
			}
			return &model.Product{
				ProductID: 7, SKU: "DRINK-1", Name: "Water", Category: "Drinks", Price: 0.29, StockQuantity: 9, IsActive: true,
				Description: sql.NullString{String: "still", Valid: valid}, CreatedAt: stamp, UpdatedAt: sql.NullTime{Time: stamp, Valid: valid},
			}, nil
		}})
		response := productRequest(mux, http.MethodGet, "/api/products/7", "")
		var result map[string]any
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if response.Code != http.StatusOK || len(result) != 10 || result["price"] != 0.29 || result["stock_quantity"] != float64(9) || result["is_active"] != true {
			t.Fatalf("unexpected product JSON: %s", response.Body.String())
		}
		if valid && (result["description"] != "still" || result["updated_at"] != stamp.Format(time.RFC3339)) {
			t.Fatalf("nullable fields not flattened: %v", result)
		}
		if !valid && (result["description"] != nil || result["updated_at"] != nil) {
			t.Fatalf("absent nullable fields must be JSON null: %v", result)
		}
	}
}

func TestProductListPaginationAndEmptyArray(t *testing.T) {
	for _, tc := range []struct {
		query         string
		limit, offset int
	}{
		{"", 50, 0}, {"?limit=2&offset=4", 2, 4}, {"?limit=100", 100, 0},
	} {
		mux := productTestMux(productUseCaseStub{list: func(limit, offset int) ([]model.Product, error) {
			if limit != tc.limit || offset != tc.offset {
				t.Fatalf("pagination changed: %d/%d", limit, offset)
			}
			return nil, nil
		}})
		response := productRequest(mux, http.MethodGet, "/api/products"+tc.query, "")
		if response.Code != http.StatusOK || strings.TrimSpace(response.Body.String()) != "[]" {
			t.Fatalf("empty product page must be []: %d %s", response.Code, response.Body.String())
		}
	}
}

func TestProductPatchRestockAndDeleteRoutes(t *testing.T) {
	mux := productTestMux(productUseCaseStub{
		update: func(id int64, input service.UpdateProductInput) (*model.Product, error) {
			if id != 7 || input.IsActive == nil || *input.IsActive || input.Price != nil || input.SKU != nil {
				t.Fatalf("PATCH changed omitted fields: %+v", input)
			}
			return &model.Product{ProductID: 7, IsActive: false, StockQuantity: 10}, nil
		},
		restock: func(id int64, quantity int) (*model.Product, error) {
			if id != 7 || quantity != 5 {
				t.Fatalf("wrong restock arguments: %d/%d", id, quantity)
			}
			return &model.Product{ProductID: 7, StockQuantity: 15}, nil
		},
		delete: func(id int64) error {
			if id != 7 {
				t.Fatalf("wrong delete ID: %d", id)
			}
			return nil
		},
	})
	for _, tc := range []struct {
		method, path, body string
		want               int
	}{
		{http.MethodPatch, "/api/products/7", `{"is_active":false}`, http.StatusOK},
		{http.MethodPost, "/api/products/7/stock", `{"quantity":5}`, http.StatusOK},
		{http.MethodDelete, "/api/products/7", "", http.StatusNoContent},
	} {
		response := productRequest(mux, tc.method, tc.path, tc.body)
		if response.Code != tc.want {
			t.Fatalf("%s %s: got %d %s", tc.method, tc.path, response.Code, response.Body.String())
		}
		if tc.want == http.StatusNoContent && response.Body.Len() != 0 {
			t.Fatal("DELETE 204 must not have a body")
		}
	}
}

func TestProductRoutesRejectInvalidJSONOrParameters(t *testing.T) {
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/products/0", ""},
		{http.MethodDelete, "/api/products/no", ""},
		{http.MethodGet, "/api/products/9223372036854775808", ""},
		{http.MethodGet, "/api/products?limit=0", ""},
		{http.MethodGet, "/api/products?limit=101", ""},
		{http.MethodGet, "/api/products?offset=-1", ""},
		{http.MethodGet, "/api/products?limit=1&limit=2", ""},
		{http.MethodGet, "/api/products?offset=abc", ""},
		{http.MethodPost, "/api/products", `{}`},
		{http.MethodPost, "/api/products", `{"price":null}`},
		{http.MethodPost, "/api/products", `{"price":"10"}`},
		{http.MethodPost, "/api/products", `{"price":1} {"price":2}`},
		{http.MethodPost, "/api/products", `[]`},
		{http.MethodPost, "/api/products", `{"price":1,"unexpected":true}`},
		{http.MethodPatch, "/api/products/7", `{}`},
		{http.MethodPatch, "/api/products/7", `{"stock_quantity":-1}`},
		{http.MethodPatch, "/api/products/7", `{"description":null}`},
		{http.MethodPost, "/api/products/7/stock", `{"quantity":1.5}`},
		{http.MethodPost, "/api/products/7/stock", `{"quantity":null}`},
		{http.MethodPost, "/api/products/7/stock", `{"amount":5}`},
	} {
		response := productRequest(productTestMux(productUseCaseStub{}), tc.method, tc.path, tc.body)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("%s %s %s: got %d, want 400", tc.method, tc.path, tc.body, response.Code)
		}
	}
}

func TestProductErrorsAndMethodStatuses(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
	}{
		{service.ErrInvalidProductID, http.StatusBadRequest},
		{service.ErrInvalidPagination, http.StatusBadRequest},
		{service.ErrInvalidProductData, http.StatusUnprocessableEntity},
		{service.ErrInvalidStockQuantity, http.StatusUnprocessableEntity},
		{service.ErrProductNotFound, http.StatusNotFound},
		{service.ErrProductSKUTaken, http.StatusConflict},
		{service.ErrProductHasRelations, http.StatusConflict},
		{service.ErrProductStockLimit, http.StatusConflict},
		{errors.New("private PostgreSQL details"), http.StatusInternalServerError},
	} {
		mux := productTestMux(productUseCaseStub{get: func(int64) (*model.Product, error) { return nil, tc.err }})
		response := productRequest(mux, http.MethodGet, "/api/products/7", "")
		if response.Code != tc.status || !strings.HasPrefix(response.Header().Get("Content-Type"), "application/json") {
			t.Fatalf("error %v: got %d %s", tc.err, response.Code, response.Body.String())
		}
		if tc.status == http.StatusInternalServerError && strings.Contains(response.Body.String(), "PostgreSQL") {
			t.Fatal("internal database details leaked to HTTP")
		}
	}
	for _, tc := range []struct{ method, path, allow string }{
		{http.MethodPut, "/api/products/7", "DELETE, GET, HEAD, PATCH"},
		{http.MethodDelete, "/api/products", "GET, HEAD, POST"},
		{http.MethodGet, "/api/products/7/stock", "POST"},
	} {
		response := productRequest(productTestMux(productUseCaseStub{}), tc.method, tc.path, "")
		if response.Code != http.StatusMethodNotAllowed || response.Header().Get("Allow") != tc.allow {
			t.Fatalf("unexpected method fallback: %d Allow=%q", response.Code, response.Header().Get("Allow"))
		}
	}
}

func TestProductInvalidValuesReachServiceValidation(t *testing.T) {
	mux := productTestMux(productUseCaseStub{
		create: func(input service.CreateProductInput) (*model.Product, error) {
			if input.Price >= 0 {
				t.Fatal("expected negative price to be validated by service")
			}
			return nil, service.ErrInvalidProductData
		},
		restock: func(_ int64, quantity int) (*model.Product, error) {
			if quantity > 0 {
				t.Fatal("expected invalid restock quantity")
			}
			return nil, service.ErrInvalidStockQuantity
		},
	})
	for _, tc := range []struct{ path, body string }{
		{"/api/products", `{"sku":"X","name":"X","category":"X","price":-1}`},
		{"/api/products/7/stock", `{"quantity":-1}`},
		{"/api/products/7/stock", `{"quantity":0}`},
		{"/api/products/7/stock", `{}`},
	} {
		response := productRequest(mux, http.MethodPost, tc.path, tc.body)
		if response.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s: got %d, want 422", tc.body, response.Code)
		}
	}
}

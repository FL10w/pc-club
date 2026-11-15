package main

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"time"

	"myproject/internal/di"
	"myproject/internal/model"
	"myproject/internal/service"
)

type createProductReq struct {
	SKU           string   `json:"sku"`
	Name          string   `json:"name"`
	Category      string   `json:"category"`
	Description   *string  `json:"description"`
	Price         *float64 `json:"price"`
	StockQuantity int      `json:"stock_quantity"`
	IsActive      *bool    `json:"is_active"`
}

type restockProductReq struct {
	Quantity int `json:"quantity"`
}

type productResponse struct {
	ProductID     int64      `json:"product_id"`
	SKU           string     `json:"sku"`
	Name          string     `json:"name"`
	Category      string     `json:"category"`
	Description   *string    `json:"description"`
	Price         float64    `json:"price"`
	StockQuantity int        `json:"stock_quantity"`
	IsActive      bool       `json:"is_active"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     *time.Time `json:"updated_at"`
}

func publicProduct(product *model.Product) productResponse {
	response := productResponse{
		ProductID: product.ProductID, SKU: product.SKU, Name: product.Name,
		Category: product.Category, Price: product.Price, StockQuantity: product.StockQuantity,
		IsActive: product.IsActive, CreatedAt: product.CreatedAt,
	}
	if product.Description.Valid {
		response.Description = &product.Description.String
	}
	if product.UpdatedAt.Valid {
		response.UpdatedAt = &product.UpdatedAt.Time
	}
	return response
}

type productHandlers struct{ container *di.Container }

func registerProductRoutes(mux *http.ServeMux, container *di.Container) {
	h := productHandlers{container: container}
	mux.HandleFunc("POST /api/products", h.create)
	mux.HandleFunc("GET /api/products", h.list)
	mux.HandleFunc("GET /api/products/{id}", h.get)
	mux.HandleFunc("PATCH /api/products/{id}", h.update)
	mux.HandleFunc("DELETE /api/products/{id}", h.delete)
	mux.HandleFunc("POST /api/products/{id}/stock", h.restock)
	mux.HandleFunc("/api/products", userMethodNotAllowed("GET, HEAD, POST"))
	mux.HandleFunc("/api/products/{id}", userMethodNotAllowed("DELETE, GET, HEAD, PATCH"))
	mux.HandleFunc("/api/products/{id}/stock", userMethodNotAllowed("POST"))
}

func (h productHandlers) create(w http.ResponseWriter, r *http.Request) {
	var req createProductReq
	if err := decodeUserJSON(w, r, &req); err != nil {
		writeUserJSONError(w, http.StatusBadRequest, "invalid product JSON, unknown field or invalid field type")
		return
	}
	if req.Price == nil {
		writeUserJSONError(w, http.StatusBadRequest, "price is required")
		return
	}
	product, err := h.container.ProductUseCase.CreateProduct(r.Context(), h.container.DB, service.CreateProductInput{
		SKU: req.SKU, Name: req.Name, Category: req.Category, Description: req.Description,
		Price: *req.Price, StockQuantity: req.StockQuantity, IsActive: req.IsActive,
	})
	if err != nil {
		writeProductServiceError(w, err)
		return
	}
	w.Header().Set("Location", fmt.Sprintf("/api/products/%d", product.ProductID))
	writeUserJSON(w, http.StatusCreated, publicProduct(product))
}

func (h productHandlers) get(w http.ResponseWriter, r *http.Request) {
	id, ok := productIDFromRequest(w, r)
	if !ok {
		return
	}
	product, err := h.container.ProductUseCase.GetProduct(r.Context(), h.container.DB, id)
	if err != nil {
		writeProductServiceError(w, err)
		return
	}
	writeUserJSON(w, http.StatusOK, publicProduct(product))
}

func (h productHandlers) list(w http.ResponseWriter, r *http.Request) {
	limit, err := paginationValue(r, "limit", 50, 1, 100)
	if err != nil {
		writeUserJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	offset, err := paginationValue(r, "offset", 0, 0, -1)
	if err != nil {
		writeUserJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	products, err := h.container.ProductUseCase.ListProducts(r.Context(), h.container.DB, limit, offset)
	if err != nil {
		writeProductServiceError(w, err)
		return
	}
	response := make([]productResponse, 0, len(products))
	for i := range products {
		response = append(response, publicProduct(&products[i]))
	}
	writeUserJSON(w, http.StatusOK, response)
}

func (h productHandlers) update(w http.ResponseWriter, r *http.Request) {
	id, ok := productIDFromRequest(w, r)
	if !ok {
		return
	}
	var req service.UpdateProductInput
	if err := decodeUserJSON(w, r, &req); err != nil {
		writeUserJSONError(w, http.StatusBadRequest, "invalid product JSON, unknown field or invalid field type")
		return
	}
	if req.SKU == nil && req.Name == nil && req.Category == nil && req.Description == nil && req.Price == nil && req.IsActive == nil {
		writeUserJSONError(w, http.StatusBadRequest, "provide at least one product field")
		return
	}
	product, err := h.container.ProductUseCase.UpdateProduct(r.Context(), h.container.DB, id, req)
	if err != nil {
		writeProductServiceError(w, err)
		return
	}
	writeUserJSON(w, http.StatusOK, publicProduct(product))
}

func (h productHandlers) delete(w http.ResponseWriter, r *http.Request) {
	id, ok := productIDFromRequest(w, r)
	if !ok {
		return
	}
	if err := h.container.ProductUseCase.DeleteProduct(r.Context(), h.container.DB, id); err != nil {
		writeProductServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h productHandlers) restock(w http.ResponseWriter, r *http.Request) {
	id, ok := productIDFromRequest(w, r)
	if !ok {
		return
	}
	var req restockProductReq
	if err := decodeUserJSON(w, r, &req); err != nil {
		writeUserJSONError(w, http.StatusBadRequest, "invalid stock JSON, unknown field or invalid field type")
		return
	}
	product, err := h.container.ProductUseCase.RestockProduct(r.Context(), h.container.DB, id, req.Quantity)
	if err != nil {
		writeProductServiceError(w, err)
		return
	}
	writeUserJSON(w, http.StatusOK, publicProduct(product))
}

func productIDFromRequest(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeUserJSONError(w, http.StatusBadRequest, "product id must be a positive integer")
		return 0, false
	}
	return id, true
}

func writeProductServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrInvalidProductID):
		writeUserJSONError(w, http.StatusBadRequest, service.ErrInvalidProductID.Error())
	case errors.Is(err, service.ErrInvalidPagination):
		writeUserJSONError(w, http.StatusBadRequest, service.ErrInvalidPagination.Error())
	case errors.Is(err, service.ErrInvalidProductData):
		writeUserJSONError(w, http.StatusUnprocessableEntity, service.ErrInvalidProductData.Error())
	case errors.Is(err, service.ErrInvalidStockQuantity):
		writeUserJSONError(w, http.StatusUnprocessableEntity, service.ErrInvalidStockQuantity.Error())
	case errors.Is(err, service.ErrProductNotFound):
		writeUserJSONError(w, http.StatusNotFound, service.ErrProductNotFound.Error())
	case errors.Is(err, service.ErrProductSKUTaken):
		writeUserJSONError(w, http.StatusConflict, service.ErrProductSKUTaken.Error())
	case errors.Is(err, service.ErrProductHasRelations):
		writeUserJSONError(w, http.StatusConflict, service.ErrProductHasRelations.Error())
	case errors.Is(err, service.ErrProductStockLimit):
		writeUserJSONError(w, http.StatusConflict, service.ErrProductStockLimit.Error())
	default:
		log.Printf("product operation failed: %v", err)
		writeUserJSONError(w, http.StatusInternalServerError, "internal server error")
	}
}

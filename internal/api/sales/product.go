package sales

import (
	"fmt"
	"net/http"
	"time"

	"myproject/internal/api/httpx"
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

type ProductResponse struct {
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

func publicProduct(product *model.Product) ProductResponse {
	response := ProductResponse{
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

func (h productHandlers) create(w http.ResponseWriter, r *http.Request) {
	var req createProductReq
	if err := httpx.Decode(w, r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, "invalid product JSON, unknown field or invalid field type")
		return
	}
	if req.Price == nil {
		httpx.Error(w, http.StatusBadRequest, "price is required")
		return
	}
	product, err := h.container.Products.CreateProduct(r.Context(), h.container.DB, service.CreateProductInput{
		SKU: req.SKU, Name: req.Name, Category: req.Category, Description: req.Description,
		Price: *req.Price, StockQuantity: req.StockQuantity, IsActive: req.IsActive,
	})
	if err != nil {
		productErrors.Write(w, err)
		return
	}
	w.Header().Set("Location", fmt.Sprintf("/api/products/%d", product.ProductID))
	httpx.JSON(w, http.StatusCreated, publicProduct(product))
}

func (h productHandlers) get(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.ID(w, r, "product")
	if !ok {
		return
	}
	product, err := h.container.Products.GetProduct(r.Context(), h.container.DB, id)
	if err != nil {
		productErrors.Write(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, publicProduct(product))
}

func (h productHandlers) list(w http.ResponseWriter, r *http.Request) {
	query, limit, offset, err := httpx.ListParams(r)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	category, err := httpx.OptionalValue(query, "category")
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	active, err := httpx.ActiveFilter(query)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	products, err := h.container.Products.ListProducts(r.Context(), h.container.DB, model.ProductFilter{
		Limit: limit, Offset: offset, Category: category, IsActive: active,
	})
	if err != nil {
		productErrors.Write(w, err)
		return
	}
	response := make([]ProductResponse, 0, len(products))
	for i := range products {
		response = append(response, publicProduct(&products[i]))
	}
	httpx.JSON(w, http.StatusOK, response)
}

func (h productHandlers) update(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.ID(w, r, "product")
	if !ok {
		return
	}
	var req service.UpdateProductInput
	if err := httpx.Decode(w, r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, "invalid product JSON, unknown field or invalid field type")
		return
	}
	if req.SKU == nil && req.Name == nil && req.Category == nil && req.Description == nil && req.Price == nil && req.IsActive == nil {
		httpx.Error(w, http.StatusBadRequest, "provide at least one product field")
		return
	}
	product, err := h.container.Products.UpdateProduct(r.Context(), h.container.DB, id, req)
	if err != nil {
		productErrors.Write(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, publicProduct(product))
}

func (h productHandlers) delete(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.ID(w, r, "product")
	if !ok {
		return
	}
	if err := h.container.Products.DeleteProduct(r.Context(), h.container.DB, id); err != nil {
		productErrors.Write(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h productHandlers) restock(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.ID(w, r, "product")
	if !ok {
		return
	}
	var req restockProductReq
	if err := httpx.Decode(w, r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, "invalid stock JSON, unknown field or invalid field type")
		return
	}
	product, err := h.container.Products.RestockProduct(r.Context(), h.container.DB, id, req.Quantity)
	if err != nil {
		productErrors.Write(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, publicProduct(product))
}

var productErrors = httpx.ErrorStatuses{
	{service.ErrInvalidProductID, http.StatusBadRequest},
	{service.ErrInvalidPagination, http.StatusBadRequest},
	{service.ErrInvalidProductCategory, http.StatusBadRequest},
	{service.ErrInvalidProductData, http.StatusUnprocessableEntity},
	{service.ErrInvalidStockQuantity, http.StatusUnprocessableEntity},
	{service.ErrProductNotFound, http.StatusNotFound},
	{service.ErrProductSKUTaken, http.StatusConflict},
	{service.ErrProductHasRelations, http.StatusConflict},
	{service.ErrProductStockLimit, http.StatusConflict},
}

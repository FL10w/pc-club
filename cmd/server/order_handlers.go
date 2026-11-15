package main

import (
	"database/sql"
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

type orderItemResponse struct {
	OrderItemID int64      `json:"order_item_id"`
	OrderID     int64      `json:"order_id"`
	ProductID   int64      `json:"product_id"`
	Quantity    int        `json:"quantity"`
	UnitPrice   float64    `json:"unit_price"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   *time.Time `json:"updated_at"`
}

type orderResponse struct {
	OrderID     int64               `json:"order_id"`
	UserID      int64               `json:"user_id"`
	SessionID   *int64              `json:"session_id"`
	Status      string              `json:"status"`
	Note        *string             `json:"note"`
	CreatedAt   time.Time           `json:"created_at"`
	UpdatedAt   *time.Time          `json:"updated_at"`
	PaidAt      *time.Time          `json:"paid_at"`
	CompletedAt *time.Time          `json:"completed_at"`
	TotalAmount float64             `json:"total_amount"`
	Items       []orderItemResponse `json:"items"`
}

func orderTime(value sql.NullTime) *time.Time {
	if !value.Valid {
		return nil
	}
	return &value.Time
}

func publicOrder(details *model.OrderDetails) orderResponse {
	order := details.Order
	response := orderResponse{
		OrderID: order.OrderID, UserID: order.UserID, Status: order.Status,
		CreatedAt: order.CreatedAt, UpdatedAt: orderTime(order.UpdatedAt),
		PaidAt: orderTime(order.PaidAt), CompletedAt: orderTime(order.CompletedAt),
		TotalAmount: details.TotalAmount, Items: make([]orderItemResponse, 0, len(details.Items)),
	}
	if order.SessionID.Valid {
		response.SessionID = &order.SessionID.Int64
	}
	if order.Note.Valid {
		response.Note = &order.Note.String
	}
	for _, item := range details.Items {
		response.Items = append(response.Items, orderItemResponse{
			OrderItemID: item.OrderItemID, OrderID: item.OrderID, ProductID: item.ProductID,
			Quantity: item.Quantity, UnitPrice: item.UnitPrice, CreatedAt: item.CreatedAt,
			UpdatedAt: orderTime(item.UpdatedAt),
		})
	}
	return response
}

type orderHandlers struct{ container *di.Container }

type payOrderReq struct {
	PaymentMethod string `json:"payment_method"`
}

func registerOrderRoutes(mux *http.ServeMux, container *di.Container) {
	h := orderHandlers{container: container}
	mux.HandleFunc("POST /api/orders", h.create)
	mux.HandleFunc("GET /api/orders", h.list)
	mux.HandleFunc("GET /api/orders/{id}", h.get)
	mux.HandleFunc("PATCH /api/orders/{id}", h.update)
	mux.HandleFunc("DELETE /api/orders/{id}", h.cancel)
	mux.HandleFunc("POST /api/orders/{id}/pay", h.pay)
	mux.HandleFunc("GET /api/users/{id}/orders", h.userOrders)
	mux.HandleFunc("/api/orders", userMethodNotAllowed("GET, HEAD, POST"))
	mux.HandleFunc("/api/orders/{id}", userMethodNotAllowed("DELETE, GET, HEAD, PATCH"))
	mux.HandleFunc("/api/orders/{id}/pay", userMethodNotAllowed("POST"))
	mux.HandleFunc("/api/users/{id}/orders", userMethodNotAllowed("GET, HEAD"))
}

func (h orderHandlers) create(w http.ResponseWriter, r *http.Request) {
	var input service.CreateOrderInput
	if err := decodeUserJSON(w, r, &input); err != nil {
		writeUserJSONError(w, http.StatusBadRequest, "invalid order JSON, unknown field or invalid field type")
		return
	}
	order, err := h.container.OrderUseCase.CreateOrder(r.Context(), h.container.DB, input)
	if err != nil {
		writeOrderServiceError(w, err)
		return
	}
	w.Header().Set("Location", fmt.Sprintf("/api/orders/%d", order.Order.OrderID))
	writeUserJSON(w, http.StatusCreated, publicOrder(order))
}

func (h orderHandlers) get(w http.ResponseWriter, r *http.Request) {
	id, ok := orderIDFromRequest(w, r)
	if !ok {
		return
	}
	order, err := h.container.OrderUseCase.GetOrder(r.Context(), h.container.DB, id)
	if err != nil {
		writeOrderServiceError(w, err)
		return
	}
	writeUserJSON(w, http.StatusOK, publicOrder(order))
}

func (h orderHandlers) list(w http.ResponseWriter, r *http.Request) {
	limit, offset, ok := orderPagination(w, r)
	if !ok {
		return
	}
	orders, err := h.container.OrderUseCase.ListOrders(r.Context(), h.container.DB, limit, offset)
	if err != nil {
		writeOrderServiceError(w, err)
		return
	}
	writeUserJSON(w, http.StatusOK, publicOrders(orders))
}

func (h orderHandlers) userOrders(w http.ResponseWriter, r *http.Request) {
	userID, ok := userIDFromRequest(w, r)
	if !ok {
		return
	}
	limit, offset, ok := orderPagination(w, r)
	if !ok {
		return
	}
	orders, err := h.container.OrderUseCase.ListUserOrders(r.Context(), h.container.DB, userID, limit, offset)
	if err != nil {
		writeOrderServiceError(w, err)
		return
	}
	writeUserJSON(w, http.StatusOK, publicOrders(orders))
}

func publicOrders(orders []model.OrderDetails) []orderResponse {
	response := make([]orderResponse, 0, len(orders))
	for i := range orders {
		response = append(response, publicOrder(&orders[i]))
	}
	return response
}

func orderPagination(w http.ResponseWriter, r *http.Request) (int, int, bool) {
	limit, err := paginationValue(r, "limit", 50, 1, 100)
	if err != nil {
		writeUserJSONError(w, http.StatusBadRequest, err.Error())
		return 0, 0, false
	}
	offset, err := paginationValue(r, "offset", 0, 0, -1)
	if err != nil {
		writeUserJSONError(w, http.StatusBadRequest, err.Error())
		return 0, 0, false
	}
	return limit, offset, true
}

func (h orderHandlers) update(w http.ResponseWriter, r *http.Request) {
	id, ok := orderIDFromRequest(w, r)
	if !ok {
		return
	}
	var input service.UpdateOrderInput
	if err := decodeUserJSON(w, r, &input); err != nil {
		writeUserJSONError(w, http.StatusBadRequest, "invalid order JSON, unknown field or invalid field type")
		return
	}
	if input.Items == nil && input.Note == nil {
		writeUserJSONError(w, http.StatusBadRequest, "provide items or note")
		return
	}
	order, err := h.container.OrderUseCase.UpdateOrder(r.Context(), h.container.DB, id, input)
	if err != nil {
		writeOrderServiceError(w, err)
		return
	}
	writeUserJSON(w, http.StatusOK, publicOrder(order))
}

func (h orderHandlers) cancel(w http.ResponseWriter, r *http.Request) {
	id, ok := orderIDFromRequest(w, r)
	if !ok {
		return
	}
	if err := h.container.OrderUseCase.CancelOrder(r.Context(), h.container.DB, id); err != nil {
		writeOrderServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h orderHandlers) pay(w http.ResponseWriter, r *http.Request) {
	id, ok := orderIDFromRequest(w, r)
	if !ok {
		return
	}
	var input payOrderReq
	if err := decodeUserJSON(w, r, &input); err != nil {
		writeUserJSONError(w, http.StatusBadRequest, "invalid payment JSON, unknown field or invalid field type")
		return
	}
	order, err := h.container.OrderUseCase.PayOrder(r.Context(), h.container.DB, id, input.PaymentMethod)
	if err != nil {
		writeOrderServiceError(w, err)
		return
	}
	writeUserJSON(w, http.StatusOK, publicOrder(order))
}

func orderIDFromRequest(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeUserJSONError(w, http.StatusBadRequest, "order id must be a positive integer")
		return 0, false
	}
	return id, true
}

func writeOrderServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrInvalidOrderID):
		writeUserJSONError(w, http.StatusBadRequest, service.ErrInvalidOrderID.Error())
	case errors.Is(err, service.ErrInvalidUserID):
		writeUserJSONError(w, http.StatusBadRequest, service.ErrInvalidUserID.Error())
	case errors.Is(err, service.ErrInvalidPagination):
		writeUserJSONError(w, http.StatusBadRequest, service.ErrInvalidPagination.Error())
	case errors.Is(err, service.ErrInvalidOrderInput):
		writeUserJSONError(w, http.StatusUnprocessableEntity, service.ErrInvalidOrderInput.Error())
	case errors.Is(err, service.ErrOrderProductInactive):
		writeUserJSONError(w, http.StatusUnprocessableEntity, service.ErrOrderProductInactive.Error())
	case errors.Is(err, service.ErrOrderInsufficientStock):
		writeUserJSONError(w, http.StatusUnprocessableEntity, service.ErrOrderInsufficientStock.Error())
	case errors.Is(err, service.ErrOrderTotalLimit):
		writeUserJSONError(w, http.StatusUnprocessableEntity, service.ErrOrderTotalLimit.Error())
	case errors.Is(err, service.ErrInvalidPaymentMethod):
		writeUserJSONError(w, http.StatusUnprocessableEntity, service.ErrInvalidPaymentMethod.Error())
	case errors.Is(err, service.ErrInsufficientBalance):
		writeUserJSONError(w, http.StatusUnprocessableEntity, service.ErrInsufficientBalance.Error())
	case errors.Is(err, service.ErrOrderZeroTotal):
		writeUserJSONError(w, http.StatusUnprocessableEntity, service.ErrOrderZeroTotal.Error())
	case errors.Is(err, service.ErrOrderNotFound):
		writeUserJSONError(w, http.StatusNotFound, service.ErrOrderNotFound.Error())
	case errors.Is(err, service.ErrUserNotFound):
		writeUserJSONError(w, http.StatusNotFound, service.ErrUserNotFound.Error())
	case errors.Is(err, service.ErrProductNotFound):
		writeUserJSONError(w, http.StatusNotFound, service.ErrProductNotFound.Error())
	case errors.Is(err, service.ErrOrderStateConflict):
		writeUserJSONError(w, http.StatusConflict, service.ErrOrderStateConflict.Error())
	case errors.Is(err, service.ErrOrderPaymentConflict):
		writeUserJSONError(w, http.StatusConflict, service.ErrOrderPaymentConflict.Error())
	default:
		log.Printf("order operation failed: %v", err)
		writeUserJSONError(w, http.StatusInternalServerError, "internal server error")
	}
}

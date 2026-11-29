package sales

import (
	"database/sql"
	"fmt"
	"net/http"
	"time"

	"myproject/internal/api/httpx"
	"myproject/internal/di"
	"myproject/internal/model"
	"myproject/internal/service"
)

type OrderItemResponse struct {
	OrderItemID int64      `json:"order_item_id"`
	OrderID     int64      `json:"order_id"`
	ProductID   int64      `json:"product_id"`
	Quantity    int        `json:"quantity"`
	UnitPrice   float64    `json:"unit_price"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   *time.Time `json:"updated_at"`
}

type OrderResponse struct {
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
	Items       []OrderItemResponse `json:"items"`
}

func orderTime(value sql.NullTime) *time.Time {
	if !value.Valid {
		return nil
	}
	return &value.Time
}

func publicOrder(details *model.OrderDetails) OrderResponse {
	order := details.Order
	response := OrderResponse{
		OrderID: order.OrderID, UserID: order.UserID, Status: order.Status,
		CreatedAt: order.CreatedAt, UpdatedAt: orderTime(order.UpdatedAt),
		PaidAt: orderTime(order.PaidAt), CompletedAt: orderTime(order.CompletedAt),
		TotalAmount: details.TotalAmount, Items: make([]OrderItemResponse, 0, len(details.Items)),
	}
	if order.SessionID.Valid {
		response.SessionID = &order.SessionID.Int64
	}
	if order.Note.Valid {
		response.Note = &order.Note.String
	}
	for _, item := range details.Items {
		response.Items = append(response.Items, OrderItemResponse{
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

func (h orderHandlers) create(w http.ResponseWriter, r *http.Request) {
	var input service.CreateOrderInput
	if err := httpx.Decode(w, r, &input); err != nil {
		httpx.Error(w, http.StatusBadRequest, "invalid order JSON, unknown field or invalid field type")
		return
	}
	order, err := h.container.Orders.CreateOrder(r.Context(), h.container.DB, input)
	if err != nil {
		orderErrors.Write(w, err)
		return
	}
	w.Header().Set("Location", fmt.Sprintf("/api/orders/%d", order.Order.OrderID))
	httpx.JSON(w, http.StatusCreated, publicOrder(order))
}

func (h orderHandlers) get(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.ID(w, r, "order")
	if !ok {
		return
	}
	order, err := h.container.Orders.GetOrder(r.Context(), h.container.DB, id)
	if err != nil {
		orderErrors.Write(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, publicOrder(order))
}

func (h orderHandlers) list(w http.ResponseWriter, r *http.Request) {
	limit, offset, ok := orderPagination(w, r)
	if !ok {
		return
	}
	orders, err := h.container.Orders.ListOrders(r.Context(), h.container.DB, limit, offset)
	if err != nil {
		orderErrors.Write(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, publicOrders(orders))
}

func (h orderHandlers) userOrders(w http.ResponseWriter, r *http.Request) {
	userID, ok := httpx.ID(w, r, "user")
	if !ok {
		return
	}
	limit, offset, ok := orderPagination(w, r)
	if !ok {
		return
	}
	orders, err := h.container.Orders.ListUserOrders(r.Context(), h.container.DB, userID, limit, offset)
	if err != nil {
		orderErrors.Write(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, publicOrders(orders))
}

func publicOrders(orders []model.OrderDetails) []OrderResponse {
	response := make([]OrderResponse, 0, len(orders))
	for i := range orders {
		response = append(response, publicOrder(&orders[i]))
	}
	return response
}

func orderPagination(w http.ResponseWriter, r *http.Request) (int, int, bool) {
	limit, offset, err := httpx.Pagination(r.URL.Query())
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return 0, 0, false
	}
	return limit, offset, true
}

func (h orderHandlers) update(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.ID(w, r, "order")
	if !ok {
		return
	}
	var input service.UpdateOrderInput
	if err := httpx.Decode(w, r, &input); err != nil {
		httpx.Error(w, http.StatusBadRequest, "invalid order JSON, unknown field or invalid field type")
		return
	}
	if input.Items == nil && input.Note == nil {
		httpx.Error(w, http.StatusBadRequest, "provide items or note")
		return
	}
	order, err := h.container.Orders.UpdateOrder(r.Context(), h.container.DB, id, input)
	if err != nil {
		orderErrors.Write(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, publicOrder(order))
}

func (h orderHandlers) cancel(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.ID(w, r, "order")
	if !ok {
		return
	}
	if err := h.container.Orders.CancelOrder(r.Context(), h.container.DB, id); err != nil {
		orderErrors.Write(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h orderHandlers) pay(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.ID(w, r, "order")
	if !ok {
		return
	}
	var input payOrderReq
	if err := httpx.Decode(w, r, &input); err != nil {
		httpx.Error(w, http.StatusBadRequest, "invalid payment JSON, unknown field or invalid field type")
		return
	}
	order, err := h.container.Orders.PayOrder(r.Context(), h.container.DB, id, input.PaymentMethod)
	if err != nil {
		orderErrors.Write(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, publicOrder(order))
}

var orderErrors = httpx.ErrorStatuses{
	{service.ErrInvalidOrderID, http.StatusBadRequest},
	{service.ErrInvalidUserID, http.StatusBadRequest},
	{service.ErrInvalidPagination, http.StatusBadRequest},
	{service.ErrInvalidOrderInput, http.StatusUnprocessableEntity},
	{service.ErrOrderProductInactive, http.StatusUnprocessableEntity},
	{service.ErrOrderInsufficientStock, http.StatusUnprocessableEntity},
	{service.ErrOrderTotalLimit, http.StatusUnprocessableEntity},
	{service.ErrInvalidPaymentMethod, http.StatusUnprocessableEntity},
	{service.ErrInsufficientBalance, http.StatusUnprocessableEntity},
	{service.ErrOrderZeroTotal, http.StatusUnprocessableEntity},
	{service.ErrOrderNotFound, http.StatusNotFound},
	{service.ErrUserNotFound, http.StatusNotFound},
	{service.ErrProductNotFound, http.StatusNotFound},
	{service.ErrOrderStateConflict, http.StatusConflict},
	{service.ErrOrderPaymentConflict, http.StatusConflict},
}

package sales

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"myproject/internal/api/httpx"
	"myproject/internal/di"
	"myproject/internal/model"
	"myproject/internal/service"
)

type createUserReq struct {
	Username string `json:"username"`
	Email    string `json:"email"`
	Password string `json:"password"`
}

// Keep the amount's original decimal representation. Converting it to float64
// before validation would round money and accept scientific notation silently.
type topUpReq struct {
	Amount json.RawMessage `json:"amount"`
	Method string          `json:"method"`
}

// UserResponse keeps password hashes out of HTTP responses and represents a
// nullable timestamp as JSON null or a timestamp instead of sql.NullTime.
type UserResponse struct {
	UserID    int64      `json:"user_id"`
	Username  string     `json:"username"`
	Email     string     `json:"email"`
	Balance   float64    `json:"balance"`
	Status    string     `json:"status"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt *time.Time `json:"updated_at"`
}

// Represent SQL NULL as JSON null without changing the database model.
type BalanceTransactionResponse struct {
	TransactionID   int64     `json:"transaction_id"`
	UserID          int64     `json:"user_id"`
	PaymentID       *int64    `json:"payment_id"`
	TransactionType string    `json:"transaction_type"`
	Amount          float64   `json:"amount"`
	BalanceAfter    float64   `json:"balance_after"`
	CreatedAt       time.Time `json:"created_at"`
}

func publicUser(user *model.User) UserResponse {
	response := UserResponse{
		UserID: user.UserID, Username: user.Username, Email: user.Email,
		Balance: user.Balance, Status: user.Status, CreatedAt: user.CreatedAt,
	}
	if user.UpdatedAt.Valid {
		response.UpdatedAt = &user.UpdatedAt.Time
	}
	return response
}

type userHandlers struct{ container *di.Container }

func (h userHandlers) create(w http.ResponseWriter, r *http.Request) {
	var req createUserReq
	if err := httpx.Decode(w, r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	user, err := h.container.Users.CreateUser(r.Context(), h.container.DB, req.Username, req.Email, req.Password)
	if err != nil {
		userErrors.Write(w, err)
		return
	}
	w.Header().Set("Location", fmt.Sprintf("/api/users/%d", user.UserID))
	httpx.JSON(w, http.StatusCreated, map[string]int64{"user_id": user.UserID})
}

func (h userHandlers) get(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.ID(w, r, "user")
	if !ok {
		return
	}
	user, err := h.container.Users.GetUser(r.Context(), h.container.DB, id)
	if err != nil {
		userErrors.Write(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, publicUser(user))
}

func (h userHandlers) list(w http.ResponseWriter, r *http.Request) {
	query, limit, offset, err := httpx.ListParams(r)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	status, err := httpx.OptionalValue(query, "status")
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	search, err := httpx.OptionalValue(query, "search")
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	users, err := h.container.Users.ListUsers(r.Context(), h.container.DB, model.UserFilter{
		Limit: limit, Offset: offset, Status: status, Search: search,
	})
	if err != nil {
		userErrors.Write(w, err)
		return
	}
	response := make([]UserResponse, 0, len(users))
	for i := range users {
		response = append(response, publicUser(&users[i]))
	}
	httpx.JSON(w, http.StatusOK, response)
}

func (h userHandlers) update(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.ID(w, r, "user")
	if !ok {
		return
	}
	var req service.UpdateUserInput
	if err := httpx.Decode(w, r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Username == nil && req.Email == nil && req.Password == nil && req.Status == nil {
		httpx.Error(w, http.StatusBadRequest, "provide at least one user field")
		return
	}
	user, err := h.container.Users.UpdateUser(r.Context(), h.container.DB, id, req)
	if err != nil {
		userErrors.Write(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, publicUser(user))
}

func (h userHandlers) delete(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.ID(w, r, "user")
	if !ok {
		return
	}
	if err := h.container.Users.DeleteUser(r.Context(), h.container.DB, id); err != nil {
		userErrors.Write(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h userHandlers) balance(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.ID(w, r, "user")
	if !ok {
		return
	}
	balance, err := h.container.Users.GetBalance(r.Context(), h.container.DB, id)
	if err != nil {
		userErrors.Write(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, struct {
		UserID  int64   `json:"user_id"`
		Balance float64 `json:"balance"`
	}{UserID: id, Balance: balance})
}

func (h userHandlers) transactions(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.ID(w, r, "user")
	if !ok {
		return
	}
	limit, offset, err := httpx.Pagination(r.URL.Query())
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	entries, err := h.container.Balance.ListTransactions(r.Context(), h.container.DB, id, limit, offset)
	if err != nil {
		userErrors.Write(w, err)
		return
	}
	response := make([]BalanceTransactionResponse, 0, len(entries))
	for _, entry := range entries {
		var paymentID *int64
		if entry.PaymentID.Valid {
			id := entry.PaymentID.Int64
			paymentID = &id
		}
		response = append(response, BalanceTransactionResponse{
			TransactionID:   entry.TransactionID,
			UserID:          entry.UserID,
			PaymentID:       paymentID,
			TransactionType: entry.TransactionType,
			Amount:          entry.Amount,
			BalanceAfter:    entry.BalanceAfter,
			CreatedAt:       entry.CreatedAt,
		})
	}
	httpx.JSON(w, http.StatusOK, response)
}

func (h userHandlers) topUp(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.ID(w, r, "user")
	if !ok {
		return
	}
	keys := r.Header.Values("Idempotency-Key")
	if len(keys) != 1 {
		httpx.Error(w, http.StatusBadRequest, "provide exactly one Idempotency-Key header")
		return
	}
	var req topUpReq
	if err := httpx.Decode(w, r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	amount := bytes.TrimSpace(req.Amount)
	if len(amount) > 0 && amount[0] != '-' && (amount[0] < '0' || amount[0] > '9') {
		httpx.Error(w, http.StatusBadRequest, "amount must be a JSON number")
		return
	}
	result, err := h.container.Balance.TopUp(r.Context(), h.container.DB, id, string(amount), req.Method, keys[0])
	if err != nil {
		userErrors.Write(w, err)
		return
	}
	status := http.StatusCreated
	if result.Replayed {
		status = http.StatusOK
	}
	httpx.JSON(w, status, result)
}

var userErrors = httpx.ErrorStatuses{
	{service.ErrInvalidUserID, http.StatusBadRequest},
	{service.ErrInvalidPagination, http.StatusBadRequest},
	{service.ErrInvalidUserStatus, http.StatusBadRequest},
	{service.ErrInvalidUserSearch, http.StatusBadRequest},
	{service.ErrInvalidPaymentReference, http.StatusBadRequest},
	{service.ErrInvalidTopUpAmount, http.StatusUnprocessableEntity},
	{service.ErrInvalidPaymentMethod, http.StatusUnprocessableEntity},
	{service.ErrBalanceLimitExceeded, http.StatusUnprocessableEntity},
	{service.ErrPaymentReferenceConflict, http.StatusConflict},
	{service.ErrInvalidCredentials, http.StatusUnprocessableEntity},
	{service.ErrUserNotFound, http.StatusNotFound},
	{service.ErrUsernameTaken, http.StatusConflict},
	{service.ErrEmailTaken, http.StatusConflict},
	{service.ErrUserHasRelations, http.StatusConflict},
}

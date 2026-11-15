package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"time"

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

// userResponse keeps password hashes out of HTTP responses and represents a
// nullable timestamp as JSON null or a timestamp instead of sql.NullTime.
type userResponse struct {
	UserID    int64      `json:"user_id"`
	Username  string     `json:"username"`
	Email     string     `json:"email"`
	Balance   float64    `json:"balance"`
	Status    string     `json:"status"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt *time.Time `json:"updated_at"`
}

// Represent SQL NULL as JSON null without changing the database model.
type balanceTransactionResponse struct {
	TransactionID   int64     `json:"transaction_id"`
	UserID          int64     `json:"user_id"`
	PaymentID       *int64    `json:"payment_id"`
	TransactionType string    `json:"transaction_type"`
	Amount          float64   `json:"amount"`
	BalanceAfter    float64   `json:"balance_after"`
	CreatedAt       time.Time `json:"created_at"`
}

func publicUser(user *model.User) userResponse {
	response := userResponse{
		UserID: user.UserID, Username: user.Username, Email: user.Email,
		Balance: user.Balance, Status: user.Status, CreatedAt: user.CreatedAt,
	}
	if user.UpdatedAt.Valid {
		response.UpdatedAt = &user.UpdatedAt.Time
	}
	return response
}

type userHandlers struct{ container *di.Container }

func registerUserRoutes(mux *http.ServeMux, container *di.Container) {
	h := userHandlers{container: container}
	mux.HandleFunc("POST /api/users", h.create)
	mux.HandleFunc("GET /api/users", h.list)
	mux.HandleFunc("GET /api/users/{id}", h.get)
	mux.HandleFunc("PATCH /api/users/{id}", h.update)
	mux.HandleFunc("DELETE /api/users/{id}", h.delete)
	mux.HandleFunc("GET /api/users/{id}/balance", h.balance)
	mux.HandleFunc("GET /api/users/{id}/transactions", h.transactions)
	mux.HandleFunc("POST /api/users/{id}/balance/topups", h.topUp)

	// Method-independent fallbacks preserve the JSON error format for 405s.
	mux.HandleFunc("/api/users", userMethodNotAllowed("GET, HEAD, POST"))
	mux.HandleFunc("/api/users/{id}", userMethodNotAllowed("DELETE, GET, HEAD, PATCH"))
	mux.HandleFunc("/api/users/{id}/balance", userMethodNotAllowed("GET, HEAD"))
	mux.HandleFunc("/api/users/{id}/transactions", userMethodNotAllowed("GET, HEAD"))
	mux.HandleFunc("/api/users/{id}/balance/topups", userMethodNotAllowed("POST"))
}

func (h userHandlers) create(w http.ResponseWriter, r *http.Request) {
	var req createUserReq
	if err := decodeUserJSON(w, r, &req); err != nil {
		writeUserJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	user, err := h.container.UserUseCase.CreateUser(r.Context(), h.container.DB, req.Username, req.Email, req.Password)
	if err != nil {
		writeUserServiceError(w, err)
		return
	}
	w.Header().Set("Location", fmt.Sprintf("/api/users/%d", user.UserID))
	writeUserJSON(w, http.StatusCreated, map[string]int64{"user_id": user.UserID})
}

func (h userHandlers) get(w http.ResponseWriter, r *http.Request) {
	id, ok := userIDFromRequest(w, r)
	if !ok {
		return
	}
	user, err := h.container.UserUseCase.GetUser(r.Context(), h.container.DB, id)
	if err != nil {
		writeUserServiceError(w, err)
		return
	}
	writeUserJSON(w, http.StatusOK, publicUser(user))
}

func (h userHandlers) list(w http.ResponseWriter, r *http.Request) {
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
	users, err := h.container.UserUseCase.ListUsers(r.Context(), h.container.DB, limit, offset)
	if err != nil {
		writeUserServiceError(w, err)
		return
	}
	response := make([]userResponse, 0, len(users))
	for i := range users {
		response = append(response, publicUser(&users[i]))
	}
	writeUserJSON(w, http.StatusOK, response)
}

func (h userHandlers) update(w http.ResponseWriter, r *http.Request) {
	id, ok := userIDFromRequest(w, r)
	if !ok {
		return
	}
	var req service.UpdateUserInput
	if err := decodeUserJSON(w, r, &req); err != nil {
		writeUserJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Username == nil && req.Email == nil && req.Password == nil && req.Status == nil {
		writeUserJSONError(w, http.StatusBadRequest, "provide at least one user field")
		return
	}
	user, err := h.container.UserUseCase.UpdateUser(r.Context(), h.container.DB, id, req)
	if err != nil {
		writeUserServiceError(w, err)
		return
	}
	writeUserJSON(w, http.StatusOK, publicUser(user))
}

func (h userHandlers) delete(w http.ResponseWriter, r *http.Request) {
	id, ok := userIDFromRequest(w, r)
	if !ok {
		return
	}
	if err := h.container.UserUseCase.DeleteUser(r.Context(), h.container.DB, id); err != nil {
		writeUserServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h userHandlers) balance(w http.ResponseWriter, r *http.Request) {
	id, ok := userIDFromRequest(w, r)
	if !ok {
		return
	}
	balance, err := h.container.UserUseCase.GetBalance(r.Context(), h.container.DB, id)
	if err != nil {
		writeUserServiceError(w, err)
		return
	}
	writeUserJSON(w, http.StatusOK, struct {
		UserID  int64   `json:"user_id"`
		Balance float64 `json:"balance"`
	}{UserID: id, Balance: balance})
}

func (h userHandlers) transactions(w http.ResponseWriter, r *http.Request) {
	id, ok := userIDFromRequest(w, r)
	if !ok {
		return
	}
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
	entries, err := h.container.BalanceUseCase.ListTransactions(r.Context(), h.container.DB, id, limit, offset)
	if err != nil {
		writeUserServiceError(w, err)
		return
	}
	response := make([]balanceTransactionResponse, 0, len(entries))
	for _, entry := range entries {
		var paymentID *int64
		if entry.PaymentID.Valid {
			id := entry.PaymentID.Int64
			paymentID = &id
		}
		response = append(response, balanceTransactionResponse{
			TransactionID:   entry.TransactionID,
			UserID:          entry.UserID,
			PaymentID:       paymentID,
			TransactionType: entry.TransactionType,
			Amount:          entry.Amount,
			BalanceAfter:    entry.BalanceAfter,
			CreatedAt:       entry.CreatedAt,
		})
	}
	writeUserJSON(w, http.StatusOK, response)
}

func (h userHandlers) topUp(w http.ResponseWriter, r *http.Request) {
	id, ok := userIDFromRequest(w, r)
	if !ok {
		return
	}
	keys := r.Header.Values("Idempotency-Key")
	if len(keys) != 1 {
		writeUserJSONError(w, http.StatusBadRequest, "provide exactly one Idempotency-Key header")
		return
	}
	var req topUpReq
	if err := decodeUserJSON(w, r, &req); err != nil {
		writeUserJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	amount := bytes.TrimSpace(req.Amount)
	if len(amount) > 0 && amount[0] != '-' && (amount[0] < '0' || amount[0] > '9') {
		writeUserJSONError(w, http.StatusBadRequest, "amount must be a JSON number")
		return
	}
	result, err := h.container.BalanceUseCase.TopUp(r.Context(), h.container.DB, id, string(amount), req.Method, keys[0])
	if err != nil {
		writeUserServiceError(w, err)
		return
	}
	status := http.StatusCreated
	if result.Replayed {
		status = http.StatusOK
	}
	writeUserJSON(w, status, result)
}

func userIDFromRequest(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeUserJSONError(w, http.StatusBadRequest, "user id must be a positive integer")
		return 0, false
	}
	return id, true
}

func paginationValue(r *http.Request, key string, fallback, minimum, maximum int) (int, error) {
	values, present := r.URL.Query()[key]
	if !present {
		return fallback, nil
	}
	if len(values) != 1 {
		return 0, fmt.Errorf("provide %s once", key)
	}
	value, err := strconv.Atoi(values[0])
	if err != nil || value < minimum || (maximum >= 0 && value > maximum) {
		return 0, fmt.Errorf("invalid %s", key)
	}
	return value, nil
}

// Decode one JSON object. Reject null fields, unknown fields, trailing JSON,
// and oversized bodies before passing the input to the service.
func decodeUserJSON(w http.ResponseWriter, r *http.Request, target any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	var raw json.RawMessage
	if err := decoder.Decode(&raw); err != nil {
		return errors.New("invalid or oversized JSON body")
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return errors.New("JSON body must be an object")
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("provide exactly one JSON object")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return errors.New("invalid JSON object")
	}
	for _, value := range fields {
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return errors.New("user fields cannot be null")
		}
	}
	decoder = json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return errors.New("unknown user field or invalid field type")
	}
	return nil
}

func writeUserServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrInvalidUserID):
		writeUserJSONError(w, http.StatusBadRequest, service.ErrInvalidUserID.Error())
	case errors.Is(err, service.ErrInvalidPagination):
		writeUserJSONError(w, http.StatusBadRequest, service.ErrInvalidPagination.Error())
	case errors.Is(err, service.ErrInvalidPaymentReference):
		writeUserJSONError(w, http.StatusBadRequest, service.ErrInvalidPaymentReference.Error())
	case errors.Is(err, service.ErrInvalidTopUpAmount):
		writeUserJSONError(w, http.StatusUnprocessableEntity, service.ErrInvalidTopUpAmount.Error())
	case errors.Is(err, service.ErrInvalidPaymentMethod):
		writeUserJSONError(w, http.StatusUnprocessableEntity, service.ErrInvalidPaymentMethod.Error())
	case errors.Is(err, service.ErrBalanceLimitExceeded):
		writeUserJSONError(w, http.StatusUnprocessableEntity, service.ErrBalanceLimitExceeded.Error())
	case errors.Is(err, service.ErrPaymentReferenceConflict):
		writeUserJSONError(w, http.StatusConflict, service.ErrPaymentReferenceConflict.Error())
	case errors.Is(err, service.ErrInvalidCredentials):
		writeUserJSONError(w, http.StatusUnprocessableEntity, service.ErrInvalidCredentials.Error())
	case errors.Is(err, service.ErrUserNotFound):
		writeUserJSONError(w, http.StatusNotFound, service.ErrUserNotFound.Error())
	case errors.Is(err, service.ErrUsernameTaken):
		writeUserJSONError(w, http.StatusConflict, service.ErrUsernameTaken.Error())
	case errors.Is(err, service.ErrEmailTaken):
		writeUserJSONError(w, http.StatusConflict, service.ErrEmailTaken.Error())
	case errors.Is(err, service.ErrUserHasRelations):
		writeUserJSONError(w, http.StatusConflict, service.ErrUserHasRelations.Error())
	default:
		log.Printf("user operation failed: %v", err)
		writeUserJSONError(w, http.StatusInternalServerError, "internal server error")
	}
}

func userMethodNotAllowed(allow string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Allow", allow)
		writeUserJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func writeUserJSONError(w http.ResponseWriter, status int, message string) {
	writeUserJSON(w, status, map[string]string{"error": message})
}

func writeUserJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		log.Printf("failed to encode user response: %v", err)
	}
}

//go:build integration

package api_test

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"

	"myproject/internal/api/sales"
)

func TestFinancialHTTPDemoFlowAgainstPostgreSQL(t *testing.T) {
	_, server := setupAPI(t)
	var created sales.UserResponse
	requestJSON(t, server, "POST", "/api/users", `{"username":"b12-client","email":"b12@example.test","password":"test-password"}`, nil, 201, &created)
	userPath := fmt.Sprintf("/api/users/%d", created.UserID)
	requestJSON(t, server, "POST", "/api/users", `{"username":"B12-CLIENT","email":"other@example.test","password":"test-password"}`, nil, 409, nil)
	var user map[string]json.RawMessage
	requestJSON(t, server, "GET", userPath, "", nil, 200, &user)
	if _, ok := user["password_hash"]; ok {
		t.Fatal("user response exposed password hash")
	}
	requestJSON(t, server, "PATCH", userPath, `{"email":"b12-updated@example.test"}`, nil, 200, nil)
	requestJSON(t, server, "GET", userPath+"/transactions", "", nil, 200, &[]json.RawMessage{})
	// An unrelated account can be deleted; a funded account must return409.
	var removable sales.UserResponse
	requestJSON(t, server, "POST", "/api/users", `{"username":"b12-remove","email":"remove@example.test","password":"test-password"}`, nil, 201, &removable)
	requestJSON(t, server, "DELETE", fmt.Sprintf("/api/users/%d", removable.UserID), "", nil, 204, nil)
	requestJSON(t, server, "GET", fmt.Sprintf("/api/users/%d", removable.UserID), "", nil, 404, nil)
	headers := map[string]string{"Idempotency-Key": "b12-http-payment-reference"}
	var topup struct {
		PaymentID, TransactionID int64
		Replayed                 bool
	}
	var topupJSON map[string]json.RawMessage
	requestJSON(t, server, "POST", userPath+"/balance/topups", `{"amount":100.00,"method":"card"}`, headers, 201, &topupJSON)
	if err := json.Unmarshal(topupJSON["payment_id"], &topup.PaymentID); err != nil {
		t.Fatal(err)
	}
	var replay map[string]json.RawMessage
	requestJSON(t, server, "POST", userPath+"/balance/topups", `{"amount":100.00,"method":"card"}`, headers, 200, &replay)
	if string(replay["payment_id"]) != string(topupJSON["payment_id"]) || string(replay["replayed"]) != "true" {
		t.Fatal("top-up replay did not return original payment")
	}
	requestJSON(t, server, "POST", userPath+"/balance/topups", `{"amount":101.00,"method":"card"}`, headers, 409, nil)
	requestJSON(t, server, "DELETE", userPath, "", nil, 409, nil)
	var first, second sales.ProductResponse
	requestJSON(t, server, "POST", "/api/products", `{"sku":"B12-A","name":"Drink","category":"Drinks","price":10.29,"stock_quantity":4}`, nil, 201, &first)
	requestJSON(t, server, "POST", "/api/products", `{"sku":"B12-B","name":"Snack","category":"Food","price":5.11,"stock_quantity":3}`, nil, 201, &second)
	firstPath, secondPath := fmt.Sprintf("/api/products/%d", first.ProductID), fmt.Sprintf("/api/products/%d", second.ProductID)
	requestJSON(t, server, "POST", "/api/products", `{"sku":"B12-A","name":"Duplicate","category":"Food","price":1}`, nil, 409, nil)
	requestJSON(t, server, "POST", "/api/products", `{"sku":"B12-NEG","name":"Invalid","category":"Food","price":-1}`, nil, 422, nil)
	requestJSON(t, server, "POST", firstPath+"/stock", `{"quantity":1}`, nil, 200, &first)
	if first.StockQuantity != 5 {
		t.Fatal("stock was not replenished")
	}
	var draft sales.OrderResponse
	orderBody := fmt.Sprintf(`{"user_id":%d,"items":[{"product_id":%d,"quantity":2},{"product_id":%d,"quantity":2}]}`, created.UserID, first.ProductID, second.ProductID)
	requestJSON(t, server, "POST", "/api/orders", orderBody, nil, 201, &draft)
	orderPath := fmt.Sprintf("/api/orders/%d", draft.OrderID)
	if draft.TotalAmount != 30.80 {
		t.Fatalf("initial total: %v", draft.TotalAmount)
	}
	requestJSON(t, server, "PATCH", firstPath, `{"price":200}`, nil, 200, nil)
	requestJSON(t, server, "PATCH", orderPath, fmt.Sprintf(`{"items":[{"product_id":%d,"quantity":2},{"product_id":%d,"quantity":1}]}`, first.ProductID, second.ProductID), nil, 200, &draft)
	if draft.TotalAmount != 25.69 {
		t.Fatal("changing catalogue price changed the saved order price")
	}
	requestJSON(t, server, "POST", orderPath+"/pay", `{"payment_method":"balance"}`, nil, 200, &draft)
	requestJSON(t, server, "POST", orderPath+"/pay", `{"payment_method":"balance"}`, nil, 409, nil)
	requestJSON(t, server, "PATCH", orderPath, `{"note":"cannot edit paid order"}`, nil, 409, nil)
	requestJSON(t, server, "DELETE", orderPath, "", nil, 409, nil)
	requestJSON(t, server, "GET", firstPath, "", nil, 200, &first)
	requestJSON(t, server, "GET", secondPath, "", nil, 200, &second)
	if first.StockQuantity != 3 || second.StockQuantity != 2 {
		t.Fatal("stock was not decremented exactly once")
	}
	var balance struct {
		Balance float64 `json:"balance"`
	}
	requestJSON(t, server, "GET", userPath+"/balance", "", nil, 200, &balance)
	if balance.Balance != 74.31 {
		t.Fatalf("incorrect wallet: %v", balance.Balance)
	}
	// A draft is possible without enough money. Paying it must leave no payment.
	var expensive sales.OrderResponse
	requestJSON(t, server, "POST", "/api/orders", fmt.Sprintf(`{"user_id":%d,"items":[{"product_id":%d,"quantity":1}]}`, created.UserID, first.ProductID), nil, 201, &expensive)
	expensivePath := fmt.Sprintf("/api/orders/%d", expensive.OrderID)
	requestJSON(t, server, "POST", expensivePath+"/pay", `{"payment_method":"balance"}`, nil, 422, nil)
	requestJSON(t, server, "GET", expensivePath, "", nil, 200, &expensive)
	if expensive.Status != "new" {
		t.Fatal("insufficient funds changed order status")
	}
	// Two orders may reference unreserved stock; concurrent payment of the same
	// order succeeds once, and the other order subsequently reports a shortage.
	var cashOrder, shortOrder sales.OrderResponse
	body := fmt.Sprintf(`{"user_id":%d,"items":[{"product_id":%d,"quantity":2}]}`, created.UserID, second.ProductID)
	requestJSON(t, server, "POST", "/api/orders", body, nil, 201, &cashOrder)
	requestJSON(t, server, "POST", "/api/orders", body, nil, 201, &shortOrder)
	start, outcomes := make(chan struct{}), make(chan int, 8)
	var workers sync.WaitGroup
	for i := 0; i < 8; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			response, err := server.Client().Post(server.URL+fmt.Sprintf("/api/orders/%d/pay", cashOrder.OrderID), "application/json", strings.NewReader(`{"payment_method":"cash"}`))
			if err != nil {
				outcomes <- 0
				return
			}
			_, _ = io.Copy(io.Discard, response.Body)
			response.Body.Close()
			outcomes <- response.StatusCode
		}()
	}
	close(start)
	workers.Wait()
	close(outcomes)
	successes := 0
	for status := range outcomes {
		if status == 200 {
			successes++
		} else if status != 409 {
			t.Fatalf("concurrent payment status=%d", status)
		}
	}
	if successes != 1 {
		t.Fatalf("concurrent payment successes=%d", successes)
	}
	requestJSON(t, server, "POST", fmt.Sprintf("/api/orders/%d/pay", shortOrder.OrderID), `{"payment_method":"card"}`, nil, 422, nil)
	requestJSON(t, server, "DELETE", fmt.Sprintf("/api/orders/%d", shortOrder.OrderID), "", nil, 204, nil)
	requestJSON(t, server, "GET", secondPath, "", nil, 200, &second)
	if second.StockQuantity != 0 {
		t.Fatal("concurrent payment oversold inventory")
	}
	requestJSON(t, server, "GET", userPath+"/balance", "", nil, 200, &balance)
	if balance.Balance != 74.31 {
		t.Fatal("cash/failed payments changed wallet")
	}
	requestJSON(t, server, "DELETE", firstPath, "", nil, 409, nil)
	requestJSON(t, server, "PATCH", firstPath, `{"is_active":false}`, nil, 200, &first)
	if first.IsActive {
		t.Fatal("linked product was not deactivated")
	}
	var history []sales.BalanceTransactionResponse
	requestJSON(t, server, "GET", userPath+"/transactions", "", nil, 200, &history)
	if len(history) != 2 || history[0].TransactionType != "order_payment" || history[0].Amount != -25.69 || history[1].TransactionType != "topup" {
		t.Fatalf("history: %+v", history)
	}
	requestJSON(t, server, "GET", userPath+"/orders", "", nil, 200, &[]sales.OrderResponse{})
}

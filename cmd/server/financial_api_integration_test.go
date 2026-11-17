//go:build integration

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"myproject/internal/config"
	"myproject/internal/di"

	"github.com/jackc/pgx/v5"
)

// This fixture installs the same scripts as install.sql in a generated DB.
// It never installs tables into the database named by TEST_POSTGRES_URL.
func financialHTTPFixture(t *testing.T) (*di.Container, *httptest.Server) {
	t.Helper()
	dsn := os.Getenv("TEST_POSTGRES_URL")
	if dsn == "" {
		t.Skip("set TEST_POSTGRES_URL to a test PostgreSQL role with CREATEDB")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close(context.Background()) })
	var entropy [12]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		t.Fatal(err)
	}
	name := "pcclub_b12_http_" + hex.EncodeToString(entropy[:])
	quoted := pgx.Identifier{name}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+quoted); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if !strings.HasPrefix(name, "pcclub_b12_http_") || len(name) != len("pcclub_b12_http_")+24 {
			t.Error("refusing to drop unowned database")
			return
		}
		cleanupCtx, done := context.WithTimeout(context.Background(), 15*time.Second)
		defer done()
		if _, err := admin.Exec(cleanupCtx, "DROP DATABASE "+quoted+" WITH (FORCE)"); err != nil {
			t.Errorf("drop isolated HTTP database: %v", err)
		}
	})
	pgConfig, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	pgConfig.Database = name
	conn, err := pgx.ConnectConfig(ctx, pgConfig)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	for _, script := range []string{"create_comp_club.sql", "b10_routines.sql", "b10_integrity.sql", "b11_financial_audit.sql", "b12_performance.sql", "a05_pricing_locks.sql", "a06_availability.sql", "a07_reservations.sql", "a08_sessions.sql", "a09_concurrency.sql", "a10_reservation_audit.sql", "a11_performance.sql"} {
		data, err := os.ReadFile(filepath.Join("..", "..", "SQL_Scripts", script))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Exec(ctx, string(data), pgx.QueryExecModeSimpleProtocol); err != nil {
			t.Fatalf("install %s: %v", script, err)
		}
	}
	// ConnConfig.ConnString retains the original DSN even after Database changes.
	// Explicitly point DI at the generated database as well as the setup connection.
	isolatedDSN := dsn + " dbname=" + name
	if parsed, err := url.Parse(dsn); err == nil && (parsed.Scheme == "postgres" || parsed.Scheme == "postgresql") {
		parsed.Path, parsed.RawPath = "/"+name, ""
		query := parsed.Query()
		query.Del("dbname")
		parsed.RawQuery = query.Encode()
		isolatedDSN = parsed.String()
	}
	c, err := di.NewContainer(ctx, &config.Config{PostgresURL: isolatedDSN, BcryptCost: 4, AuditReadToken: auditTestToken})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Pool.Close)
	server := httptest.NewServer(newServerMux(c))
	t.Cleanup(server.Close)
	return c, server
}

func financialHTTPRequest(t *testing.T, server *httptest.Server, method, path, body string, headers map[string]string, want int, result any) {
	t.Helper()
	request, err := http.NewRequest(method, server.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != want {
		t.Fatalf("%s %s: got %d, want %d: %s", method, path, response.StatusCode, want, payload)
	}
	if result != nil {
		if err := json.Unmarshal(payload, result); err != nil {
			t.Fatalf("decode %s: %v: %s", path, err, payload)
		}
	}
}

func TestFinancialHTTPDemoFlowAgainstPostgreSQL(t *testing.T) {
	c, server := financialHTTPFixture(t)
	var created struct {
		UserID int64 `json:"user_id"`
	}
	financialHTTPRequest(t, server, "POST", "/api/users", `{"username":"b12-client","email":"b12@example.test","password":"test-password"}`, nil, 201, &created)
	userPath := fmt.Sprintf("/api/users/%d", created.UserID)
	financialHTTPRequest(t, server, "POST", "/api/users", `{"username":"B12-CLIENT","email":"other@example.test","password":"test-password"}`, nil, 409, nil)
	var user map[string]json.RawMessage
	financialHTTPRequest(t, server, "GET", userPath, "", nil, 200, &user)
	if _, ok := user["password_hash"]; ok {
		t.Fatal("user response exposed password hash")
	}
	financialHTTPRequest(t, server, "PATCH", userPath, `{"email":"b12-updated@example.test"}`, nil, 200, nil)
	financialHTTPRequest(t, server, "GET", userPath+"/transactions", "", nil, 200, &[]json.RawMessage{})
	// An unrelated account can be deleted; a funded account must return409.
	var removable struct {
		UserID int64 `json:"user_id"`
	}
	financialHTTPRequest(t, server, "POST", "/api/users", `{"username":"b12-remove","email":"remove@example.test","password":"test-password"}`, nil, 201, &removable)
	financialHTTPRequest(t, server, "DELETE", fmt.Sprintf("/api/users/%d", removable.UserID), "", nil, 204, nil)
	financialHTTPRequest(t, server, "GET", fmt.Sprintf("/api/users/%d", removable.UserID), "", nil, 404, nil)
	headers := map[string]string{"Idempotency-Key": "b12-http-payment-reference"}
	var topup struct {
		PaymentID, TransactionID int64
		Replayed                 bool
	}
	var topupJSON map[string]json.RawMessage
	financialHTTPRequest(t, server, "POST", userPath+"/balance/topups", `{"amount":100.00,"method":"card"}`, headers, 201, &topupJSON)
	if err := json.Unmarshal(topupJSON["payment_id"], &topup.PaymentID); err != nil {
		t.Fatal(err)
	}
	var replay map[string]json.RawMessage
	financialHTTPRequest(t, server, "POST", userPath+"/balance/topups", `{"amount":100.00,"method":"card"}`, headers, 200, &replay)
	if string(replay["payment_id"]) != string(topupJSON["payment_id"]) || string(replay["replayed"]) != "true" {
		t.Fatal("top-up replay did not return original payment")
	}
	financialHTTPRequest(t, server, "POST", userPath+"/balance/topups", `{"amount":101.00,"method":"card"}`, headers, 409, nil)
	financialHTTPRequest(t, server, "DELETE", userPath, "", nil, 409, nil)
	var first, second productResponse
	financialHTTPRequest(t, server, "POST", "/api/products", `{"sku":"B12-A","name":"Drink","category":"Drinks","price":10.29,"stock_quantity":4}`, nil, 201, &first)
	financialHTTPRequest(t, server, "POST", "/api/products", `{"sku":"B12-B","name":"Snack","category":"Food","price":5.11,"stock_quantity":3}`, nil, 201, &second)
	firstPath, secondPath := fmt.Sprintf("/api/products/%d", first.ProductID), fmt.Sprintf("/api/products/%d", second.ProductID)
	financialHTTPRequest(t, server, "POST", "/api/products", `{"sku":"B12-A","name":"Duplicate","category":"Food","price":1}`, nil, 409, nil)
	financialHTTPRequest(t, server, "POST", "/api/products", `{"sku":"B12-NEG","name":"Invalid","category":"Food","price":-1}`, nil, 422, nil)
	financialHTTPRequest(t, server, "POST", firstPath+"/stock", `{"quantity":1}`, nil, 200, &first)
	if first.StockQuantity != 5 {
		t.Fatal("stock was not replenished")
	}
	var draft orderResponse
	orderBody := fmt.Sprintf(`{"user_id":%d,"items":[{"product_id":%d,"quantity":2},{"product_id":%d,"quantity":2}]}`, created.UserID, first.ProductID, second.ProductID)
	financialHTTPRequest(t, server, "POST", "/api/orders", orderBody, nil, 201, &draft)
	orderPath := fmt.Sprintf("/api/orders/%d", draft.OrderID)
	if draft.TotalAmount != 30.80 {
		t.Fatalf("initial total: %v", draft.TotalAmount)
	}
	financialHTTPRequest(t, server, "PATCH", firstPath, `{"price":200}`, nil, 200, nil)
	financialHTTPRequest(t, server, "PATCH", orderPath, fmt.Sprintf(`{"items":[{"product_id":%d,"quantity":2},{"product_id":%d,"quantity":1}]}`, first.ProductID, second.ProductID), nil, 200, &draft)
	if draft.TotalAmount != 25.69 {
		t.Fatal("changing catalogue price changed the saved order price")
	}
	financialHTTPRequest(t, server, "POST", orderPath+"/pay", `{"payment_method":"balance"}`, nil, 200, &draft)
	financialHTTPRequest(t, server, "POST", orderPath+"/pay", `{"payment_method":"balance"}`, nil, 409, nil)
	financialHTTPRequest(t, server, "PATCH", orderPath, `{"note":"cannot edit paid order"}`, nil, 409, nil)
	financialHTTPRequest(t, server, "DELETE", orderPath, "", nil, 409, nil)
	financialHTTPRequest(t, server, "GET", firstPath, "", nil, 200, &first)
	financialHTTPRequest(t, server, "GET", secondPath, "", nil, 200, &second)
	if first.StockQuantity != 3 || second.StockQuantity != 2 {
		t.Fatal("stock was not decremented exactly once")
	}
	var balance struct {
		Balance float64 `json:"balance"`
	}
	financialHTTPRequest(t, server, "GET", userPath+"/balance", "", nil, 200, &balance)
	if balance.Balance != 74.31 {
		t.Fatalf("incorrect wallet: %v", balance.Balance)
	}
	// A draft is possible without enough money. Paying it must leave no payment.
	var expensive orderResponse
	financialHTTPRequest(t, server, "POST", "/api/orders", fmt.Sprintf(`{"user_id":%d,"items":[{"product_id":%d,"quantity":1}]}`, created.UserID, first.ProductID), nil, 201, &expensive)
	expensivePath := fmt.Sprintf("/api/orders/%d", expensive.OrderID)
	financialHTTPRequest(t, server, "POST", expensivePath+"/pay", `{"payment_method":"balance"}`, nil, 422, nil)
	financialHTTPRequest(t, server, "GET", expensivePath, "", nil, 200, &expensive)
	if expensive.Status != "new" {
		t.Fatal("insufficient funds changed order status")
	}
	// Two orders may reference unreserved stock; concurrent payment of the same
	// order succeeds once, and the other order subsequently reports a shortage.
	var cashOrder, shortOrder orderResponse
	body := fmt.Sprintf(`{"user_id":%d,"items":[{"product_id":%d,"quantity":2}]}`, created.UserID, second.ProductID)
	financialHTTPRequest(t, server, "POST", "/api/orders", body, nil, 201, &cashOrder)
	financialHTTPRequest(t, server, "POST", "/api/orders", body, nil, 201, &shortOrder)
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
	financialHTTPRequest(t, server, "POST", fmt.Sprintf("/api/orders/%d/pay", shortOrder.OrderID), `{"payment_method":"card"}`, nil, 422, nil)
	financialHTTPRequest(t, server, "DELETE", fmt.Sprintf("/api/orders/%d", shortOrder.OrderID), "", nil, 204, nil)
	financialHTTPRequest(t, server, "GET", secondPath, "", nil, 200, &second)
	if second.StockQuantity != 0 {
		t.Fatal("concurrent payment oversold inventory")
	}
	financialHTTPRequest(t, server, "GET", userPath+"/balance", "", nil, 200, &balance)
	if balance.Balance != 74.31 {
		t.Fatal("cash/failed payments changed wallet")
	}
	financialHTTPRequest(t, server, "DELETE", firstPath, "", nil, 409, nil)
	financialHTTPRequest(t, server, "PATCH", firstPath, `{"is_active":false}`, nil, 200, &first)
	if first.IsActive {
		t.Fatal("linked product was not deactivated")
	}
	var history []balanceTransactionResponse
	financialHTTPRequest(t, server, "GET", userPath+"/transactions", "", nil, 200, &history)
	if len(history) != 2 || history[0].TransactionType != "order_payment" || history[0].Amount != -25.69 || history[1].TransactionType != "topup" {
		t.Fatalf("history: %+v", history)
	}
	financialHTTPRequest(t, server, "GET", userPath+"/orders", "", nil, 200, &[]orderResponse{})
	financialHTTPRequest(t, server, "GET", "/api/audit", "", nil, 401, nil)
	var audit []auditResponse
	financialHTTPRequest(t, server, "GET", "/api/audit?entity_name=payments", "", map[string]string{"Authorization": "Bearer " + auditTestToken}, 200, &audit)
	if len(audit) != 3 {
		t.Fatalf("expected top-up, wallet order and cash order audits, got %d", len(audit))
	}
	for _, entry := range audit {
		payload, _ := json.Marshal(entry)
		if entry.Operation != "INSERT" || !bytes.Equal(entry.OldData, []byte("null")) || bytes.Contains(payload, []byte("password")) || bytes.Contains(payload, []byte("b12-http-payment-reference")) {
			t.Fatalf("unsafe or duplicate audit: %s", payload)
		}
	}
	// This reproduces real DI/HTTP behavior with disabled audit access.
	c.Config.AuditReadToken = ""
	financialHTTPRequest(t, server, "GET", "/api/audit", "", map[string]string{"Authorization": "Bearer " + auditTestToken}, 404, nil)
}

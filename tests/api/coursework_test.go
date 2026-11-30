package api_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"myproject/internal/api"
	"myproject/internal/importer"
)

func request(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	return w
}

func TestCourseworkAgainstPostgreSQL(t *testing.T) {
	url := os.Getenv("PC_CLUB_TEST_URL")
	if url == "" {
		t.Skip("set PC_CLUB_TEST_URL to pcclub_app in an isolated, installed database")
	}
	ctx := t.Context()
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h := api.New(db)
	call := func(method, path, body string, status int) string {
		t.Helper()
		w := request(h, method, path, body)
		if w.Code != status {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, w.Code, status, w.Body.String())
		}
		return w.Body.String()
	}
	create := func(path, key, body string) int64 {
		t.Helper()
		payload := call("POST", path, body, 201)
		var result map[string]json.RawMessage
		if err := json.Unmarshal([]byte(payload), &result); err != nil {
			t.Fatal(err)
		}
		id, err := strconv.ParseInt(string(result[key]), 10, 64)
		if err != nil || id <= 0 {
			t.Fatalf("missing %s in %s", key, payload)
		}
		return id
	}
	suffix := strconv.FormatInt(time.Now().UnixNano(), 10)
	productURL := "/api/products"
	createProduct := func(sku, name string, stock int) int64 {
		return create(productURL, "product_id", fmt.Sprintf(
			`{"sku":%q,"name":%q,"category":%q,"price":25.50,"stock_quantity":%d}`,
			sku, name, suffix, stock))
	}
	call("GET", "/health", "", 200)
	stock := createProduct("A-"+suffix, "Water", 2)
	disposable := createProduct("B-"+suffix, "Apple", 3)
	itemURL := fmt.Sprintf("%s/%d", productURL, disposable)
	call("PATCH", itemURL, `{"name":"Apple juice","price":27.20}`, 200)
	call("GET", itemURL, "", 200)
	body := call("GET", productURL+"?category="+suffix+"&sort=name&limit=1", "", 200)
	if !strings.Contains(body, "Apple juice") || strings.Contains(body, "Water") {
		t.Fatalf("invalid filter, order or limit: %s", body)
	}
	body = call("GET", productURL+"?category="+suffix+"&sort=name&limit=1&offset=1", "", 200)
	if !strings.Contains(body, "Water") || strings.Contains(body, "Apple juice") {
		t.Fatalf("invalid offset: %s", body)
	}
	call("DELETE", itemURL, "", 204)
	call("GET", itemURL, "", 404)
	call("POST", productURL, `{"sku":"bad","price":1.001}`, 400)
	call("GET", productURL+"?sort=unknown", "", 400)

	// An existing SKU at the end of the batch rolls back the valid first row.
	csv := "sku,name,category,price,stock_quantity\nCSV-" + suffix + ",A,Drinks,1.00,1\nA-" + suffix + ",B,Drinks,2.00,1"
	if imported, err := importer.Products(ctx, db, strings.NewReader(csv)); err == nil || imported != 0 {
		t.Fatalf("conflicting CSV reported %d imported rows, error %v", imported, err)
	}
	var count int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM products WHERE sku=$1", "CSV-"+suffix).Scan(&count); err != nil || count != 0 {
		t.Fatalf("import left %d rows, error %v", count, err)
	}

	user := create("/api/users", "user_id", fmt.Sprintf(`{"username":%q,"email":%q}`, suffix, suffix+"@test.example"))
	zone := create("/api/zones", "zone_id", fmt.Sprintf(`{"name":%q}`, suffix))
	tariff := create("/api/tariffs", "tariff_id", fmt.Sprintf(`{"zone_id":%d,"name":"One hour","duration_minutes":60,"price":100}`, zone))
	places := make([]int64, 5)
	for i := range places {
		places[i] = create("/api/places", "place_id", fmt.Sprintf(`{"zone_id":%d,"place_number":%d}`, zone, i+1))
	}

	start := time.Now().UTC().Add(2 * time.Hour).Truncate(time.Second)
	end := start.Add(time.Hour)
	availability := "/api/places/available?starts_at=" + start.Format(time.RFC3339) + "&ends_at=" + end.Format(time.RFC3339) + "&zone_id=" + fmt.Sprint(zone)
	var available []json.RawMessage
	if err := json.Unmarshal([]byte(call("GET", availability, "", 200)), &available); err != nil || len(available) != 5 {
		t.Fatalf("availability before booking: %d, %v", len(available), err)
	}
	booking := fmt.Sprintf(`{"user_id":%d,"place_id":%d,"starts_at":%q,"ends_at":%q}`, user, places[4], start.Format(time.RFC3339), end.Format(time.RFC3339))
	bookingID := create("/api/reservations", "reservation_id", booking)
	bookingPath := fmt.Sprintf("/api/reservations/%d", bookingID)
	if body := call("GET", bookingPath, "", 200); !strings.Contains(body, `"status":"confirmed"`) {
		t.Fatalf("new booking is not confirmed: %s", body)
	}
	call("POST", "/api/reservations", booking, 409)
	if err := json.Unmarshal([]byte(call("GET", availability, "", 200)), &available); err != nil || len(available) != 4 {
		t.Fatalf("availability after booking: %d, %v", len(available), err)
	}
	call("POST", bookingPath+"/cancel", "", 200)
	if err := json.Unmarshal([]byte(call("GET", availability, "", 200)), &available); err != nil || len(available) != 5 {
		t.Fatalf("availability after cancellation: %d, %v", len(available), err)
	}

	var sessionID int64
	for i := range 2 {
		sessionID = create("/api/sessions", "session_id", fmt.Sprintf(
			`{"user_id":%d,"place_id":%d,"tariff_id":%d,"method":"cash"}`, user, places[i], tariff))
	}
	call("POST", "/api/sessions", fmt.Sprintf(`{"user_id":%d,"place_id":%d,"tariff_id":%d,"method":"cash"}`, user, places[0], tariff), 409)

	// A holds the zone lock with the third session uncommitted. B can price
	// its session only after A commits, and it must see the new active session.
	a, err := db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Release()
	b, err := db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Release()
	tx, err := a.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	const startSQL = "SELECT occupancy_multiplier::float8 FROM start_session($1,$2,$3,NULL,'card')"
	var marker float64
	if err = tx.QueryRow(ctx, startSQL, user, places[2], tariff).Scan(&marker); err != nil || marker != 1 {
		t.Fatalf("third place must price at 60%%: %v, error %v", marker, err)
	}
	pid := b.Conn().PgConn().PID()
	type result struct {
		factor float64
		err    error
	}
	done := make(chan result, 1)
	go func() {
		var got result
		got.err = b.QueryRow(ctx, startSQL, user, places[3], tariff).Scan(&got.factor)
		done <- got
	}()
	deadline := time.Now().Add(3 * time.Second)
	blocked := false
	for time.Now().Before(deadline) {
		err = db.QueryRow(ctx, "SELECT cardinality(pg_blocking_pids($1))>0", int32(pid)).Scan(&blocked)
		if err != nil || blocked {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil || !blocked {
		t.Errorf("second connection did not wait for the zone lock: %v", err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	priced := <-done
	if priced.err != nil || priced.factor != 1.25 {
		t.Fatalf("fourth place must price at 80%%: %v, error %v", priced.factor, priced.err)
	}

	orders := "/api/orders"
	orderBody := fmt.Sprintf(`{"user_id":%d,"session_id":%d,"items":[{"product_id":%d,"quantity":2}]}`, user, sessionID, stock)
	first := create(orders, "order_id", orderBody)
	second := create(orders, "order_id", orderBody)
	var order struct{ Total float64 }
	if err := json.Unmarshal([]byte(call("GET", fmt.Sprintf("%s/%d", orders, first), "", 200)), &order); err != nil || order.Total != 51 {
		t.Fatalf("wrong displayed order total: %v, error %v", order.Total, err)
	}
	call("POST", fmt.Sprintf("%s/%d/pay", orders, first), `{"method":"card"}`, 200)
	var paid float64
	if err := db.QueryRow(ctx, "SELECT amount::float8 FROM payments WHERE order_id=$1", first).Scan(&paid); err != nil || paid != order.Total {
		t.Fatalf("charged %v, displayed %v, error %v", paid, order.Total, err)
	}
	call("POST", fmt.Sprintf("%s/%d/pay", orders, second), `{"method":"cash"}`, 409)
	call("POST", fmt.Sprintf("%s/%d/pay", orders, first), `{"method":"cash"}`, 409)
	body = call("GET", fmt.Sprintf("/api/products/%d", stock), "", 200)
	if !strings.Contains(body, `"stock_quantity":0`) {
		t.Fatalf("wrong stock after payment: %s", body)
	}
	body = call("POST", fmt.Sprintf("/api/products/%d/stock", stock), `{"quantity":3}`, 200)
	if !strings.Contains(body, `"stock_quantity":3`) {
		t.Fatalf("wrong stock after refill: %s", body)
	}
	call("POST", fmt.Sprintf("/api/sessions/%d/complete", sessionID), "", 200)
	const period = "?from=2020-01-01T00:00:00Z&to=2020-01-02T00:00:00Z"
	call("GET", "/api/reports/tariff-usage"+period, "", 200)
	call("GET", "/api/reports/zone-utilization"+period, "", 200)
	call("GET", "/api/reports/daily-revenue", "", 200)
	for _, query := range []string{"SELECT * FROM audit_log", "UPDATE payments SET amount=0",
		"UPDATE products SET stock_quantity=0", "REFRESH MATERIALIZED VIEW mv_daily_revenue",
		"CREATE TABLE forbidden(id int)"} {
		_, err = db.Exec(ctx, query)
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.Code != "42501" {
			t.Fatalf("expected permission denied for %q, got %v", query, err)
		}
	}
}

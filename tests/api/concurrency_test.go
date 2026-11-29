//go:build integration

package api_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"myproject/internal/api/club"
	"myproject/internal/api/sales"
	"myproject/internal/di"
)

func TestConcurrentBookingsHaveOneWinner(t *testing.T) {
	c, server := setupAPI(t)
	// Each server owns a separate pool connected to the same disposable database.
	other, err := di.NewContainer(t.Context(), c.Config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(other.Pool.Close)
	second := newHTTPTestServer(t, other)
	var zone club.ZoneResponse
	requestJSON(t, server, "POST", "/api/zones", `{"name":"A09 concurrent bookings"}`, nil, 201, &zone)
	var place club.PlaceResponse
	requestJSON(t, server, "POST", "/api/places", fmt.Sprintf(`{"zone_id":%d,"place_number":1}`, zone.ZoneID), nil, 201, &place)
	requestJSON(t, server, "POST", "/api/devices", fmt.Sprintf(`{"place_id":%d,"cpu":"CPU","gpu":"GPU","ram_gb":16}`, place.PlaceID), nil, 201, nil)
	start := time.Now().UTC().Add(time.Hour)
	ready := make(chan struct{})
	type outcome struct {
		status int
		err    error
	}
	results := make(chan outcome, 2)
	for i, target := range []*httptest.Server{server, second} {
		var user sales.UserResponse
		requestJSON(t, server, "POST", "/api/users", fmt.Sprintf(`{"username":"player-%d","email":"player-%d@example.test","password":"test-password"}`, i, i), nil, 201, &user)
		body := fmt.Sprintf(`{"user_id":%d,"place_id":%d,"starts_at":%q,"ends_at":%q}`, user.UserID, place.PlaceID, start.Format(time.RFC3339Nano), start.Add(time.Hour).Format(time.RFC3339Nano))
		go func() {
			<-ready
			res, err := target.Client().Post(target.URL+"/api/reservations", "application/json", strings.NewReader(body))
			if err != nil {
				results <- outcome{err: err}
				return
			}
			res.Body.Close()
			results <- outcome{status: res.StatusCode}
		}()
	}
	close(ready)
	counts := map[int]int{}
	for range 2 {
		got := <-results
		if got.err != nil {
			t.Fatal(got.err)
		}
		counts[got.status]++
	}
	if counts[http.StatusCreated] != 1 || counts[http.StatusConflict] != 1 {
		t.Fatalf("expected one booking and one conflict: %v", counts)
	}
	var bookings, events int
	if err := c.DB.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM reservations WHERE place_id=$1 AND status='pending'), (SELECT count(*) FROM audit_log WHERE entity_name='reservations' AND operation='INSERT')`, place.PlaceID).Scan(&bookings, &events); err != nil || bookings != 1 || events != 1 {
		t.Fatalf("bookings=%d audit=%d err=%v", bookings, events, err)
	}
}

func TestConcurrencyHTTPExhaustedSerializationRetriesRollBackBookingAndAudit(t *testing.T) {
	c, server := setupAPI(t)
	var zone club.ZoneResponse
	requestJSON(t, server, "POST", "/api/zones", `{"name":"A09 retry exhaustion"}`, nil, 201, &zone)
	var place club.PlaceResponse
	requestJSON(t, server, "POST", "/api/places", fmt.Sprintf(`{"zone_id":%d,"place_number":1}`, zone.ZoneID), nil, 201, &place)
	requestJSON(t, server, "POST", "/api/devices", fmt.Sprintf(`{"place_id":%d,"cpu":"CPU","gpu":"GPU","ram_gb":16}`, place.PlaceID), nil, 201, nil)
	var user sales.UserResponse
	requestJSON(t, server, "POST", "/api/users", `{"username":"a09-http-retry","email":"a09-http-retry@example.test","password":"test-password"}`, nil, 201, &user)
	// The nontransactional sequence measures actual PostgreSQL attempts. Every
	// audit failure aborts a transaction that has already inserted its booking.
	if _, err := c.DB.Exec(t.Context(), `CREATE SEQUENCE a09_http_retry_attempts;
		CREATE FUNCTION a09_http_fail_booking_audit() RETURNS TRIGGER LANGUAGE plpgsql AS $$
		BEGIN PERFORM nextval('public.a09_http_retry_attempts');
		RAISE EXCEPTION 'private PostgreSQL audit serialization details' USING ERRCODE='40001'; END $$;
		CREATE TRIGGER a09_http_fail_booking_audit BEFORE INSERT ON audit_log FOR EACH ROW
		WHEN (NEW.entity_name='reservations') EXECUTE FUNCTION a09_http_fail_booking_audit()`); err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Add(time.Hour)
	body := fmt.Sprintf(`{"user_id":%d,"place_id":%d,"starts_at":%q,"ends_at":%q}`, user.UserID, place.PlaceID, start.Format(time.RFC3339Nano), start.Add(time.Hour).Format(time.RFC3339Nano))
	response, err := server.Client().Post(server.URL+"/api/reservations", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	payload, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusServiceUnavailable || response.Header.Get("Retry-After") != "1" || strings.Contains(string(payload), "private") {
		t.Fatalf("temporary response: status=%d headers=%v body=%s", response.StatusCode, response.Header, payload)
	}
	var attempts, reservations, audits, payments, ledger int
	if err := c.DB.QueryRow(t.Context(), `SELECT
		(SELECT last_value FROM a09_http_retry_attempts),
		(SELECT count(*) FROM reservations),
		(SELECT count(*) FROM audit_log WHERE entity_name='reservations'),
		(SELECT count(*) FROM payments),
		(SELECT count(*) FROM balance_transactions)`).Scan(&attempts, &reservations, &audits, &payments, &ledger); err != nil {
		t.Fatal(err)
	}
	if attempts != 3 || reservations != 0 || audits != 0 || payments != 0 || ledger != 0 {
		t.Fatalf("aborted attempts left data: attempts=%d reservations=%d audits=%d payments=%d ledger=%d", attempts, reservations, audits, payments, ledger)
	}
	if _, err := c.DB.Exec(t.Context(), "DROP TRIGGER a09_http_fail_booking_audit ON audit_log"); err != nil {
		t.Fatal(err)
	}
	requestJSON(t, server, "POST", "/api/reservations", body, nil, 201, nil)
	if err := c.DB.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM reservations),(SELECT count(*) FROM audit_log WHERE entity_name='reservations')`).Scan(&reservations, &audits); err != nil || reservations != 1 || audits != 1 {
		t.Fatalf("retry after recovery duplicated or lost data: reservations=%d audits=%d err=%v", reservations, audits, err)
	}
}

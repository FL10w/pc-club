//go:build integration

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestConcurrencyHTTPTenBookingsAcrossServersHaveOneDatabaseWinner(t *testing.T) {
	c, server := financialHTTPFixture(t)
	second := httptest.NewServer(newServerMux(c))
	t.Cleanup(second.Close)
	var zone zoneResponse
	financialHTTPRequest(t, server, "POST", "/api/zones", `{"name":"A09 concurrent bookings"}`, nil, 201, &zone)
	var place placeResponse
	financialHTTPRequest(t, server, "POST", "/api/places", fmt.Sprintf(`{"zone_id":%d,"place_number":1}`, zone.ZoneID), nil, 201, &place)
	financialHTTPRequest(t, server, "POST", "/api/devices", fmt.Sprintf(`{"place_id":%d,"cpu":"CPU","gpu":"GPU","ram_gb":16}`, place.PlaceID), nil, 201, nil)
	users := make([]int64, 10)
	for i := range users {
		var user struct {
			UserID int64 `json:"user_id"`
		}
		financialHTTPRequest(t, server, "POST", "/api/users", fmt.Sprintf(`{"username":"a09-http-%d","email":"a09-http-%d@example.test","password":"test-password"}`, i, i), nil, 201, &user)
		users[i] = user.UserID
	}
	start := time.Now().UTC().Add(time.Hour).Truncate(time.Microsecond)
	end := start.Add(time.Hour)
	type result struct {
		status int
		body   []byte
		err    error
	}
	results := make(chan result, len(users))
	ready := make(chan struct{})
	for i, userID := range users {
		target := server
		if i%2 != 0 {
			target = second
		}
		go func() {
			<-ready
			body := fmt.Sprintf(`{"user_id":%d,"place_id":%d,"starts_at":%q,"ends_at":%q}`, userID, place.PlaceID, start.Format(time.RFC3339Nano), end.Format(time.RFC3339Nano))
			response, err := target.Client().Post(target.URL+"/api/reservations", "application/json", strings.NewReader(body))
			if err != nil {
				results <- result{err: err}
				return
			}
			defer response.Body.Close()
			payload, err := io.ReadAll(response.Body)
			results <- result{status: response.StatusCode, body: payload, err: err}
		}()
	}
	close(ready)
	statuses := map[int]int{}
	var winner reservationResponse
	for range users {
		got := <-results
		if got.err != nil {
			t.Fatal(got.err)
		}
		if got.status != http.StatusCreated && got.status != http.StatusConflict {
			t.Fatalf("unexpected concurrent booking: %d %s", got.status, got.body)
		}
		statuses[got.status]++
		if got.status == http.StatusCreated {
			if err := json.Unmarshal(got.body, &winner); err != nil {
				t.Fatal(err)
			}
		}
	}
	if statuses[201] != 1 || statuses[409] != 9 {
		t.Fatalf("need1winner9conflicts: %v", statuses)
	}
	var reservations, claims, audits, sessions, payments, ledger, overlaps int
	var balance float64
	if err := c.DB.QueryRow(t.Context(), `SELECT
		(SELECT count(*) FROM reservations),
		(SELECT count(*) FROM reservations WHERE place_id=$1 AND status IN ('pending','confirmed')),
		(SELECT count(*) FROM audit_log WHERE entity_name='reservations' AND operation='INSERT'),
		(SELECT count(*) FROM sessions),
		(SELECT count(*) FROM payments),
		(SELECT count(*) FROM balance_transactions),
		(SELECT count(*) FROM reservations a JOIN reservations b ON a.reservation_id<b.reservation_id AND a.place_id=b.place_id
		 WHERE a.status IN ('pending','confirmed') AND b.status IN ('pending','confirmed')
		 AND tstzrange(a.starts_at,a.ends_at,'[)')&&tstzrange(b.starts_at,b.ends_at,'[)')),
		(SELECT sum(balance) FROM users)`, place.PlaceID).Scan(&reservations, &claims, &audits, &sessions, &payments, &ledger, &overlaps, &balance); err != nil {
		t.Fatal(err)
	}
	if reservations != 1 || claims != 1 || audits != 1 || sessions != 0 || payments != 0 || ledger != 0 || overlaps != 0 || balance != 0 {
		t.Fatalf("database after conflicts: reservations=%d claims=%d audits=%d sessions=%d payments=%d ledger=%d overlaps=%d balance=%v", reservations, claims, audits, sessions, payments, ledger, overlaps, balance)
	}
	var stored reservationResponse
	financialHTTPRequest(t, server, "GET", fmt.Sprintf("/api/reservations/%d", winner.ReservationID), "", nil, 200, &stored)
	if stored.UserID != winner.UserID || stored.PlaceID != place.PlaceID || !stored.StartsAt.Equal(start) || !stored.EndsAt.Equal(end) || stored.Status != "pending" {
		t.Fatalf("winner was not stored consistently: %+v", stored)
	}
}

func TestConcurrencyHTTPExhaustedSerializationRetriesRollBackBookingAndAudit(t *testing.T) {
	c, server := financialHTTPFixture(t)
	var zone zoneResponse
	financialHTTPRequest(t, server, "POST", "/api/zones", `{"name":"A09 retry exhaustion"}`, nil, 201, &zone)
	var place placeResponse
	financialHTTPRequest(t, server, "POST", "/api/places", fmt.Sprintf(`{"zone_id":%d,"place_number":1}`, zone.ZoneID), nil, 201, &place)
	financialHTTPRequest(t, server, "POST", "/api/devices", fmt.Sprintf(`{"place_id":%d,"cpu":"CPU","gpu":"GPU","ram_gb":16}`, place.PlaceID), nil, 201, nil)
	var user struct {
		UserID int64 `json:"user_id"`
	}
	financialHTTPRequest(t, server, "POST", "/api/users", `{"username":"a09-http-retry","email":"a09-http-retry@example.test","password":"test-password"}`, nil, 201, &user)
	// The nontransactional sequence measures actual PostgreSQL attempts. Every
	// audit failure aborts a transaction that has already inserted its booking.
	if _, err := c.DB.Exec(t.Context(), `CREATE SEQUENCE a09_http_retry_attempts;
		CREATE FUNCTION a09_http_fail_booking_audit() RETURNS TRIGGER LANGUAGE plpgsql AS $$
		BEGIN PERFORM nextval('a09_http_retry_attempts');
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
	financialHTTPRequest(t, server, "POST", "/api/reservations", body, nil, 201, nil)
	if err := c.DB.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM reservations),(SELECT count(*) FROM audit_log WHERE entity_name='reservations')`).Scan(&reservations, &audits); err != nil || reservations != 1 || audits != 1 {
		t.Fatalf("retry after recovery duplicated or lost data: reservations=%d audits=%d err=%v", reservations, audits, err)
	}
}

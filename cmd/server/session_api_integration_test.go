//go:build integration

package main

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestSessionHTTPLifecycleBookingPaymentSnapshotsAndRepeatedCompletion(t *testing.T) {
	c, server := financialHTTPFixture(t)
	var zone zoneResponse
	financialHTTPRequest(t, server, "POST", "/api/zones", `{"name":"A08 lifecycle"}`, nil, 201, &zone)
	var place placeResponse
	financialHTTPRequest(t, server, "POST", "/api/places", fmt.Sprintf(`{"zone_id":%d,"place_number":1}`, zone.ZoneID), nil, 201, &place)
	financialHTTPRequest(t, server, "POST", "/api/devices", fmt.Sprintf(`{"place_id":%d,"cpu":"CPU","gpu":"GPU","ram_gb":16}`, place.PlaceID), nil, 201, nil)
	var first, other struct {
		UserID int64 `json:"user_id"`
	}
	financialHTTPRequest(t, server, "POST", "/api/users", `{"username":"a08-first","email":"first-a08@example.test","password":"test-password"}`, nil, 201, &first)
	financialHTTPRequest(t, server, "POST", "/api/users", `{"username":"a08-other","email":"other-a08@example.test","password":"test-password"}`, nil, 201, &other)
	userPath := fmt.Sprintf("/api/users/%d", first.UserID)
	financialHTTPRequest(t, server, "POST", userPath+"/balance/topups", `{"amount":500,"method":"card"}`, map[string]string{"Idempotency-Key": "a08-http-wallet"}, 201, nil)
	var tariff tariffResponse
	financialHTTPRequest(t, server, "POST", "/api/tariffs", fmt.Sprintf(`{"zone_id":%d,"name":"Hour","duration_minutes":60,"price":300}`, zone.ZoneID), nil, 201, &tariff)
	var discount discountResponse
	financialHTTPRequest(t, server, "POST", "/api/discounts", fmt.Sprintf(`{"name":"A08 discount","code":"A08VIP","discount_type":"percent","value":20,"valid_from":%q}`, time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)), nil, 201, &discount)

	// A booking that has already begun is seeded directly so this real HTTP
	// lifecycle does not depend on sleeps or changes to the production clock.
	var reservationID int64
	if err := c.DB.QueryRow(t.Context(), `INSERT INTO reservations(user_id,place_id,starts_at,ends_at,status) VALUES($1,$2,clock_timestamp()-INTERVAL '1 minute',clock_timestamp()+INTERVAL '2 hours','confirmed') RETURNING reservation_id`, first.UserID, place.PlaceID).Scan(&reservationID); err != nil {
		t.Fatal(err)
	}
	var created struct {
		SessionID int64 `json:"session_id"`
	}
	startBody := func(userID int64, method string, reserved bool) string {
		reservation := ""
		if reserved {
			reservation = fmt.Sprintf(`,"reservation_id":%d`, reservationID)
		}
		return fmt.Sprintf(`{"user_id":%d,"place_id":%d,"tariff_id":%d,"duration_minutes":60,"discount_code":"A08VIP","payment_method":%q%s}`, userID, place.PlaceID, tariff.TariffID, method, reservation)
	}
	financialHTTPRequest(t, server, "POST", "/api/sessions", startBody(other.UserID, "cash", true), nil, 409, nil)
	financialHTTPRequest(t, server, "POST", "/api/sessions", startBody(first.UserID, "balance", true), nil, 200, &created)
	sessionPath := fmt.Sprintf("/api/sessions/%d", created.SessionID)
	var active sessionResponse
	financialHTTPRequest(t, server, "GET", sessionPath, "", nil, 200, &active)
	if active.Status != "active" || active.ReservationID == nil || *active.ReservationID != reservationID || active.DiscountID == nil || *active.DiscountID != discount.DiscountID ||
		active.BasePrice != 300 || active.DiscountAmount != 60 || active.TotalPrice != 240 || active.EndedAt != nil || active.DurationMinutes != 60 {
		t.Fatalf("incorrect active session snapshot: %+v", active)
	}
	var booking reservationResponse
	bookingPath := fmt.Sprintf("/api/reservations/%d", reservationID)
	financialHTTPRequest(t, server, "GET", bookingPath, "", nil, 200, &booking)
	if booking.Status != "confirmed" {
		t.Fatalf("booking completed before its session: %+v", booking)
	}
	financialHTTPRequest(t, server, "POST", bookingPath+"/cancel", "", nil, 409, nil)
	financialHTTPRequest(t, server, "POST", "/api/sessions", startBody(first.UserID, "balance", true), nil, 409, nil)
	financialHTTPRequest(t, server, "POST", "/api/sessions", startBody(other.UserID, "cash", false), nil, 409, nil)
	financialHTTPRequest(t, server, "PATCH", fmt.Sprintf("/api/tariffs/%d", tariff.TariffID), `{"price":500}`, nil, 200, nil)
	financialHTTPRequest(t, server, "PATCH", fmt.Sprintf("/api/discounts/%d", discount.DiscountID), `{"value":90}`, nil, 200, nil)
	var sessions []sessionResponse
	financialHTTPRequest(t, server, "GET", fmt.Sprintf("/api/sessions?user_id=%d&place_id=%d&tariff_id=%d&reservation_id=%d&status=active&limit=1&offset=0", first.UserID, place.PlaceID, tariff.TariffID, reservationID), "", nil, 200, &sessions)
	if len(sessions) != 1 || sessions[0].SessionID != active.SessionID || sessions[0].BasePrice != 300 || sessions[0].DiscountAmount != 60 || sessions[0].TotalPrice != 240 {
		t.Fatalf("stored prices were recalculated after catalog edits: %+v", sessions)
	}
	financialHTTPRequest(t, server, "GET", "/api/sessions?offset=1", "", nil, 200, &sessions)
	if sessions == nil || len(sessions) != 0 {
		t.Fatal("session pagination must return [] when no rows remain")
	}
	financialHTTPRequest(t, server, "POST", sessionPath+"/complete", `{}`, nil, 200, nil)
	var completed, repeated sessionResponse
	financialHTTPRequest(t, server, "GET", sessionPath, "", nil, 200, &completed)
	if completed.Status != "completed" || completed.EndedAt == nil || completed.EndedAt.Before(completed.StartedAt) || completed.TotalPrice != 240 || completed.BasePrice != 300 || completed.DiscountAmount != 60 {
		t.Fatalf("completion damaged session history: %+v", completed)
	}
	financialHTTPRequest(t, server, "GET", bookingPath, "", nil, 200, &booking)
	if booking.Status != "completed" {
		t.Fatalf("session completion did not complete its booking: %+v", booking)
	}
	financialSnapshot := func() string {
		t.Helper()
		var snapshot string
		if err := c.DB.QueryRow(t.Context(), `SELECT jsonb_build_object(
			'payments',(SELECT jsonb_agg(to_jsonb(p) ORDER BY payment_id) FROM payments p),
			'ledger',(SELECT jsonb_agg(to_jsonb(b) ORDER BY transaction_id) FROM balance_transactions b),
			'audit',(SELECT jsonb_agg(to_jsonb(a) ORDER BY audit_id) FROM audit_log a),
			'balance',(SELECT balance FROM users WHERE user_id=$1))::text`, first.UserID).Scan(&snapshot); err != nil {
			t.Fatal(err)
		}
		return snapshot
	}
	before := financialSnapshot()
	financialHTTPRequest(t, server, "POST", sessionPath+"/complete", "", nil, 200, nil)
	financialHTTPRequest(t, server, "GET", sessionPath, "", nil, 200, &repeated)
	if !completed.EndedAt.Equal(*repeated.EndedAt) || !completed.UpdatedAt.Equal(*repeated.UpdatedAt) || before != financialSnapshot() {
		t.Fatal("repeated completion changed timestamps, payments, balance, ledger or audit history")
	}
	var balance float64
	var sessionPayments, sessionDebits int
	if err := c.DB.QueryRow(t.Context(), `SELECT balance,(SELECT COUNT(*) FROM payments WHERE session_id=$2),(SELECT COUNT(*) FROM balance_transactions b JOIN payments p USING(payment_id) WHERE p.session_id=$2 AND b.transaction_type='session_payment') FROM users WHERE user_id=$1`, first.UserID, created.SessionID).Scan(&balance, &sessionPayments, &sessionDebits); err != nil || balance != 260 || sessionPayments != 1 || sessionDebits != 1 {
		t.Fatalf("session was charged incorrectly: balance=%v payments=%d debits=%d err=%v", balance, sessionPayments, sessionDebits, err)
	}
	stamp := time.Now().UTC().Add(time.Second)
	query := url.Values{"starts_at": {stamp.Format(time.RFC3339Nano)}, "ends_at": {stamp.Add(30 * time.Minute).Format(time.RFC3339Nano)}}
	var available availabilityResponse
	financialHTTPRequest(t, server, "GET", "/api/places/available?"+query.Encode(), "", nil, 200, &available)
	if len(available.Places) != 1 || available.Places[0].PlaceID != place.PlaceID {
		t.Fatalf("completed session/booking did not release computer: %+v", available)
	}
	// Cash and card starts use the same existing financial path after the
	// booking is finished. Neither creates a wallet debit.
	for _, method := range []string{"cash", "card"} {
		financialHTTPRequest(t, server, "POST", "/api/sessions", startBody(first.UserID, method, false), nil, 200, &created)
		financialHTTPRequest(t, server, "GET", fmt.Sprintf("/api/sessions/%d", created.SessionID), "", nil, 200, &active)
		if active.BasePrice != 500 || active.DiscountAmount != 450 || active.TotalPrice != 50 || active.ReservationID != nil {
			t.Fatalf("walk-in session must use current catalog snapshot: %+v", active)
		}
		financialHTTPRequest(t, server, "POST", fmt.Sprintf("/api/sessions/%d/complete", created.SessionID), "", nil, 200, nil)
	}
	if err := c.DB.QueryRow(t.Context(), `SELECT balance FROM users WHERE user_id=$1`, first.UserID).Scan(&balance); err != nil || balance != 260 {
		t.Fatalf("cash/card sessions changed wallet: %v %v", balance, err)
	}
	financialHTTPRequest(t, server, "GET", "/api/sessions/999999", "", nil, 404, nil)
	financialHTTPRequest(t, server, "POST", "/api/sessions/999999/complete", "", nil, 404, nil)
}

func TestSessionHTTPConcurrentStartsKeepOneSessionAndOnePayment(t *testing.T) {
	c, server := financialHTTPFixture(t)
	var zone zoneResponse
	financialHTTPRequest(t, server, "POST", "/api/zones", `{"name":"A08 race"}`, nil, 201, &zone)
	var place placeResponse
	financialHTTPRequest(t, server, "POST", "/api/places", fmt.Sprintf(`{"zone_id":%d,"place_number":1}`, zone.ZoneID), nil, 201, &place)
	financialHTTPRequest(t, server, "POST", "/api/devices", fmt.Sprintf(`{"place_id":%d,"cpu":"CPU","gpu":"GPU","ram_gb":16}`, place.PlaceID), nil, 201, nil)
	var tariff tariffResponse
	financialHTTPRequest(t, server, "POST", "/api/tariffs", fmt.Sprintf(`{"zone_id":%d,"name":"Hour","duration_minutes":60,"price":100}`, zone.ZoneID), nil, 201, &tariff)
	users := make([]int64, 2)
	for i := range users {
		var user struct {
			UserID int64 `json:"user_id"`
		}
		financialHTTPRequest(t, server, "POST", "/api/users", fmt.Sprintf(`{"username":"a08-race-%d","email":"race-%d-a08@example.test","password":"test-password"}`, i, i), nil, 201, &user)
		users[i] = user.UserID
	}
	type response struct {
		status int
		body   string
		err    error
	}
	ready := make(chan struct{})
	results := make(chan response, len(users))
	for _, userID := range users {
		go func() {
			<-ready
			body := fmt.Sprintf(`{"user_id":%d,"place_id":%d,"tariff_id":%d,"duration_minutes":60,"payment_method":"cash"}`, userID, place.PlaceID, tariff.TariffID)
			result, err := server.Client().Post(server.URL+"/api/sessions", "application/json", strings.NewReader(body))
			if err != nil {
				results <- response{err: err}
				return
			}
			defer result.Body.Close()
			payload, err := io.ReadAll(result.Body)
			results <- response{status: result.StatusCode, body: string(payload), err: err}
		}()
	}
	close(ready)
	statuses := map[int]int{}
	for range users {
		result := <-results
		if result.err != nil {
			t.Fatal(result.err)
		}
		if result.status != http.StatusOK && result.status != http.StatusConflict {
			t.Fatalf("concurrent start: %d %s", result.status, result.body)
		}
		statuses[result.status]++
	}
	if statuses[200] != 1 || statuses[409] != 1 {
		t.Fatalf("concurrent starts need one winner: %+v", statuses)
	}
	var sessions, payments, audits int
	if err := c.DB.QueryRow(t.Context(), `SELECT (SELECT COUNT(*) FROM sessions),(SELECT COUNT(*) FROM payments WHERE purpose='session'),(SELECT COUNT(*) FROM audit_log WHERE entity_name='sessions' AND operation='INSERT')`).Scan(&sessions, &payments, &audits); err != nil || sessions != 1 || payments != 1 || audits != 1 {
		t.Fatalf("race left partial/duplicate history: sessions=%d payments=%d audits=%d err=%v", sessions, payments, audits, err)
	}
}

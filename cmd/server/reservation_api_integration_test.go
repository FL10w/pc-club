//go:build integration

package main

import (
	"fmt"
	"net/url"
	"testing"
	"time"
)

func TestReservationHTTPBookingLifecycleAuditAndAvailability(t *testing.T) {
	c, server := financialHTTPFixture(t)
	var zone zoneResponse
	financialHTTPRequest(t, server, "POST", "/api/zones", `{"name":"A07 booking zone"}`, nil, 201, &zone)
	places := make([]placeResponse, 2)
	for i := range places {
		financialHTTPRequest(t, server, "POST", "/api/places", fmt.Sprintf(`{"zone_id":%d,"place_number":%d}`, zone.ZoneID, i+1), nil, 201, &places[i])
		financialHTTPRequest(t, server, "POST", "/api/devices", fmt.Sprintf(`{"place_id":%d,"cpu":"CPU","gpu":"GPU","ram_gb":16}`, places[i].PlaceID), nil, 201, nil)
	}
	var firstUser, secondUser struct {
		UserID int64 `json:"user_id"`
	}
	financialHTTPRequest(t, server, "POST", "/api/users", `{"username":"a07-first","email":"first-a07@example.test","password":"test-password"}`, nil, 201, &firstUser)
	financialHTTPRequest(t, server, "POST", "/api/users", `{"username":"a07-second","email":"second-a07@example.test","password":"test-password"}`, nil, 201, &secondUser)
	start := time.Now().UTC().Truncate(time.Microsecond).Add(2 * time.Hour)
	end := start.Add(time.Hour)
	query := url.Values{"starts_at": {start.Format(time.RFC3339Nano)}, "ends_at": {end.Format(time.RFC3339Nano)}}
	searchPath := "/api/places/available?" + query.Encode()
	var available availabilityResponse
	financialHTTPRequest(t, server, "GET", searchPath, "", nil, 200, &available)
	if len(available.Places) != 2 {
		t.Fatalf("unexpected initial availability: %+v", available)
	}
	var empty []reservationResponse
	financialHTTPRequest(t, server, "GET", "/api/reservations", "", nil, 200, &empty)
	if empty == nil || len(empty) != 0 {
		t.Fatal("empty reservation list must be []")
	}
	body := func(userID, placeID int64) string {
		return fmt.Sprintf(`{"user_id":%d,"place_id":%d,"starts_at":%q,"ends_at":%q,"note":"Initial note"}`, userID, placeID, start.Format(time.RFC3339Nano), end.Format(time.RFC3339Nano))
	}
	var booking, confirmed, cancelled reservationResponse
	financialHTTPRequest(t, server, "POST", "/api/reservations", body(firstUser.UserID, places[0].PlaceID), nil, 201, &booking)
	if booking.ReservationID <= 0 || booking.Status != "pending" || booking.Note == nil || booking.CreatedAt.IsZero() || booking.UpdatedAt == nil {
		t.Fatalf("incorrect created booking: %+v", booking)
	}
	path := fmt.Sprintf("/api/reservations/%d", booking.ReservationID)
	financialHTTPRequest(t, server, "POST", "/api/reservations", body(secondUser.UserID, places[0].PlaceID), nil, 409, nil)
	financialHTTPRequest(t, server, "PATCH", path, `{"status":"no_show"}`, nil, 409, nil)
	var filtered []reservationResponse
	financialHTTPRequest(t, server, "GET", fmt.Sprintf("/api/reservations?user_id=%d&place_id=%d&status=pending&limit=1&offset=0", firstUser.UserID, places[0].PlaceID), "", nil, 200, &filtered)
	if len(filtered) != 1 || filtered[0].ReservationID != booking.ReservationID {
		t.Fatalf("incorrect filtered list: %+v", filtered)
	}
	financialHTTPRequest(t, server, "POST", path+"/confirm", `{}`, nil, 200, &confirmed)
	if confirmed.Status != "confirmed" {
		t.Fatalf("confirmation failed: %+v", confirmed)
	}
	var repeated reservationResponse
	financialHTTPRequest(t, server, "POST", path+"/confirm", "", nil, 200, &repeated)
	if !confirmed.UpdatedAt.Equal(*repeated.UpdatedAt) {
		t.Fatal("repeated confirm changed timestamps")
	}
	financialHTTPRequest(t, server, "PATCH", path, `{"note":null}`, nil, 200, &booking)
	if booking.Note != nil {
		t.Fatal("note was not cleared to NULL")
	}
	financialHTTPRequest(t, server, "PATCH", path, `{"note":null}`, nil, 200, nil)
	financialHTTPRequest(t, server, "PATCH", path, fmt.Sprintf(`{"place_id":%d}`, places[1].PlaceID), nil, 200, &booking)
	if booking.PlaceID != places[1].PlaceID {
		t.Fatal("booking did not move")
	}
	var other reservationResponse
	financialHTTPRequest(t, server, "POST", "/api/reservations", body(secondUser.UserID, places[0].PlaceID), nil, 201, &other)
	financialHTTPRequest(t, server, "PATCH", path, fmt.Sprintf(`{"place_id":%d,"note":"Must roll back"}`, places[0].PlaceID), nil, 409, nil)
	financialHTTPRequest(t, server, "GET", path, "", nil, 200, &booking)
	if booking.PlaceID != places[1].PlaceID || booking.Note != nil || booking.Status != "confirmed" {
		t.Fatalf("conflicting move did not roll back: %+v", booking)
	}
	financialHTTPRequest(t, server, "GET", searchPath, "", nil, 200, &available)
	if available.Places == nil || len(available.Places) != 0 {
		t.Fatalf("reserved places were returned: %+v", available)
	}
	financialHTTPRequest(t, server, "POST", path+"/cancel", "", nil, 200, &cancelled)
	if cancelled.Status != "cancelled" {
		t.Fatal("cancellation did not change status")
	}
	financialHTTPRequest(t, server, "POST", path+"/cancel", `{}`, nil, 200, &repeated)
	if !cancelled.UpdatedAt.Equal(*repeated.UpdatedAt) {
		t.Fatal("repeated cancel changed timestamps")
	}
	financialHTTPRequest(t, server, "PATCH", path, `{"note":"Forbidden"}`, nil, 409, nil)
	financialHTTPRequest(t, server, "POST", path+"/confirm", "", nil, 409, nil)
	financialHTTPRequest(t, server, "DELETE", path, "", nil, 405, nil)
	financialHTTPRequest(t, server, "GET", path, "", nil, 200, &booking)
	if booking.Status != "cancelled" {
		t.Fatal("cancellation deleted or resurrected history")
	}
	financialHTTPRequest(t, server, "GET", searchPath, "", nil, 200, &available)
	if len(available.Places) != 1 || available.Places[0].PlaceID != places[1].PlaceID {
		t.Fatalf("cancellation did not release place: %+v", available)
	}
	financialHTTPRequest(t, server, "POST", fmt.Sprintf("/api/reservations/%d/cancel", other.ReservationID), "", nil, 200, nil)
	financialHTTPRequest(t, server, "GET", searchPath, "", nil, 200, &available)
	if len(available.Places) != 2 {
		t.Fatal("both places should be free after cancellation")
	}
	var events, actors int
	if err := c.DB.QueryRow(t.Context(), `SELECT COUNT(*),COUNT(actor_user_id) FROM audit_log WHERE entity_name='reservations' AND entity_id=$1`, booking.ReservationID).Scan(&events, &actors); err != nil || events != 5 || actors != 0 {
		t.Fatalf("audit duplicates or invented actor: events=%d actors=%d err=%v", events, actors, err)
	}
	var transition bool
	if err := c.DB.QueryRow(t.Context(), `SELECT EXISTS(SELECT 1 FROM audit_log WHERE entity_name='reservations' AND entity_id=$1 AND old_data->>'status'='pending' AND new_data->>'status'='confirmed')`, booking.ReservationID).Scan(&transition); err != nil || !transition {
		t.Fatalf("missing confirmation before/after audit: %v %v", transition, err)
	}
}

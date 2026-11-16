//go:build integration

package main

import (
	"fmt"
	"net/url"
	"strconv"
	"testing"
	"time"
)

func TestAvailabilityHTTPReflectsBookingsSessionsAndReadOnlyState(t *testing.T) {
	c, server := financialHTTPFixture(t)
	var zone, inactiveZone zoneResponse
	financialHTTPRequest(t, server, "POST", "/api/zones", `{"name":"A06 Active"}`, nil, 201, &zone)
	financialHTTPRequest(t, server, "POST", "/api/zones", `{"name":"A06 Inactive","is_active":false}`, nil, 201, &inactiveZone)
	places := make([]placeResponse, 4)
	for i := range places {
		zoneID := zone.ZoneID
		if i == 3 {
			zoneID = inactiveZone.ZoneID
		}
		financialHTTPRequest(t, server, "POST", "/api/places", fmt.Sprintf(`{"zone_id":%d,"place_number":%d}`, zoneID, i+1), nil, 201, &places[i])
		status := "working"
		if i == 2 {
			status = "maintenance"
		}
		financialHTTPRequest(t, server, "POST", "/api/devices", fmt.Sprintf(`{"place_id":%d,"cpu":"CPU","gpu":"GPU","ram_gb":32,"status":%q}`, places[i].PlaceID, status), nil, 201, nil)
	}
	searchPath := func(start, end time.Time, zoneID *int64) string {
		values := url.Values{"starts_at": {start.Format(time.RFC3339Nano)}, "ends_at": {end.Format(time.RFC3339Nano)}, "limit": {"50"}, "offset": {"0"}}
		if zoneID != nil {
			values.Set("zone_id", strconv.FormatInt(*zoneID, 10))
		}
		return "/api/places/available?" + values.Encode()
	}
	start := time.Now().UTC().Truncate(time.Microsecond).Add(2 * time.Hour)
	end := start.Add(time.Hour)
	var found availabilityResponse
	financialHTTPRequest(t, server, "GET", searchPath(start, end, nil), "", nil, 200, &found)
	if len(found.Places) != 2 || found.Places[0].PlaceID != places[0].PlaceID || found.Places[1].PlaceID != places[1].PlaceID ||
		!found.StartsAt.Equal(start) || !found.EndsAt.Equal(end) || found.Places[0].ZoneName != zone.Name || found.Places[0].DeviceID <= 0 || found.Places[0].RamGB != 32 {
		t.Fatalf("incorrect available projection: %+v", found)
	}
	financialHTTPRequest(t, server, "GET", searchPath(start, end, &inactiveZone.ZoneID), "", nil, 200, &found)
	if found.Places == nil || len(found.Places) != 0 {
		t.Fatalf("inactive zone list: %+v", found)
	}
	missing := int64(9223372036854775807)
	financialHTTPRequest(t, server, "GET", searchPath(start, end, &missing), "", nil, 404, nil)
	// Static search routing must not turn PATCH/DELETE into an invalid place ID.
	for _, method := range []string{"POST", "PATCH", "DELETE", "PUT", "OPTIONS", "BREW"} {
		financialHTTPRequest(t, server, method, searchPath(start, end, nil), "", nil, 405, nil)
	}
	financialHTTPRequest(t, server, "GET", fmt.Sprintf("/api/places/%d", places[0].PlaceID), "", nil, 200, nil)
	var user struct {
		UserID int64 `json:"user_id"`
	}
	financialHTTPRequest(t, server, "POST", "/api/users", `{"username":"a06-client","email":"a06@example.test","password":"test-password"}`, nil, 201, &user)
	var reservationID int64
	if err := c.DB.QueryRow(t.Context(), `INSERT INTO reservations(user_id,place_id,starts_at,ends_at,status) VALUES ($1,$2,$3,$4,'pending') RETURNING reservation_id`, user.UserID, places[1].PlaceID, start, end).Scan(&reservationID); err != nil {
		t.Fatal(err)
	}
	financialHTTPRequest(t, server, "GET", searchPath(start, end, &zone.ZoneID), "", nil, 200, &found)
	if len(found.Places) != 1 || found.Places[0].PlaceID != places[0].PlaceID {
		t.Fatalf("pending booking was not excluded: %+v", found)
	}
	var tariff tariffResponse
	financialHTTPRequest(t, server, "POST", "/api/tariffs", fmt.Sprintf(`{"zone_id":%d,"name":"Hour","duration_minutes":60,"price":75}`, zone.ZoneID), nil, 201, &tariff)
	session, err := c.SessionUseCase.StartSession(t.Context(), c.DB, user.UserID, places[0].PlaceID, tariff.TariffID, 60, "", "cash")
	if err != nil {
		t.Fatal(err)
	}
	// A normal active session does not block a later interval after planned_end_at.
	financialHTTPRequest(t, server, "GET", searchPath(start, end, nil), "", nil, 200, &found)
	if len(found.Places) != 1 || found.Places[0].PlaceID != places[0].PlaceID {
		t.Fatalf("later interval wrongly blocked: %+v", found)
	}
	soon := time.Now().UTC().Add(10 * time.Minute)
	financialHTTPRequest(t, server, "GET", searchPath(soon, soon.Add(20*time.Minute), nil), "", nil, 200, &found)
	if len(found.Places) != 1 || found.Places[0].PlaceID != places[1].PlaceID {
		t.Fatalf("active session intersection: %+v", found)
	}
	if err := c.SessionUseCase.CompleteSession(t.Context(), c.DB, session.SessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.DB.Exec(t.Context(), "UPDATE reservations SET status='cancelled' WHERE reservation_id=$1", reservationID); err != nil {
		t.Fatal(err)
	}
	snapshot := func() string {
		t.Helper()
		var value string
		err := c.DB.QueryRow(t.Context(), `SELECT jsonb_build_object(
		 'places',(SELECT jsonb_agg(to_jsonb(p) ORDER BY p.place_id) FROM places p),
		 'devices',(SELECT jsonb_agg(to_jsonb(d) ORDER BY d.device_id) FROM devices d),
		 'reservations',(SELECT jsonb_agg(to_jsonb(r) ORDER BY r.reservation_id) FROM reservations r),
		 'sessions',(SELECT jsonb_agg(to_jsonb(s) ORDER BY s.session_id) FROM sessions s),
		 'payments',(SELECT jsonb_agg(to_jsonb(p) ORDER BY p.payment_id) FROM payments p),
		 'audit',(SELECT jsonb_agg(to_jsonb(a) ORDER BY a.audit_id) FROM audit_log a)
		)::text`).Scan(&value)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	before := snapshot()
	for range 2 {
		financialHTTPRequest(t, server, "GET", searchPath(start, end, nil), "", nil, 200, &found)
		if len(found.Places) != 2 {
			t.Fatalf("completion/cancellation not reflected: %+v", found)
		}
	}
	if before != snapshot() {
		t.Fatal("availability search changed stored state or reserved a place")
	}
}

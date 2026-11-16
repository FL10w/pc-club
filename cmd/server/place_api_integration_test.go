//go:build integration

package main

import (
	"fmt"
	"testing"
)

func TestPlaceHTTPCRUDAndSessionCompatibilityWithPostgreSQL(t *testing.T) {
	c, server := financialHTTPFixture(t)
	var empty []placeResponse
	financialHTTPRequest(t, server, "GET", "/api/places", "", nil, 200, &empty)
	if empty == nil || len(empty) != 0 {
		t.Fatalf("empty place list: %#v", empty)
	}
	var zone, other zoneResponse
	financialHTTPRequest(t, server, "POST", "/api/zones", `{"name":"A03 General"}`, nil, 201, &zone)
	financialHTTPRequest(t, server, "POST", "/api/zones", `{"name":"A03 VIP"}`, nil, 201, &other)
	var first, second, third placeResponse
	// No equipment is required to create a physical place.
	financialHTTPRequest(t, server, "POST", "/api/places", fmt.Sprintf(`{"zone_id":%d,"place_number":5}`, zone.ZoneID), nil, 201, &first)
	financialHTTPRequest(t, server, "POST", "/api/places", fmt.Sprintf(`{"zone_id":%d,"place_number":6,"status":"maintenance"}`, zone.ZoneID), nil, 201, &second)
	financialHTTPRequest(t, server, "POST", "/api/places", fmt.Sprintf(`{"zone_id":%d,"place_number":5,"status":"retired"}`, other.ZoneID), nil, 201, &third)
	if first.PlaceID <= 0 || first.Status != "active" || first.CreatedAt.IsZero() || first.UpdatedAt == nil || second.Status != "maintenance" || third.Status != "retired" {
		t.Fatalf("incorrect stored places: %+v %+v %+v", first, second, third)
	}
	firstPath, thirdPath := fmt.Sprintf("/api/places/%d", first.PlaceID), fmt.Sprintf("/api/places/%d", third.PlaceID)
	financialHTTPRequest(t, server, "POST", "/api/places", fmt.Sprintf(`{"zone_id":%d,"place_number":5}`, zone.ZoneID), nil, 409, nil)
	financialHTTPRequest(t, server, "POST", "/api/places", `{"zone_id":9223372036854775807,"place_number":1}`, nil, 404, nil)
	var page []placeResponse
	financialHTTPRequest(t, server, "GET", fmt.Sprintf("/api/places?zone_id=%d&status=active&limit=1&offset=0", zone.ZoneID), "", nil, 200, &page)
	if len(page) != 1 || page[0].PlaceID != first.PlaceID {
		t.Fatalf("wrong filtered page: %+v", page)
	}
	financialHTTPRequest(t, server, "GET", "/api/places?limit=1&offset=1", "", nil, 200, &page)
	if len(page) != 1 || page[0].PlaceID != second.PlaceID {
		t.Fatalf("wrong unfiltered page: %+v", page)
	}

	var updated placeResponse
	financialHTTPRequest(t, server, "PATCH", firstPath, `{"place_number":6,"status":"retired"}`, nil, 409, nil)
	financialHTTPRequest(t, server, "GET", firstPath, "", nil, 200, &updated)
	if updated.PlaceNumber != 5 || updated.Status != "active" {
		t.Fatalf("conflicting PATCH was not fully rolled back: %+v", updated)
	}
	financialHTTPRequest(t, server, "PATCH", firstPath, `{"place_number":7}`, nil, 200, &updated)
	financialHTTPRequest(t, server, "PATCH", firstPath, fmt.Sprintf(`{"zone_id":%d}`, other.ZoneID), nil, 200, &updated)
	if updated.ZoneID != other.ZoneID || updated.PlaceNumber != 7 || updated.Status != "active" {
		t.Fatalf("moving a place without history lost fields: %+v", updated)
	}
	financialHTTPRequest(t, server, "DELETE", firstPath, "", nil, 204, nil)
	financialHTTPRequest(t, server, "GET", firstPath, "", nil, 404, nil)

	// Set up existing equipment and a tariff directly as test data; A03 adds
	// neither an equipment API nor any new session/payment implementation.
	if _, err := c.DB.Exec(t.Context(), "INSERT INTO devices(place_id,cpu,gpu,ram_gb) VALUES ($1,'test','test',16)", third.PlaceID); err != nil {
		t.Fatal(err)
	}
	financialHTTPRequest(t, server, "DELETE", thirdPath, "", nil, 409, nil)
	financialHTTPRequest(t, server, "PATCH", thirdPath, `{"status":"active"}`, nil, 200, &updated)
	var tariffID int64
	if err := c.DB.QueryRow(t.Context(), "INSERT INTO tariffs(zone_id,name,duration_minutes,price) VALUES ($1,'hour',60,75) RETURNING tariff_id", other.ZoneID).Scan(&tariffID); err != nil {
		t.Fatal(err)
	}
	var user struct {
		UserID int64 `json:"user_id"`
	}
	financialHTTPRequest(t, server, "POST", "/api/users", `{"username":"a03-client","email":"a03@example.test","password":"test-password"}`, nil, 201, &user)
	session, err := c.SessionUseCase.StartSession(t.Context(), c.DB, user.UserID, third.PlaceID, tariffID, 60, "", "cash")
	if err != nil {
		t.Fatal(err)
	}
	financialHTTPRequest(t, server, "PATCH", thirdPath, `{"status":"maintenance"}`, nil, 409, nil)
	financialHTTPRequest(t, server, "PATCH", thirdPath, fmt.Sprintf(`{"zone_id":%d}`, zone.ZoneID), nil, 409, nil)
	if err := c.SessionUseCase.CompleteSession(t.Context(), c.DB, session.SessionID); err != nil {
		t.Fatal(err)
	}
	financialHTTPRequest(t, server, "PATCH", thirdPath, `{"status":"retired"}`, nil, 200, &updated)
	financialHTTPRequest(t, server, "PATCH", thirdPath, fmt.Sprintf(`{"zone_id":%d}`, zone.ZoneID), nil, 409, nil)
	financialHTTPRequest(t, server, "DELETE", thirdPath, "", nil, 409, nil)
}

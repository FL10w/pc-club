//go:build integration

package api_test

import (
	"fmt"
	"testing"

	"myproject/internal/api/club"
	"myproject/internal/api/sales"
)

func TestPlaceHTTPCRUDAndSessionCompatibilityWithPostgreSQL(t *testing.T) {
	c, server := setupAPI(t)
	var empty []club.PlaceResponse
	requestJSON(t, server, "GET", "/api/places", "", nil, 200, &empty)
	if empty == nil || len(empty) != 0 {
		t.Fatalf("empty place list: %#v", empty)
	}
	var zone, other club.ZoneResponse
	requestJSON(t, server, "POST", "/api/zones", `{"name":"A03 General"}`, nil, 201, &zone)
	requestJSON(t, server, "POST", "/api/zones", `{"name":"A03 VIP"}`, nil, 201, &other)
	var first, second, third club.PlaceResponse
	// No equipment is required to create a physical place.
	requestJSON(t, server, "POST", "/api/places", fmt.Sprintf(`{"zone_id":%d,"place_number":5}`, zone.ZoneID), nil, 201, &first)
	requestJSON(t, server, "POST", "/api/places", fmt.Sprintf(`{"zone_id":%d,"place_number":6,"status":"maintenance"}`, zone.ZoneID), nil, 201, &second)
	requestJSON(t, server, "POST", "/api/places", fmt.Sprintf(`{"zone_id":%d,"place_number":5,"status":"retired"}`, other.ZoneID), nil, 201, &third)
	if first.PlaceID <= 0 || first.Status != "active" || first.CreatedAt.IsZero() || first.UpdatedAt == nil || second.Status != "maintenance" || third.Status != "retired" {
		t.Fatalf("incorrect stored places: %+v %+v %+v", first, second, third)
	}
	firstPath, thirdPath := fmt.Sprintf("/api/places/%d", first.PlaceID), fmt.Sprintf("/api/places/%d", third.PlaceID)
	requestJSON(t, server, "POST", "/api/places", fmt.Sprintf(`{"zone_id":%d,"place_number":5}`, zone.ZoneID), nil, 409, nil)
	requestJSON(t, server, "POST", "/api/places", `{"zone_id":9223372036854775807,"place_number":1}`, nil, 404, nil)
	var page []club.PlaceResponse
	requestJSON(t, server, "GET", fmt.Sprintf("/api/places?zone_id=%d&status=active&limit=1&offset=0", zone.ZoneID), "", nil, 200, &page)
	if len(page) != 1 || page[0].PlaceID != first.PlaceID {
		t.Fatalf("wrong filtered page: %+v", page)
	}
	requestJSON(t, server, "GET", "/api/places?limit=1&offset=1", "", nil, 200, &page)
	if len(page) != 1 || page[0].PlaceID != second.PlaceID {
		t.Fatalf("wrong unfiltered page: %+v", page)
	}

	var updated club.PlaceResponse
	requestJSON(t, server, "PATCH", firstPath, `{"place_number":6,"status":"retired"}`, nil, 409, nil)
	requestJSON(t, server, "GET", firstPath, "", nil, 200, &updated)
	if updated.PlaceNumber != 5 || updated.Status != "active" {
		t.Fatalf("conflicting PATCH was not fully rolled back: %+v", updated)
	}
	requestJSON(t, server, "PATCH", firstPath, `{"place_number":7}`, nil, 200, &updated)
	requestJSON(t, server, "PATCH", firstPath, fmt.Sprintf(`{"zone_id":%d}`, other.ZoneID), nil, 200, &updated)
	if updated.ZoneID != other.ZoneID || updated.PlaceNumber != 7 || updated.Status != "active" {
		t.Fatalf("moving a place without history lost fields: %+v", updated)
	}
	requestJSON(t, server, "DELETE", firstPath, "", nil, 204, nil)
	requestJSON(t, server, "GET", firstPath, "", nil, 404, nil)

	// Set up existing equipment and a tariff directly as test data; A03 adds
	// neither an equipment API nor any new session/payment implementation.
	if _, err := c.DB.Exec(t.Context(), "INSERT INTO devices(place_id,cpu,gpu,ram_gb) VALUES ($1,'test','test',16)", third.PlaceID); err != nil {
		t.Fatal(err)
	}
	requestJSON(t, server, "DELETE", thirdPath, "", nil, 409, nil)
	requestJSON(t, server, "PATCH", thirdPath, `{"status":"active"}`, nil, 200, &updated)
	var tariffID int64
	if err := c.DB.QueryRow(t.Context(), "INSERT INTO tariffs(zone_id,name,duration_minutes,price) VALUES ($1,'hour',60,75) RETURNING tariff_id", other.ZoneID).Scan(&tariffID); err != nil {
		t.Fatal(err)
	}
	var user sales.UserResponse
	requestJSON(t, server, "POST", "/api/users", `{"username":"a03-client","email":"a03@example.test","password":"test-password"}`, nil, 201, &user)
	session, err := c.Sessions.StartSession(t.Context(), c.DB, user.UserID, third.PlaceID, tariffID, 60, "", "cash")
	if err != nil {
		t.Fatal(err)
	}
	requestJSON(t, server, "PATCH", thirdPath, `{"status":"maintenance"}`, nil, 409, nil)
	requestJSON(t, server, "PATCH", thirdPath, fmt.Sprintf(`{"zone_id":%d}`, zone.ZoneID), nil, 409, nil)
	if err := c.Sessions.CompleteSession(t.Context(), c.DB, session.SessionID); err != nil {
		t.Fatal(err)
	}
	requestJSON(t, server, "PATCH", thirdPath, `{"status":"retired"}`, nil, 200, &updated)
	requestJSON(t, server, "PATCH", thirdPath, fmt.Sprintf(`{"zone_id":%d}`, zone.ZoneID), nil, 409, nil)
	requestJSON(t, server, "DELETE", thirdPath, "", nil, 409, nil)
}

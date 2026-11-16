//go:build integration

package main

import (
	"fmt"
	"testing"
)

func TestDeviceHTTPCRUDMovementAndSessionHistoryWithPostgreSQL(t *testing.T) {
	c, server := financialHTTPFixture(t)
	var empty []deviceResponse
	financialHTTPRequest(t, server, "GET", "/api/devices", "", nil, 200, &empty)
	if empty == nil || len(empty) != 0 {
		t.Fatalf("empty device list: %#v", empty)
	}
	var zone zoneResponse
	financialHTTPRequest(t, server, "POST", "/api/zones", `{"name":"A04 lab","is_active":false}`, nil, 201, &zone)
	var first, second, third placeResponse
	financialHTTPRequest(t, server, "POST", "/api/places", fmt.Sprintf(`{"zone_id":%d,"place_number":1,"status":"maintenance"}`, zone.ZoneID), nil, 201, &first)
	financialHTTPRequest(t, server, "POST", "/api/places", fmt.Sprintf(`{"zone_id":%d,"place_number":2,"status":"retired"}`, zone.ZoneID), nil, 201, &second)
	financialHTTPRequest(t, server, "POST", "/api/places", fmt.Sprintf(`{"zone_id":%d,"place_number":3}`, zone.ZoneID), nil, 201, &third)
	var device, other deviceResponse
	// Inventory registration is permitted in an inactive zone and place.
	financialHTTPRequest(t, server, "POST", "/api/devices", fmt.Sprintf(`{"place_id":%d,"inventory_code":"A04-PC","cpu":" Test CPU ","gpu":"Test GPU","ram_gb":32,"storage_gb":1000,"operating_system":"Test OS"}`, first.PlaceID), nil, 201, &device)
	if device.DeviceID <= 0 || device.Status != "working" || device.CPU != "Test CPU" || device.InventoryCode == nil || device.StorageGB == nil || device.OperatingSystem == nil || device.CreatedAt.IsZero() || device.UpdatedAt == nil {
		t.Fatalf("incorrect created device: %+v", device)
	}
	devicePath := fmt.Sprintf("/api/devices/%d", device.DeviceID)
	financialHTTPRequest(t, server, "POST", "/api/devices", fmt.Sprintf(`{"place_id":%d,"cpu":"CPU","gpu":"GPU","ram_gb":16}`, first.PlaceID), nil, 409, nil)
	financialHTTPRequest(t, server, "POST", "/api/devices", fmt.Sprintf(`{"place_id":%d,"inventory_code":"A04-PC","cpu":"CPU","gpu":"GPU","ram_gb":16}`, second.PlaceID), nil, 409, nil)
	financialHTTPRequest(t, server, "POST", "/api/devices", fmt.Sprintf(`{"place_id":%d,"inventory_code":"A04-OTHER","cpu":"CPU","gpu":"GPU","ram_gb":16}`, third.PlaceID), nil, 201, &other)
	var page []deviceResponse
	financialHTTPRequest(t, server, "GET", fmt.Sprintf("/api/devices?place_id=%d&status=working&limit=1&offset=0", first.PlaceID), "", nil, 200, &page)
	if len(page) != 1 || page[0].DeviceID != device.DeviceID {
		t.Fatalf("incorrect filtered page: %+v", page)
	}
	financialHTTPRequest(t, server, "GET", "/api/devices?limit=1&offset=1", "", nil, 200, &page)
	if len(page) != 1 || page[0].DeviceID != other.DeviceID {
		t.Fatalf("incorrect second page: %+v", page)
	}
	var updated deviceResponse
	financialHTTPRequest(t, server, "PATCH", devicePath, `{"gpu":"New GPU","ram_gb":64,"inventory_code":null,"storage_gb":null,"operating_system":null}`, nil, 200, &updated)
	if updated.GPU != "New GPU" || updated.RamGB != 64 || updated.CPU != device.CPU || updated.Status != "working" || updated.InventoryCode != nil || updated.StorageGB != nil || updated.OperatingSystem != nil {
		t.Fatalf("partial/NULL update lost fields: %+v", updated)
	}
	financialHTTPRequest(t, server, "PATCH", devicePath, fmt.Sprintf(`{"place_id":%d,"cpu":"Must roll back"}`, third.PlaceID), nil, 409, nil)
	financialHTTPRequest(t, server, "GET", devicePath, "", nil, 200, &updated)
	if updated.PlaceID != first.PlaceID || updated.CPU != device.CPU {
		t.Fatalf("failed movement changed device: %+v", updated)
	}
	financialHTTPRequest(t, server, "PATCH", devicePath, fmt.Sprintf(`{"place_id":%d}`, second.PlaceID), nil, 200, &updated)
	if updated.PlaceID != second.PlaceID || updated.DeviceID != device.DeviceID || updated.GPU != "New GPU" {
		t.Fatalf("movement lost identity or specifications: %+v", updated)
	}
	financialHTTPRequest(t, server, "GET", fmt.Sprintf("/api/devices?place_id=%d", first.PlaceID), "", nil, 200, &empty)
	if empty == nil || len(empty) != 0 {
		t.Fatalf("old place still has device: %+v", empty)
	}
	financialHTTPRequest(t, server, "DELETE", fmt.Sprintf("/api/devices/%d", other.DeviceID), "", nil, 204, nil)

	// Use existing zone/place/session functionality to prove that inventory
	// changes preserve the session and payment implementations.
	financialHTTPRequest(t, server, "PATCH", fmt.Sprintf("/api/zones/%d", zone.ZoneID), `{"is_active":true}`, nil, 200, nil)
	financialHTTPRequest(t, server, "PATCH", fmt.Sprintf("/api/places/%d", second.PlaceID), `{"status":"active"}`, nil, 200, nil)
	var user struct {
		UserID int64 `json:"user_id"`
	}
	financialHTTPRequest(t, server, "POST", "/api/users", `{"username":"a04-client","email":"a04@example.test","password":"test-password"}`, nil, 201, &user)
	var tariffID int64
	if err := c.DB.QueryRow(t.Context(), "INSERT INTO tariffs(zone_id,name,duration_minutes,price) VALUES ($1,'hour',60,75) RETURNING tariff_id", zone.ZoneID).Scan(&tariffID); err != nil {
		t.Fatal(err)
	}
	session, err := c.SessionUseCase.StartSession(t.Context(), c.DB, user.UserID, second.PlaceID, tariffID, 60, "", "cash")
	if err != nil {
		t.Fatal(err)
	}
	financialHTTPRequest(t, server, "PATCH", devicePath, `{"status":"maintenance"}`, nil, 409, nil)
	financialHTTPRequest(t, server, "PATCH", devicePath, fmt.Sprintf(`{"place_id":%d}`, third.PlaceID), nil, 409, nil)
	financialHTTPRequest(t, server, "DELETE", devicePath, "", nil, 409, nil)
	if err := c.SessionUseCase.CompleteSession(t.Context(), c.DB, session.SessionID); err != nil {
		t.Fatal(err)
	}
	financialHTTPRequest(t, server, "PATCH", devicePath, `{"status":"maintenance"}`, nil, 200, &updated)
	financialHTTPRequest(t, server, "PATCH", devicePath, `{"status":"working"}`, nil, 200, &updated)
	financialHTTPRequest(t, server, "DELETE", devicePath, "", nil, 204, nil)
	financialHTTPRequest(t, server, "GET", devicePath, "", nil, 404, nil)
	var sessions, payments, places int
	if err := c.DB.QueryRow(t.Context(), "SELECT (SELECT COUNT(*) FROM sessions),(SELECT COUNT(*) FROM payments),(SELECT COUNT(*) FROM places)").Scan(&sessions, &payments, &places); err != nil || sessions != 1 || payments != 1 || places != 3 {
		t.Fatalf("deleting equipment lost history: sessions=%d payments=%d places=%d err=%v", sessions, payments, places, err)
	}
}

//go:build integration

package main

import (
	"fmt"
	"testing"
)

// Reuse the existing isolated database fixture and the real DI/router. No
// schema or test rows are installed in the database supplied by the caller.
func TestZoneHTTPCRUDWithPostgreSQL(t *testing.T) {
	c, server := financialHTTPFixture(t)
	var empty []zoneResponse
	financialHTTPRequest(t, server, "GET", "/api/zones", "", nil, 200, &empty)
	if empty == nil || len(empty) != 0 {
		t.Fatalf("empty zone list: %#v", empty)
	}

	var first, second zoneResponse
	financialHTTPRequest(t, server, "POST", "/api/zones", `{"name":"  VIP-зал  ","description":"Исходное описание"}`, nil, 201, &first)
	financialHTTPRequest(t, server, "POST", "/api/zones", `{"name":"Общий зал","description":null,"is_active":false}`, nil, 201, &second)
	if first.ZoneID <= 0 || first.Name != "VIP-зал" || !first.IsActive || first.Description == nil ||
		first.CreatedAt.IsZero() || first.UpdatedAt == nil || second.Description != nil || second.IsActive {
		t.Fatalf("incorrect created zones: first=%+v second=%+v", first, second)
	}
	firstPath := fmt.Sprintf("/api/zones/%d", first.ZoneID)
	secondPath := fmt.Sprintf("/api/zones/%d", second.ZoneID)
	financialHTTPRequest(t, server, "POST", "/api/zones", `{"name":"VIP-зал"}`, nil, 409, nil)
	var page []zoneResponse
	financialHTTPRequest(t, server, "GET", "/api/zones?limit=1&offset=1", "", nil, 200, &page)
	if len(page) != 1 || page[0].ZoneID != second.ZoneID {
		t.Fatalf("wrong zone page: %+v", page)
	}

	var updated zoneResponse
	financialHTTPRequest(t, server, "PATCH", firstPath, `{"name":"Новый VIP-зал"}`, nil, 200, &updated)
	if updated.Name != "Новый VIP-зал" || updated.Description == nil || *updated.Description != *first.Description || !updated.IsActive {
		t.Fatalf("partial name update lost fields: %+v", updated)
	}
	financialHTTPRequest(t, server, "PATCH", firstPath, `{"description":null,"is_active":false}`, nil, 200, &updated)
	financialHTTPRequest(t, server, "GET", firstPath, "", nil, 200, &updated)
	if updated.Description != nil || updated.IsActive || updated.Name != "Новый VIP-зал" {
		t.Fatalf("NULL/false update was not persisted: %+v", updated)
	}
	financialHTTPRequest(t, server, "PATCH", firstPath, `{}`, nil, 400, nil)
	financialHTTPRequest(t, server, "PATCH", secondPath, `{"name":"Новый VIP-зал","is_active":true}`, nil, 409, nil)
	financialHTTPRequest(t, server, "GET", secondPath, "", nil, 200, &updated)
	if updated.Name != second.Name || updated.IsActive {
		t.Fatalf("conflicting update was not rolled back: %+v", updated)
	}
	financialHTTPRequest(t, server, "DELETE", firstPath, "", nil, 204, nil)
	financialHTTPRequest(t, server, "GET", firstPath, "", nil, 404, nil)
	financialHTTPRequest(t, server, "DELETE", firstPath, "", nil, 404, nil)

	if _, err := c.DB.Exec(t.Context(), "INSERT INTO places(zone_id,place_number) VALUES ($1,1)", second.ZoneID); err != nil {
		t.Fatal(err)
	}
	financialHTTPRequest(t, server, "DELETE", secondPath, "", nil, 409, nil)
	financialHTTPRequest(t, server, "PATCH", secondPath, `{"description":"Отключённая зона с местом"}`, nil, 200, &updated)
	if updated.IsActive || updated.Description == nil {
		t.Fatalf("referenced zone could not be updated/deactivated: %+v", updated)
	}
}

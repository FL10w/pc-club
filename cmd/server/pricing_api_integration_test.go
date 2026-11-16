//go:build integration

package main

import (
	"fmt"
	"testing"
	"time"
)

func TestPricingHTTPCRUDSessionsAndHistoricalSnapshotsWithPostgreSQL(t *testing.T) {
	c, server := financialHTTPFixture(t)
	var zone, otherZone zoneResponse
	financialHTTPRequest(t, server, "POST", "/api/zones", `{"name":"A05 Standard"}`, nil, 201, &zone)
	financialHTTPRequest(t, server, "POST", "/api/zones", `{"name":"A05 VIP"}`, nil, 201, &otherZone)
	var emptyTariffs []tariffResponse
	var emptyDiscounts []discountResponse
	financialHTTPRequest(t, server, "GET", "/api/tariffs", "", nil, 200, &emptyTariffs)
	financialHTTPRequest(t, server, "GET", "/api/discounts", "", nil, 200, &emptyDiscounts)
	if emptyTariffs == nil || len(emptyTariffs) != 0 || emptyDiscounts == nil || len(emptyDiscounts) != 0 {
		t.Fatal("empty pricing lists must be []")
	}
	var tariff, temporary tariffResponse
	financialHTTPRequest(t, server, "POST", "/api/tariffs", fmt.Sprintf(`{"zone_id":%d,"name":"Hour","duration_minutes":60,"price":150.00}`, zone.ZoneID), nil, 201, &tariff)
	tariffPath := fmt.Sprintf("/api/tariffs/%d", tariff.TariffID)
	financialHTTPRequest(t, server, "POST", "/api/tariffs", fmt.Sprintf(`{"zone_id":%d,"name":"Hour","duration_minutes":60,"price":150}`, zone.ZoneID), nil, 409, nil)
	financialHTTPRequest(t, server, "POST", "/api/tariffs", fmt.Sprintf(`{"zone_id":%d,"name":"Bad precision","duration_minutes":60,"price":1.00000000000000001}`, zone.ZoneID), nil, 422, nil)
	financialHTTPRequest(t, server, "POST", "/api/tariffs", fmt.Sprintf(`{"zone_id":%d,"name":"Inactive","duration_minutes":120,"price":250.29,"is_active":false}`, zone.ZoneID), nil, 201, &temporary)
	var tariffs []tariffResponse
	financialHTTPRequest(t, server, "GET", fmt.Sprintf("/api/tariffs?zone_id=%d&is_active=false&limit=1&offset=0", zone.ZoneID), "", nil, 200, &tariffs)
	if len(tariffs) != 1 || tariffs[0].TariffID != temporary.TariffID {
		t.Fatalf("incorrect tariff filters: %+v", tariffs)
	}
	financialHTTPRequest(t, server, "DELETE", fmt.Sprintf("/api/tariffs/%d", temporary.TariffID), "", nil, 204, nil)
	financialHTTPRequest(t, server, "GET", fmt.Sprintf("/api/tariffs/%d", temporary.TariffID), "", nil, 404, nil)
	from, to := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339), time.Now().UTC().Add(24*time.Hour).Format(time.RFC3339)
	var discount discountResponse
	financialHTTPRequest(t, server, "POST", "/api/discounts", fmt.Sprintf(`{"zone_id":%d,"name":"Twenty percent","code":"A05-VIP","discount_type":"percent","value":20,"max_discount_amount":200,"min_duration_minutes":60,"valid_from":%q,"valid_to":%q}`, zone.ZoneID, from, to), nil, 201, &discount)
	discountPath := fmt.Sprintf("/api/discounts/%d", discount.DiscountID)
	financialHTTPRequest(t, server, "POST", "/api/discounts", fmt.Sprintf(`{"name":"Duplicate","code":"a05-vip","discount_type":"fixed","value":1,"valid_from":%q}`, from), nil, 409, nil)
	financialHTTPRequest(t, server, "GET", discountPath, "", nil, 200, &discount)
	var place placeResponse
	financialHTTPRequest(t, server, "POST", "/api/places", fmt.Sprintf(`{"zone_id":%d,"place_number":1}`, zone.ZoneID), nil, 201, &place)
	financialHTTPRequest(t, server, "POST", "/api/devices", fmt.Sprintf(`{"place_id":%d,"cpu":"CPU","gpu":"GPU","ram_gb":16}`, place.PlaceID), nil, 201, nil)
	var user struct {
		UserID int64 `json:"user_id"`
	}
	financialHTTPRequest(t, server, "POST", "/api/users", `{"username":"a05-client","email":"a05@example.test","password":"test-password"}`, nil, 201, &user)
	startBody := fmt.Sprintf(`{"user_id":%d,"place_id":%d,"tariff_id":%d,"duration_minutes":60,"discount_code":"A05-VIP","payment_method":"cash"}`, user.UserID, place.PlaceID, tariff.TariffID)
	var first, free struct {
		SessionID int64 `json:"session_id"`
	}
	financialHTTPRequest(t, server, "POST", "/api/sessions", startBody, nil, 200, &first)
	if err := c.SessionUseCase.CompleteSession(t.Context(), c.DB, first.SessionID); err != nil {
		t.Fatal(err)
	}
	assertSnapshot := func(id int64, wantBase, wantDiscount, wantTotal, wantMethod string) {
		t.Helper()
		var base, reduction, total, paid, method string
		err := c.DB.QueryRow(t.Context(), `SELECT s.base_price::text,s.discount_amount::text,s.total_price::text,p.amount::text,p.method FROM sessions s JOIN payments p ON p.session_id=s.session_id AND p.status='succeeded' WHERE s.session_id=$1`, id).Scan(&base, &reduction, &total, &paid, &method)
		if err != nil || base != wantBase || reduction != wantDiscount || total != wantTotal || paid != wantTotal || method != wantMethod {
			t.Fatalf("session %d snapshot %s/%s/%s payment=%s/%s err=%v", id, base, reduction, total, paid, method, err)
		}
	}
	assertSnapshot(first.SessionID, "150.00", "30.00", "120.00", "cash")
	financialHTTPRequest(t, server, "PATCH", tariffPath, `{"price":200.00,"name":"Updated hour"}`, nil, 200, &tariff)
	financialHTTPRequest(t, server, "PATCH", tariffPath, `{"duration_minutes":120}`, nil, 409, nil)
	financialHTTPRequest(t, server, "PATCH", tariffPath, fmt.Sprintf(`{"zone_id":%d}`, otherZone.ZoneID), nil, 409, nil)
	financialHTTPRequest(t, server, "PATCH", discountPath, `{"zone_id":null,"value":100,"max_discount_amount":null,"min_duration_minutes":null,"valid_to":null}`, nil, 200, &discount)
	if discount.ZoneID != nil || discount.MaxDiscountAmount != nil || discount.MinDurationMinutes != nil || discount.ValidTo != nil || discount.Value != 100 {
		t.Fatalf("NULL update failed: %+v", discount)
	}
	assertSnapshot(first.SessionID, "150.00", "30.00", "120.00", "cash")
	var discounts []discountResponse
	financialHTTPRequest(t, server, "GET", fmt.Sprintf("/api/discounts?zone_id=%d&is_active=true&discount_type=percent&limit=1&offset=0", otherZone.ZoneID), "", nil, 200, &discounts)
	if len(discounts) != 1 || discounts[0].DiscountID != discount.DiscountID {
		t.Fatalf("global discount was excluded: %+v", discounts)
	}
	financialHTTPRequest(t, server, "POST", "/api/sessions", startBody, nil, 200, &free)
	assertSnapshot(free.SessionID, "200.00", "200.00", "0.00", "free")
	if err := c.SessionUseCase.CompleteSession(t.Context(), c.DB, free.SessionID); err != nil {
		t.Fatal(err)
	}
	financialHTTPRequest(t, server, "DELETE", tariffPath, "", nil, 409, nil)
	financialHTTPRequest(t, server, "DELETE", discountPath, "", nil, 409, nil)
	financialHTTPRequest(t, server, "PATCH", tariffPath, `{"is_active":false}`, nil, 200, nil)
	financialHTTPRequest(t, server, "POST", "/api/sessions", startBody, nil, 422, nil)
	financialHTTPRequest(t, server, "PATCH", tariffPath, `{"is_active":true}`, nil, 200, nil)
	financialHTTPRequest(t, server, "PATCH", discountPath, `{"is_active":false}`, nil, 200, nil)
	financialHTTPRequest(t, server, "POST", "/api/sessions", startBody, nil, 422, nil)
	var removable discountResponse
	financialHTTPRequest(t, server, "POST", "/api/discounts", fmt.Sprintf(`{"name":"Unused","code":"UNUSED","discount_type":"fixed","value":1.29,"valid_from":%q}`, from), nil, 201, &removable)
	removablePath := fmt.Sprintf("/api/discounts/%d", removable.DiscountID)
	financialHTTPRequest(t, server, "DELETE", removablePath, "", nil, 204, nil)
	financialHTTPRequest(t, server, "GET", removablePath, "", nil, 404, nil)
	assertSnapshot(first.SessionID, "150.00", "30.00", "120.00", "cash")
	assertSnapshot(free.SessionID, "200.00", "200.00", "0.00", "free")
}

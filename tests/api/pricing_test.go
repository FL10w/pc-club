//go:build integration

package api_test

import (
	"fmt"
	"testing"
	"time"

	"myproject/internal/api/club"
	"myproject/internal/api/pricing"
	"myproject/internal/api/sales"
)

func TestPricingHTTPCRUDSessionsAndHistoricalSnapshotsWithPostgreSQL(t *testing.T) {
	c, server := setupAPI(t)
	var zone, otherZone club.ZoneResponse
	requestJSON(t, server, "POST", "/api/zones", `{"name":"A05 Standard"}`, nil, 201, &zone)
	requestJSON(t, server, "POST", "/api/zones", `{"name":"A05 VIP"}`, nil, 201, &otherZone)
	var emptyTariffs []pricing.TariffResponse
	var emptyDiscounts []pricing.DiscountResponse
	requestJSON(t, server, "GET", "/api/tariffs", "", nil, 200, &emptyTariffs)
	requestJSON(t, server, "GET", "/api/discounts", "", nil, 200, &emptyDiscounts)
	if emptyTariffs == nil || len(emptyTariffs) != 0 || emptyDiscounts == nil || len(emptyDiscounts) != 0 {
		t.Fatal("empty pricing lists must be []")
	}
	var tariff, temporary pricing.TariffResponse
	requestJSON(t, server, "POST", "/api/tariffs", fmt.Sprintf(`{"zone_id":%d,"name":"Hour","duration_minutes":60,"price":150.00}`, zone.ZoneID), nil, 201, &tariff)
	tariffPath := fmt.Sprintf("/api/tariffs/%d", tariff.TariffID)
	requestJSON(t, server, "POST", "/api/tariffs", fmt.Sprintf(`{"zone_id":%d,"name":"Hour","duration_minutes":60,"price":150}`, zone.ZoneID), nil, 409, nil)
	requestJSON(t, server, "POST", "/api/tariffs", fmt.Sprintf(`{"zone_id":%d,"name":"Bad precision","duration_minutes":60,"price":1.00000000000000001}`, zone.ZoneID), nil, 422, nil)
	requestJSON(t, server, "POST", "/api/tariffs", fmt.Sprintf(`{"zone_id":%d,"name":"Inactive","duration_minutes":120,"price":250.29,"is_active":false}`, zone.ZoneID), nil, 201, &temporary)
	var tariffs []pricing.TariffResponse
	requestJSON(t, server, "GET", fmt.Sprintf("/api/tariffs?zone_id=%d&is_active=false&limit=1&offset=0", zone.ZoneID), "", nil, 200, &tariffs)
	if len(tariffs) != 1 || tariffs[0].TariffID != temporary.TariffID {
		t.Fatalf("incorrect tariff filters: %+v", tariffs)
	}
	requestJSON(t, server, "DELETE", fmt.Sprintf("/api/tariffs/%d", temporary.TariffID), "", nil, 204, nil)
	requestJSON(t, server, "GET", fmt.Sprintf("/api/tariffs/%d", temporary.TariffID), "", nil, 404, nil)
	from, to := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339), time.Now().UTC().Add(24*time.Hour).Format(time.RFC3339)
	var discount pricing.DiscountResponse
	requestJSON(t, server, "POST", "/api/discounts", fmt.Sprintf(`{"zone_id":%d,"name":"Twenty percent","code":"A05-VIP","discount_type":"percent","value":20,"max_discount_amount":25,"min_duration_minutes":60,"valid_from":%q,"valid_to":%q}`, zone.ZoneID, from, to), nil, 201, &discount)
	discountPath := fmt.Sprintf("/api/discounts/%d", discount.DiscountID)
	requestJSON(t, server, "POST", "/api/discounts", fmt.Sprintf(`{"name":"Duplicate","code":"a05-vip","discount_type":"fixed","value":1,"valid_from":%q}`, from), nil, 409, nil)
	requestJSON(t, server, "GET", discountPath, "", nil, 200, &discount)
	var place club.PlaceResponse
	requestJSON(t, server, "POST", "/api/places", fmt.Sprintf(`{"zone_id":%d,"place_number":1}`, zone.ZoneID), nil, 201, &place)
	requestJSON(t, server, "POST", "/api/devices", fmt.Sprintf(`{"place_id":%d,"cpu":"CPU","gpu":"GPU","ram_gb":16}`, place.PlaceID), nil, 201, nil)
	var user sales.UserResponse
	requestJSON(t, server, "POST", "/api/users", `{"username":"a05-client","email":"a05@example.test","password":"test-password"}`, nil, 201, &user)
	startBody := fmt.Sprintf(`{"user_id":%d,"place_id":%d,"tariff_id":%d,"duration_minutes":60,"discount_code":"A05-VIP","payment_method":"cash"}`, user.UserID, place.PlaceID, tariff.TariffID)
	var first, rounded, free struct {
		SessionID int64 `json:"session_id"`
	}
	requestJSON(t, server, "POST", "/api/sessions", startBody, nil, 200, &first)
	if err := c.Sessions.CompleteSession(t.Context(), c.DB, first.SessionID); err != nil {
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
	assertSnapshot(first.SessionID, "150.00", "25.00", "125.00", "cash")
	requestJSON(t, server, "PATCH", tariffPath, `{"price":0.29}`, nil, 200, nil)
	requestJSON(t, server, "PATCH", discountPath, `{"value":50}`, nil, 200, nil)
	requestJSON(t, server, "POST", "/api/sessions", startBody, nil, 200, &rounded)
	assertSnapshot(rounded.SessionID, "0.29", "0.15", "0.14", "cash")
	requestJSON(t, server, "POST", fmt.Sprintf("/api/sessions/%d/complete", rounded.SessionID), "", nil, 200, nil)
	requestJSON(t, server, "PATCH", tariffPath, `{"price":200.00,"name":"Updated hour"}`, nil, 200, &tariff)
	requestJSON(t, server, "PATCH", tariffPath, `{"duration_minutes":120}`, nil, 409, nil)
	requestJSON(t, server, "PATCH", tariffPath, fmt.Sprintf(`{"zone_id":%d}`, otherZone.ZoneID), nil, 409, nil)
	requestJSON(t, server, "PATCH", discountPath, `{"zone_id":null,"value":100,"max_discount_amount":null,"min_duration_minutes":null,"valid_to":null}`, nil, 200, &discount)
	if discount.ZoneID != nil || discount.MaxDiscountAmount != nil || discount.MinDurationMinutes != nil || discount.ValidTo != nil || discount.Value != 100 {
		t.Fatalf("NULL update failed: %+v", discount)
	}
	assertSnapshot(first.SessionID, "150.00", "25.00", "125.00", "cash")
	var discounts []pricing.DiscountResponse
	requestJSON(t, server, "GET", fmt.Sprintf("/api/discounts?zone_id=%d&is_active=true&discount_type=percent&limit=1&offset=0", otherZone.ZoneID), "", nil, 200, &discounts)
	if len(discounts) != 1 || discounts[0].DiscountID != discount.DiscountID {
		t.Fatalf("global discount was excluded: %+v", discounts)
	}
	requestJSON(t, server, "POST", "/api/sessions", startBody, nil, 200, &free)
	assertSnapshot(free.SessionID, "200.00", "200.00", "0.00", "free")
	if err := c.Sessions.CompleteSession(t.Context(), c.DB, free.SessionID); err != nil {
		t.Fatal(err)
	}
	requestJSON(t, server, "DELETE", tariffPath, "", nil, 409, nil)
	requestJSON(t, server, "DELETE", discountPath, "", nil, 409, nil)
	if _, err := c.DB.Exec(t.Context(), "UPDATE discounts SET max_discount_amount='NaN'::numeric WHERE discount_id=$1", discount.DiscountID); err != nil {
		t.Fatal(err)
	}
	requestJSON(t, server, "POST", "/api/sessions", startBody, nil, 422, nil)
	expired := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)
	requestJSON(t, server, "PATCH", discountPath, fmt.Sprintf(`{"max_discount_amount":null,"valid_to":%q}`, expired), nil, 200, nil)
	requestJSON(t, server, "POST", "/api/sessions", startBody, nil, 422, nil)
	requestJSON(t, server, "PATCH", discountPath, `{"valid_to":null}`, nil, 200, nil)
	requestJSON(t, server, "PATCH", tariffPath, `{"is_active":false}`, nil, 200, nil)
	requestJSON(t, server, "POST", "/api/sessions", startBody, nil, 422, nil)
	requestJSON(t, server, "PATCH", tariffPath, `{"is_active":true}`, nil, 200, nil)
	requestJSON(t, server, "PATCH", discountPath, `{"is_active":false}`, nil, 200, nil)
	requestJSON(t, server, "POST", "/api/sessions", startBody, nil, 422, nil)
	var removable pricing.DiscountResponse
	requestJSON(t, server, "POST", "/api/discounts", fmt.Sprintf(`{"name":"Unused","code":"UNUSED","discount_type":"fixed","value":1.29,"valid_from":%q}`, from), nil, 201, &removable)
	removablePath := fmt.Sprintf("/api/discounts/%d", removable.DiscountID)
	requestJSON(t, server, "DELETE", removablePath, "", nil, 204, nil)
	requestJSON(t, server, "GET", removablePath, "", nil, 404, nil)
	assertSnapshot(first.SessionID, "150.00", "25.00", "125.00", "cash")
	assertSnapshot(rounded.SessionID, "0.29", "0.15", "0.14", "cash")
	assertSnapshot(free.SessionID, "200.00", "200.00", "0.00", "free")
}

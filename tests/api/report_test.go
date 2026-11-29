//go:build integration

package api_test

import (
	"encoding/json"
	"fmt"
	"net/url"
	"testing"
	"time"

	"myproject/internal/api/club"
	"myproject/internal/api/pricing"
	"myproject/internal/api/sales"
	"myproject/internal/model"
)

func TestOperationalReportsHTTPUseProductionRoutesAndReadRealAggregates(t *testing.T) {
	c, server := setupAPI(t)
	var zone club.ZoneResponse
	requestJSON(t, server, "POST", "/api/zones", `{"name":"Operational reports"}`, nil, 201, &zone)
	var place club.PlaceResponse
	requestJSON(t, server, "POST", "/api/places", fmt.Sprintf(`{"zone_id":%d,"place_number":1}`, zone.ZoneID), nil, 201, &place)
	requestJSON(t, server, "POST", "/api/devices", fmt.Sprintf(`{"place_id":%d,"cpu":"Report CPU","gpu":"Report GPU","ram_gb":16}`, place.PlaceID), nil, 201, nil)
	var user sales.UserResponse
	requestJSON(t, server, "POST", "/api/users", `{"username":"report-http","email":"report-http@example.test","password":"report-password"}`, nil, 201, &user)
	var tariff pricing.TariffResponse
	requestJSON(t, server, "POST", "/api/tariffs", fmt.Sprintf(`{"zone_id":%d,"name":"Report hour","duration_minutes":60,"price":100}`, zone.ZoneID), nil, 201, &tariff)
	requestJSON(t, server, "POST", "/api/sessions", fmt.Sprintf(`{"user_id":%d,"place_id":%d,"tariff_id":%d,"duration_minutes":60,"payment_method":"cash"}`, user.UserID, place.PlaceID, tariff.TariffID), nil, 200, nil)
	now := time.Now().UTC().Truncate(time.Second)
	starts := now.Add(2 * time.Hour)
	requestJSON(t, server, "POST", "/api/reservations", fmt.Sprintf(`{"user_id":%d,"place_id":%d,"starts_at":%q,"ends_at":%q}`, user.UserID, place.PlaceID, starts.Format(time.RFC3339), starts.Add(time.Hour).Format(time.RFC3339)), nil, 201, nil)
	queryZone := time.FixedZone("UTC-03:30", -3*60*60-30*60)
	query := url.Values{"from": {now.Add(-time.Hour).In(queryZone).Format(time.RFC3339)}, "to": {now.Add(time.Hour).In(queryZone).Format(time.RFC3339)}}
	var before, after int
	if err := c.DB.QueryRow(t.Context(), "SELECT count(*) FROM audit_log").Scan(&before); err != nil {
		t.Fatal(err)
	}
	var utilization []model.ZoneUtilizationRow
	requestJSON(t, server, "GET", "/api/reports/zone-utilization?"+query.Encode(), "", nil, 200, &utilization)
	if len(utilization) != 1 || utilization[0].PlaceCount != 1 || utilization[0].SessionCount != 1 || utilization[0].CapacityMinutes != 120 || utilization[0].UtilizationPercent == nil {
		t.Fatalf("wrong utilization: %+v", utilization)
	}
	var trends []model.ReservationTrendRow
	requestJSON(t, server, "GET", "/api/reports/reservation-trends?"+query.Encode(), "", nil, 200, &trends)
	var total, pending int64
	for _, row := range trends {
		total += row.Total
		pending += row.Pending
	}
	if total != 1 || pending != 1 {
		t.Fatalf("wrong booking cohorts: %+v", trends)
	}
	var usage []model.TariffUsageRow
	requestJSON(t, server, "GET", "/api/reports/tariff-usage?"+query.Encode(), "", nil, 200, &usage)
	if len(usage) != 1 || usage[0].TariffID != tariff.TariffID || usage[0].SessionCount != 1 || usage[0].UniqueUsers != 1 || usage[0].ActiveSessions != 1 || usage[0].BookedMinutes != 60 || usage[0].SharePercent == nil || *usage[0].SharePercent != 100 {
		t.Fatalf("wrong tariff usage: %+v", usage)
	}
	query.Set("offset", "100")
	for _, report := range []string{"zone-utilization", "reservation-trends", "tariff-usage"} {
		var page json.RawMessage
		requestJSON(t, server, "GET", "/api/reports/"+report+"?"+query.Encode(), "", nil, 200, &page)
		if string(page) != "[]" {
			t.Fatalf("%s empty page: %s", report, page)
		}
	}
	requestJSON(t, server, "GET", "/api/reports/tariff-usage?from=bad&to=bad", "", nil, 400, nil)
	requestJSON(t, server, "POST", "/api/reports/tariff-usage", "", nil, 405, nil)
	if err := c.DB.QueryRow(t.Context(), "SELECT count(*) FROM audit_log").Scan(&after); err != nil || before != after {
		t.Fatalf("reports modified audit: %d->%d %v", before, after, err)
	}
}

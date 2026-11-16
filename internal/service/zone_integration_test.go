//go:build integration

package service

import (
	"errors"
	"strings"
	"sync"
	"testing"

	"myproject/internal/model"
	"myproject/internal/repository"
)

// The existing fixture creates and drops only its own random database. The
// TEST_POSTGRES_URL database and all real course-project data are untouched.
func newZonePGFixture(t *testing.T) (*sessionPGFixture, ZoneUseCase) {
	t.Helper()
	f := newSessionPGFixture(t, "75", "0")
	return f, NewZoneUseCase(repository.NewZoneRepository())
}

func createZonePG(t *testing.T, f *sessionPGFixture, svc ZoneUseCase, name string) *model.Zone {
	t.Helper()
	zone, err := svc.CreateZone(f.ctx, f.db, CreateZoneInput{Name: name})
	if err != nil {
		t.Fatal(err)
	}
	return zone
}

func TestZonePGCRUDNullDescriptionTimestampsAndStablePagination(t *testing.T) {
	f, svc := newZonePGFixture(t)
	first := createZonePG(t, f, svc, "  VIP-зал  ")
	second := createZonePG(t, f, svc, "Турнирная зона")
	if first.ZoneID <= 0 || first.Name != "VIP-зал" || !first.IsActive || first.Description.Valid || first.CreatedAt.IsZero() || !first.UpdatedAt.Valid {
		t.Fatalf("incorrect created zone: %+v", first)
	}
	got, err := svc.GetZone(f.ctx, f.db, first.ZoneID)
	if err != nil || got.ZoneID != first.ZoneID || got.Name != first.Name {
		t.Fatalf("GET: %+v %v", got, err)
	}
	// The fixture contains one earlier zone used by existing session tests.
	for _, page := range []struct {
		offset int
		want   int64
	}{{0, f.zoneID}, {1, first.ZoneID}, {2, second.ZoneID}} {
		zones, err := svc.ListZones(f.ctx, f.db, 1, page.offset)
		if err != nil || len(zones) != 1 || zones[0].ZoneID != page.want {
			t.Fatalf("page offset %d: %+v %v", page.offset, zones, err)
		}
	}
	all, err := repository.NewZoneRepository().GetZones(f.ctx, f.db)
	if err != nil || len(all) != 3 || all[0].ZoneID != f.zoneID || all[1].ZoneID != first.ZoneID || all[2].ZoneID != second.ZoneID {
		t.Fatalf("legacy GetZones lost compatibility/order: %+v %v", all, err)
	}
	updated, err := svc.UpdateZone(f.ctx, f.db, first.ZoneID, UpdateZoneInput{
		Name: zoneString("  VIP  "), Description: zoneString("Powerful computers"), DescriptionSet: true, IsActive: zoneActive(false),
	})
	if err != nil || updated.Name != "VIP" || updated.IsActive || !updated.Description.Valid || updated.Description.String != "Powerful computers" || !updated.CreatedAt.Equal(first.CreatedAt) || !updated.UpdatedAt.Valid || !updated.UpdatedAt.Time.After(first.UpdatedAt.Time) {
		t.Fatalf("PATCH/timestamp trigger: %+v %v", updated, err)
	}
	updated, err = svc.UpdateZone(f.ctx, f.db, first.ZoneID, UpdateZoneInput{DescriptionSet: true})
	if err != nil || updated.Description.Valid || updated.Name != "VIP" || updated.IsActive {
		t.Fatalf("description NULL PATCH lost fields: %+v %v", updated, err)
	}
	var descriptionIsNull bool
	if err := f.pool.QueryRow(f.ctx, "SELECT description IS NULL FROM zones WHERE zone_id=$1", first.ZoneID).Scan(&descriptionIsNull); err != nil || !descriptionIsNull {
		t.Fatalf("description must actually be SQL NULL: %v %v", descriptionIsNull, err)
	}
	if err := svc.DeleteZone(f.ctx, f.db, first.ZoneID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GetZone(f.ctx, f.db, first.ZoneID); !errors.Is(err, ErrZoneNotFound) {
		t.Fatalf("deleted GET: %v", err)
	}
	if err := svc.DeleteZone(f.ctx, f.db, first.ZoneID); !errors.Is(err, ErrZoneNotFound) {
		t.Fatalf("repeated DELETE: %v", err)
	}
	empty, err := svc.ListZones(f.ctx, f.db, 50, 100)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty page: %#v %v", empty, err)
	}
}

func TestZonePGUniqueNamesRollbackAndUnicodeBoundary(t *testing.T) {
	f, svc := newZonePGFixture(t)
	first := createZonePG(t, f, svc, "General")
	second := createZonePG(t, f, svc, "VIP")
	if _, err := svc.CreateZone(f.ctx, f.db, CreateZoneInput{Name: " General "}); !errors.Is(err, ErrZoneNameTaken) {
		t.Fatalf("duplicate create: %v", err)
	}
	if _, err := svc.UpdateZone(f.ctx, f.db, second.ZoneID, UpdateZoneInput{Name: &first.Name, IsActive: zoneActive(false)}); !errors.Is(err, ErrZoneNameTaken) {
		t.Fatalf("duplicate update: %v", err)
	}
	stored, err := svc.GetZone(f.ctx, f.db, second.ZoneID)
	if err != nil || stored.Name != "VIP" || !stored.IsActive {
		t.Fatalf("unique failure did not roll back all changes: %+v %v", stored, err)
	}
	if _, err := svc.CreateZone(f.ctx, f.db, CreateZoneInput{Name: strings.Repeat("я", 80)}); err != nil {
		t.Fatalf("80 Unicode characters rejected: %v", err)
	}
	if _, err := svc.CreateZone(f.ctx, f.db, CreateZoneInput{Name: strings.Repeat("я", 81)}); !errors.Is(err, ErrInvalidZoneData) {
		t.Fatalf("81 Unicode characters accepted: %v", err)
	}
}

func TestZonePGDeleteRespectsPlacesTariffsAndDiscountsWithoutCascade(t *testing.T) {
	f, svc := newZonePGFixture(t)
	for _, relation := range []string{"places", "tariffs", "discounts"} {
		t.Run(relation, func(t *testing.T) {
			zone := createZonePG(t, f, svc, "Zone with "+relation)
			switch relation {
			case "places":
				f.exec("INSERT INTO places(zone_id,place_number) VALUES ($1,1)", zone.ZoneID)
			case "tariffs":
				f.exec("INSERT INTO tariffs(zone_id,name,duration_minutes,price) VALUES ($1,'hour',60,75)", zone.ZoneID)
			case "discounts":
				f.exec("INSERT INTO discounts(zone_id,name,code,discount_type,value,valid_from) VALUES ($1,'Zone discount','A02-DISCOUNT','percent',10,CURRENT_TIMESTAMP)", zone.ZoneID)
			}
			if err := svc.DeleteZone(f.ctx, f.db, zone.ZoneID); !errors.Is(err, ErrZoneHasRelations) {
				t.Fatalf("delete zone referenced by %s: %v", relation, err)
			}
			stored, err := svc.GetZone(f.ctx, f.db, zone.ZoneID)
			if err != nil || stored.Name != zone.Name || !stored.IsActive {
				t.Fatalf("failed DELETE changed zone: %+v %v", stored, err)
			}
			var count int
			// The table name comes solely from the fixed test cases, never a request.
			if err := f.pool.QueryRow(f.ctx, "SELECT COUNT(*) FROM "+relation+" WHERE zone_id=$1", zone.ZoneID).Scan(&count); err != nil || count != 1 {
				t.Fatalf("DELETE cascaded into %s: count=%d err=%v", relation, count, err)
			}
			inactive, err := svc.UpdateZone(f.ctx, f.db, zone.ZoneID, UpdateZoneInput{IsActive: zoneActive(false)})
			if err != nil || inactive.IsActive {
				t.Fatalf("referenced zone must still allow deactivation: %+v %v", inactive, err)
			}
		})
	}
}

func TestZonePGConcurrentPartialUpdatesPreserveBothChanges(t *testing.T) {
	f, svc := newZonePGFixture(t)
	zone := createZonePG(t, f, svc, "General")
	start := make(chan struct{})
	failures := make(chan error, 2)
	var wg sync.WaitGroup
	for _, input := range []UpdateZoneInput{{Name: zoneString("VIP")}, {Description: zoneString("Changed concurrently"), DescriptionSet: true, IsActive: zoneActive(false)}} {
		wg.Add(1)
		go func(input UpdateZoneInput) {
			defer wg.Done()
			<-start
			_, err := svc.UpdateZone(f.ctx, f.db, zone.ZoneID, input)
			failures <- err
		}(input)
	}
	close(start)
	wg.Wait()
	close(failures)
	for err := range failures {
		if err != nil {
			t.Fatalf("concurrent PATCH: %v", err)
		}
	}
	stored, err := svc.GetZone(f.ctx, f.db, zone.ZoneID)
	if err != nil || stored.Name != "VIP" || stored.IsActive || !stored.Description.Valid || stored.Description.String != "Changed concurrently" {
		t.Fatalf("concurrent PATCH lost another change: %+v %v", stored, err)
	}
}

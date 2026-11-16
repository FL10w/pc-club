//go:build integration

package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5/pgconn"
)

// Reuse the existing isolated database fixture, including real financial,
// reservation and session triggers. No schema is installed in the caller's DB.
func newDevicePGFixture(t *testing.T) (*sessionPGFixture, DeviceUseCase) {
	t.Helper()
	f := newSessionPGFixture(t, "75", "0")
	return f, NewDeviceUseCase(repository.NewZoneRepository())
}

func emptyDevicePGPlace(t *testing.T, f *sessionPGFixture, number int) int64 {
	t.Helper()
	return f.insertID("INSERT INTO places(zone_id,place_number) VALUES ($1,$2) RETURNING place_id", f.zoneID, number)
}

func existingDevicePG(t *testing.T, f *sessionPGFixture, placeID int64) *model.Device {
	t.Helper()
	d, err := repository.NewZoneRepository().GetDeviceByPlace(f.ctx, f.db, placeID)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func createDevicePG(t *testing.T, f *sessionPGFixture, svc DeviceUseCase, placeID int64, code *string) *model.Device {
	t.Helper()
	d, err := svc.CreateDevice(f.ctx, f.db, CreateDeviceInput{PlaceID: placeID, CPU: " CPU ", GPU: " GPU ", RamGB: 32, InventoryCode: code})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestDevicePGCRUDNullFieldsFiltersAndInactivePlaces(t *testing.T) {
	f, svc := newDevicePGFixture(t)
	inactiveZone := f.insertID("INSERT INTO zones(name,is_active) VALUES ('A04 inactive',false) RETURNING zone_id")
	place := f.insertID("INSERT INTO places(zone_id,place_number,status) VALUES ($1,1,'retired') RETURNING place_id", inactiveZone)
	empty, err := svc.ListDevices(f.ctx, f.db, DeviceFilter{Limit: 50, PlaceID: &place})
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty page: %#v %v", empty, err)
	}
	first := createDevicePG(t, f, svc, place, nil)
	if first.DeviceID <= 0 || first.CPU != "CPU" || first.GPU != "GPU" || first.Status != "working" || first.RamGB != 32 || first.InventoryCode.Valid || first.StorageGB.Valid || first.OperatingSystem.Valid || first.CreatedAt.IsZero() || !first.UpdatedAt.Valid {
		t.Fatalf("created: %+v", first)
	}
	got, err := svc.GetDevice(f.ctx, f.db, first.DeviceID)
	if err != nil || got.PlaceID != place || got.Status != "working" {
		t.Fatalf("get: %+v %v", got, err)
	}
	legacy := existingDevicePG(t, f, place)
	if legacy.DeviceID != first.DeviceID {
		t.Fatal("existing GetDeviceByPlace lost compatibility")
	}
	secondPlace := emptyDevicePGPlace(t, f, 20)
	second := createDevicePG(t, f, svc, secondPlace, deviceText("A04-SECOND"))
	for _, page := range []struct {
		offset int
		want   int64
	}{{10, first.DeviceID}, {11, second.DeviceID}} {
		devices, err := svc.ListDevices(f.ctx, f.db, DeviceFilter{Limit: 1, Offset: page.offset})
		if err != nil || len(devices) != 1 || devices[0].DeviceID != page.want {
			t.Fatalf("ordered page %+v: %+v %v", page, devices, err)
		}
	}
	updated, err := svc.UpdateDevice(f.ctx, f.db, first.DeviceID, UpdateDeviceInput{
		InventoryCode: deviceText("A04-FIRST"), StorageGB: deviceID(1000), OperatingSystem: deviceText("Linux"), GPU: deviceText(" RTX "), RamGB: deviceRAM(64),
	})
	if err != nil || updated.CPU != "CPU" || updated.GPU != "RTX" || updated.RamGB != 64 || updated.Status != "working" || updated.PlaceID != place || !updated.StorageGB.Valid || !updated.CreatedAt.Equal(first.CreatedAt) || !updated.UpdatedAt.Time.After(first.UpdatedAt.Time) {
		t.Fatalf("partial update/timestamps: %+v %v", updated, err)
	}
	updated, err = svc.UpdateDevice(f.ctx, f.db, first.DeviceID, UpdateDeviceInput{InventoryCodeSet: true, StorageGBSet: true, OperatingSystemSet: true, Status: deviceText("maintenance")})
	if err != nil || updated.InventoryCode.Valid || updated.StorageGB.Valid || updated.OperatingSystem.Valid || updated.GPU != "RTX" || updated.RamGB != 64 {
		t.Fatalf("NULL patch: %+v %v", updated, err)
	}
	var nulls bool
	if err := f.pool.QueryRow(f.ctx, "SELECT inventory_code IS NULL AND storage_gb IS NULL AND operating_system IS NULL FROM devices WHERE device_id=$1", first.DeviceID).Scan(&nulls); err != nil || !nulls {
		t.Fatalf("optional fields are not SQL NULL: %v %v", nulls, err)
	}
	filtered, err := svc.ListDevices(f.ctx, f.db, DeviceFilter{Limit: 50, PlaceID: &place, Status: deviceText("maintenance")})
	if err != nil || len(filtered) != 1 || filtered[0].DeviceID != first.DeviceID {
		t.Fatalf("combined filter: %+v %v", filtered, err)
	}
	global, err := svc.ListDevices(f.ctx, f.db, DeviceFilter{Limit: 50, Status: deviceText("maintenance")})
	if err != nil || len(global) != 1 || global[0].DeviceID != first.DeviceID {
		t.Fatalf("status filter: %+v %v", global, err)
	}
	updated, err = svc.UpdateDevice(f.ctx, f.db, first.DeviceID, UpdateDeviceInput{InventoryCode: deviceText(""), OperatingSystem: deviceText("")})
	if err != nil || !updated.InventoryCode.Valid || updated.InventoryCode.String != "" || !updated.OperatingSystem.Valid || updated.OperatingSystem.String != "" {
		t.Fatalf("empty strings must remain values: %+v %v", updated, err)
	}
	if err := svc.DeleteDevice(f.ctx, f.db, first.DeviceID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GetDevice(f.ctx, f.db, first.DeviceID); !errors.Is(err, ErrDeviceNotFound) {
		t.Fatalf("deleted get: %v", err)
	}
	if err := svc.DeleteDevice(f.ctx, f.db, first.DeviceID); !errors.Is(err, ErrDeviceNotFound) {
		t.Fatalf("repeated delete: %v", err)
	}
	var placeExists bool
	if err := f.pool.QueryRow(f.ctx, "SELECT EXISTS(SELECT 1 FROM places WHERE place_id=$1)", place).Scan(&placeExists); err != nil || !placeExists {
		t.Fatalf("device deletion removed place: %v %v", placeExists, err)
	}
	if _, err := svc.CreateDevice(f.ctx, f.db, CreateDeviceInput{PlaceID: 999999, CPU: "CPU", GPU: "GPU", RamGB: 16}); !errors.Is(err, ErrPlaceNotFound) {
		t.Fatalf("missing place: %v", err)
	}
}

func TestDevicePGUniqueInventoryAndPlaceWithAtomicRollback(t *testing.T) {
	f, svc := newDevicePGFixture(t)
	p1, p2, p3 := emptyDevicePGPlace(t, f, 20), emptyDevicePGPlace(t, f, 21), emptyDevicePGPlace(t, f, 22)
	first := createDevicePG(t, f, svc, p1, deviceText("A04-UNIQUE"))
	second := createDevicePG(t, f, svc, p2, deviceText("A04-OTHER"))
	if _, err := svc.CreateDevice(f.ctx, f.db, CreateDeviceInput{PlaceID: p1, CPU: "CPU", GPU: "GPU", RamGB: 16}); !errors.Is(err, ErrDevicePlaceTaken) {
		t.Fatalf("second device on same place: %v", err)
	}
	if _, err := svc.CreateDevice(f.ctx, f.db, CreateDeviceInput{PlaceID: p3, InventoryCode: deviceText("A04-UNIQUE"), CPU: "CPU", GPU: "GPU", RamGB: 16}); !errors.Is(err, ErrDeviceInventoryTaken) {
		t.Fatalf("duplicate inventory: %v", err)
	}
	if _, err := svc.UpdateDevice(f.ctx, f.db, second.DeviceID, UpdateDeviceInput{InventoryCode: &first.InventoryCode.String, Status: deviceText("maintenance")}); !errors.Is(err, ErrDeviceInventoryTaken) {
		t.Fatalf("duplicate inventory PATCH: %v", err)
	}
	if _, err := svc.UpdateDevice(f.ctx, f.db, second.DeviceID, UpdateDeviceInput{PlaceID: &p1, GPU: deviceText("Should roll back")}); !errors.Is(err, ErrDevicePlaceTaken) {
		t.Fatalf("occupied move: %v", err)
	}
	if _, err := svc.UpdateDevice(f.ctx, f.db, second.DeviceID, UpdateDeviceInput{PlaceID: deviceID(999999)}); !errors.Is(err, ErrPlaceNotFound) {
		t.Fatalf("missing target: %v", err)
	}
	stored, err := svc.GetDevice(f.ctx, f.db, second.DeviceID)
	if err != nil || stored.PlaceID != p2 || stored.Status != "working" || stored.InventoryCode.String != "A04-OTHER" || stored.GPU != "GPU" {
		t.Fatalf("failed PATCH changed row: %+v %v", stored, err)
	}
	if _, err := svc.UpdateDevice(f.ctx, f.db, second.DeviceID, UpdateDeviceInput{PlaceID: &p3}); err != nil {
		t.Fatalf("free move: %v", err)
	}
	if got := existingDevicePG(t, f, p3); got.DeviceID != second.DeviceID {
		t.Fatalf("wrong moved device: %+v", got)
	}
}

func TestDevicePGIntegerAndUnicodeBoundaries(t *testing.T) {
	f, svc := newDevicePGFixture(t)
	place := emptyDevicePGPlace(t, f, 20)
	input := CreateDeviceInput{PlaceID: place, CPU: strings.Repeat("я", 120), GPU: strings.Repeat("ю", 120), RamGB: 32767,
		StorageGB: deviceID(2147483647), InventoryCode: deviceText(strings.Repeat("и", 60)), OperatingSystem: deviceText(strings.Repeat("о", 100))}
	d, err := svc.CreateDevice(f.ctx, f.db, input)
	if err != nil || d.RamGB != 32767 || d.StorageGB.Int64 != 2147483647 {
		t.Fatalf("valid boundaries rejected: %+v %v", d, err)
	}
	for _, patch := range []UpdateDeviceInput{{CPU: deviceText(strings.Repeat("я", 121))}, {GPU: deviceText(" ")}, {RamGB: deviceRAM(0)}, {RamGB: deviceRAM(32768)}, {StorageGB: deviceID(-1)}, {StorageGB: deviceID(2147483648)}, {Status: deviceText("active")}} {
		if _, err := svc.UpdateDevice(f.ctx, f.db, d.DeviceID, patch); !errors.Is(err, ErrInvalidDeviceData) {
			t.Fatalf("invalid PATCH %+v: %v", patch, err)
		}
	}
	stored, err := svc.GetDevice(f.ctx, f.db, d.DeviceID)
	if err != nil || stored.CPU != input.CPU || stored.RamGB != 32767 || stored.StorageGB.Int64 != 2147483647 || stored.Status != "working" {
		t.Fatalf("invalid inputs changed row: %+v %v", stored, err)
	}
}

func TestDevicePGActiveSessionGuardsAndHistoricalRecordsSurvive(t *testing.T) {
	f, svc := newDevicePGFixture(t)
	d := existingDevicePG(t, f, f.places[0])
	target := emptyDevicePGPlace(t, f, 20)
	session, err := f.start("cash", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, patch := range []UpdateDeviceInput{{Status: deviceText("maintenance")}, {Status: deviceText("retired")}, {PlaceID: &target}} {
		if _, err := svc.UpdateDevice(f.ctx, f.db, d.DeviceID, patch); !errors.Is(err, ErrDeviceStateConflict) {
			t.Fatalf("active session conflict: %v", err)
		}
	}
	if err := svc.DeleteDevice(f.ctx, f.db, d.DeviceID); !errors.Is(err, ErrDeviceStateConflict) {
		t.Fatalf("active deletion: %v", err)
	}
	if updated, err := svc.UpdateDevice(f.ctx, f.db, d.DeviceID, UpdateDeviceInput{GPU: deviceText("New GPU"), RamGB: deviceRAM(64)}); err != nil || updated.Status != "working" {
		t.Fatalf("specification change altered status: %+v %v", updated, err)
	}
	if err := f.svc.CompleteSession(f.ctx, f.db, session.SessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateDevice(f.ctx, f.db, d.DeviceID, UpdateDeviceInput{Status: deviceText("maintenance")}); err != nil {
		t.Fatalf("history blocks maintenance: %v", err)
	}
	if _, err := svc.UpdateDevice(f.ctx, f.db, d.DeviceID, UpdateDeviceInput{Status: deviceText("working")}); err != nil {
		t.Fatalf("restoration: %v", err)
	}
	if _, err := svc.UpdateDevice(f.ctx, f.db, d.DeviceID, UpdateDeviceInput{PlaceID: &target}); err != nil {
		t.Fatalf("history blocks move: %v", err)
	}
	if err := svc.DeleteDevice(f.ctx, f.db, d.DeviceID); err != nil {
		t.Fatalf("history blocks deletion: %v", err)
	}
	var oldPlace int64
	var status string
	if err := f.pool.QueryRow(f.ctx, "SELECT place_id,status FROM sessions WHERE session_id=$1", session.SessionID).Scan(&oldPlace, &status); err != nil || oldPlace != f.places[0] || status != "completed" {
		t.Fatalf("session history changed: place=%d status=%s err=%v", oldPlace, status, err)
	}
	f.assertState("0.00", 1, 1, 0, 1)
	var places int
	if err := f.pool.QueryRow(f.ctx, "SELECT COUNT(*) FROM places WHERE place_id=ANY($1::bigint[])", []int64{f.places[0], target}).Scan(&places); err != nil || places != 2 {
		t.Fatalf("device deletion removed places: %d %v", places, err)
	}
}

func TestDevicePGReservationGuardsIncludeOngoingButAllowExpiredHistory(t *testing.T) {
	f, svc := newDevicePGFixture(t)
	for i, tc := range []struct {
		name, status, starts, ends string
		blocks                     bool
	}{
		{"pending future", "pending", "1 hour", "2 hours", true},
		{"confirmed future", "confirmed", "1 hour", "2 hours", true},
		{"confirmed ongoing", "confirmed", "-10 minutes", "10 minutes", true},
		{"expired pending", "pending", "-2 hours", "-1 hour", false},
		{"cancelled future", "cancelled", "1 hour", "2 hours", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			place := f.places[i]
			d := existingDevicePG(t, f, place)
			target := emptyDevicePGPlace(t, f, 20+i)
			booking := f.insertID("INSERT INTO reservations(user_id,place_id,starts_at,ends_at,status) VALUES ($1,$2,CURRENT_TIMESTAMP+$3::interval,CURRENT_TIMESTAMP+$4::interval,$5) RETURNING reservation_id", f.userID, place, tc.starts, tc.ends, tc.status)
			_, err := svc.UpdateDevice(f.ctx, f.db, d.DeviceID, UpdateDeviceInput{Status: deviceText("maintenance")})
			if tc.blocks && !errors.Is(err, ErrDeviceStateConflict) {
				t.Fatalf("booking must block maintenance: %v", err)
			}
			if !tc.blocks && err != nil {
				t.Fatalf("historical booking blocked maintenance: %v", err)
			}
			if tc.blocks {
				if _, err := svc.UpdateDevice(f.ctx, f.db, d.DeviceID, UpdateDeviceInput{PlaceID: &target}); !errors.Is(err, ErrDeviceStateConflict) {
					t.Fatalf("booking must block movement: %v", err)
				}
				if err := svc.DeleteDevice(f.ctx, f.db, d.DeviceID); !errors.Is(err, ErrDeviceStateConflict) {
					t.Fatalf("booking must block deletion: %v", err)
				}
			} else {
				if _, err := svc.UpdateDevice(f.ctx, f.db, d.DeviceID, UpdateDeviceInput{PlaceID: &target}); err != nil {
					t.Fatalf("historical booking blocked movement: %v", err)
				}
				if err := svc.DeleteDevice(f.ctx, f.db, d.DeviceID); err != nil {
					t.Fatalf("historical booking blocked deletion: %v", err)
				}
			}
			var storedPlace int64
			if err := f.pool.QueryRow(f.ctx, "SELECT place_id FROM reservations WHERE reservation_id=$1", booking).Scan(&storedPlace); err != nil || storedPlace != place {
				t.Fatalf("booking history changed: %d %v", storedPlace, err)
			}
		})
	}
}

func TestDevicePGConcurrentCreatesMovesAndPartialUpdates(t *testing.T) {
	f, svc := newDevicePGFixture(t)
	place := emptyDevicePGPlace(t, f, 20)
	start := make(chan struct{})
	results := make(chan error, 4)
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := svc.CreateDevice(f.ctx, f.db, CreateDeviceInput{PlaceID: place, CPU: "CPU", GPU: "GPU", RamGB: 16})
			results <- err
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	winners, conflicts := 0, 0
	for err := range results {
		if err == nil {
			winners++
		} else if errors.Is(err, ErrDevicePlaceTaken) {
			conflicts++
		} else {
			t.Fatal(err)
		}
	}
	if winners != 1 || conflicts != 3 {
		t.Fatalf("concurrent create winners=%d conflicts=%d", winners, conflicts)
	}
	d := existingDevicePG(t, f, place)
	start, results = make(chan struct{}), make(chan error, 2)
	for _, input := range []UpdateDeviceInput{{GPU: deviceText("Concurrent GPU")}, {RamGB: deviceRAM(64)}} {
		wg.Add(1)
		go func(input UpdateDeviceInput) {
			defer wg.Done()
			<-start
			_, err := svc.UpdateDevice(f.ctx, f.db, d.DeviceID, input)
			results <- err
		}(input)
	}
	close(start)
	wg.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Fatal(err)
		}
	}
	stored, err := svc.GetDevice(f.ctx, f.db, d.DeviceID)
	if err != nil || stored.GPU != "Concurrent GPU" || stored.RamGB != 64 || stored.Status != "working" {
		t.Fatalf("lost concurrent fields: %+v %v", stored, err)
	}
	// Opposite moves take the same pair of parent locks in ascending order.
	// Occupied targets reject both requests without deadlocking or swapping rows.
	other := existingDevicePG(t, f, f.places[0])
	start, results = make(chan struct{}), make(chan error, 2)
	for _, move := range []struct{ id, target int64 }{{d.DeviceID, other.PlaceID}, {other.DeviceID, d.PlaceID}} {
		wg.Add(1)
		go func(id, target int64) {
			defer wg.Done()
			<-start
			_, err := svc.UpdateDevice(f.ctx, f.db, id, UpdateDeviceInput{PlaceID: &target})
			results <- err
		}(move.id, move.target)
	}
	close(start)
	wg.Wait()
	close(results)
	for err := range results {
		if !errors.Is(err, ErrDevicePlaceTaken) {
			t.Fatalf("opposite movement: %v", err)
		}
	}
}

// All device mutations lock places before the device. These gates retain real
// PostgreSQL row locks while the opposing session/booking reaches its lock wait.
type devicePGPlaceGate struct {
	repository.ZoneRepository
	locked, release chan struct{}
	once            sync.Once
}

func (g *devicePGPlaceGate) GetPlaceByIDForUpdate(ctx context.Context, db database.DB, id int64) (*model.Place, error) {
	p, err := g.ZoneRepository.GetPlaceByIDForUpdate(ctx, db, id)
	if err != nil {
		return nil, err
	}
	g.once.Do(func() { close(g.locked) })
	select {
	case <-g.release:
		return p, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type devicePGSnapshotGate struct {
	repository.ZoneRepository
	read, release chan struct{}
}

func (g *devicePGSnapshotGate) GetDeviceByID(ctx context.Context, db database.DB, id int64) (*model.Device, error) {
	d, err := g.ZoneRepository.GetDeviceByID(ctx, db, id)
	if err != nil {
		return nil, err
	}
	close(g.read)
	select {
	case <-g.release:
		return d, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func devicePGOperation(f *sessionPGFixture, svc DeviceUseCase, operation string, id, target int64) error {
	switch operation {
	case "delete":
		return svc.DeleteDevice(f.ctx, f.db, id)
	case "move":
		_, err := svc.UpdateDevice(f.ctx, f.db, id, UpdateDeviceInput{PlaceID: &target})
		return err
	default:
		_, err := svc.UpdateDevice(f.ctx, f.db, id, UpdateDeviceInput{Status: deviceText("maintenance")})
		return err
	}
}

func TestDevicePGMutationsWaitForSessionAndThenConflict(t *testing.T) {
	for _, operation := range []string{"maintenance", "delete", "move"} {
		t.Run(operation, func(t *testing.T) {
			f, svc := newDevicePGFixture(t)
			d := existingDevicePG(t, f, f.places[0])
			target := emptyDevicePGPlace(t, f, 20)
			gate := &placePGSessionGate{SessionRepository: repository.NewSessionRepository(), inserted: make(chan struct{}), release: make(chan struct{})}
			var once sync.Once
			release := func() { once.Do(func() { close(gate.release) }) }
			defer release()
			sessions := NewSessionUseCase(gate, repository.NewUserRepository(), repository.NewTariffRepository(), repository.NewZoneRepository(), repository.NewMoneyRepository(), repository.NewAuditRepository())
			started, changed := make(chan error, 1), make(chan error, 1)
			go func() {
				_, err := sessions.StartSession(f.ctx, f.db, f.userID, d.PlaceID, f.tariff, 60, "", "cash")
				started <- err
			}()
			waitPlacePGSignal(t, f.ctx, gate.inserted)
			go func() { changed <- devicePGOperation(f, svc, operation, d.DeviceID, target) }()
			waitPlacePGBlockedRequest(t, f)
			release()
			if err := waitPlacePGResult(t, f.ctx, started); err != nil {
				t.Fatal(err)
			}
			if err := waitPlacePGResult(t, f.ctx, changed); !errors.Is(err, ErrDeviceStateConflict) {
				t.Fatalf("must see committed session: %v", err)
			}
			got, err := svc.GetDevice(f.ctx, f.db, d.DeviceID)
			if err != nil || got.Status != "working" || got.PlaceID != d.PlaceID {
				t.Fatalf("rejected mutation changed device: %+v %v", got, err)
			}
		})
	}
}

func TestDevicePGSessionWaitsForMutationAndRollsBack(t *testing.T) {
	for _, operation := range []string{"maintenance", "delete", "move"} {
		t.Run(operation, func(t *testing.T) {
			f, _ := newDevicePGFixture(t)
			d := existingDevicePG(t, f, f.places[0])
			target := emptyDevicePGPlace(t, f, 20)
			gate := &devicePGPlaceGate{ZoneRepository: repository.NewZoneRepository(), locked: make(chan struct{}), release: make(chan struct{})}
			var once sync.Once
			release := func() { once.Do(func() { close(gate.release) }) }
			defer release()
			svc := NewDeviceUseCase(gate)
			changed, started := make(chan error, 1), make(chan error, 1)
			go func() { changed <- devicePGOperation(f, svc, operation, d.DeviceID, target) }()
			waitPlacePGSignal(t, f.ctx, gate.locked)
			go func() { _, err := f.start("cash", "", 0); started <- err }()
			waitPlacePGBlockedRequest(t, f)
			release()
			if err := waitPlacePGResult(t, f.ctx, changed); err != nil {
				t.Fatal(err)
			}
			if err := waitPlacePGResult(t, f.ctx, started); !errors.Is(err, ErrPlaceNotFound) {
				t.Fatalf("session must reject unavailable device: %v", err)
			}
			f.assertState("0.00", 0, 0, 0, 0)
		})
	}
}

func TestDevicePGMutationsAndReservationsSerializeBothWays(t *testing.T) {
	for _, deviceFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("device-first=%v", deviceFirst), func(t *testing.T) {
			f, realSvc := newDevicePGFixture(t)
			d := existingDevicePG(t, f, f.places[0])
			if !deviceFirst {
				tx, err := f.pool.Begin(f.ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback(f.ctx)
				if _, err := tx.Exec(f.ctx, "INSERT INTO reservations(user_id,place_id,starts_at,ends_at,status) VALUES ($1,$2,CURRENT_TIMESTAMP+INTERVAL '1 hour',CURRENT_TIMESTAMP+INTERVAL '2 hours','pending')", f.userID, d.PlaceID); err != nil {
					t.Fatal(err)
				}
				changed := make(chan error, 1)
				go func() { changed <- devicePGOperation(f, realSvc, "maintenance", d.DeviceID, 0) }()
				waitPlacePGBlockedRequest(t, f)
				if err := tx.Commit(f.ctx); err != nil {
					t.Fatal(err)
				}
				if err := waitPlacePGResult(t, f.ctx, changed); !errors.Is(err, ErrDeviceStateConflict) {
					t.Fatalf("must see committed booking: %v", err)
				}
				return
			}
			gate := &devicePGPlaceGate{ZoneRepository: repository.NewZoneRepository(), locked: make(chan struct{}), release: make(chan struct{})}
			var once sync.Once
			release := func() { once.Do(func() { close(gate.release) }) }
			defer release()
			changed, booked := make(chan error, 1), make(chan error, 1)
			go func() { changed <- devicePGOperation(f, NewDeviceUseCase(gate), "maintenance", d.DeviceID, 0) }()
			waitPlacePGSignal(t, f.ctx, gate.locked)
			go func() {
				_, err := f.pool.Exec(f.ctx, "INSERT INTO reservations(user_id,place_id,starts_at,ends_at,status) VALUES ($1,$2,CURRENT_TIMESTAMP+INTERVAL '1 hour',CURRENT_TIMESTAMP+INTERVAL '2 hours','confirmed')", f.userID, d.PlaceID)
				booked <- err
			}()
			waitPlacePGBlockedRequest(t, f)
			release()
			if err := waitPlacePGResult(t, f.ctx, changed); err != nil {
				t.Fatal(err)
			}
			var pgErr *pgconn.PgError
			if err := waitPlacePGResult(t, f.ctx, booked); !errors.As(err, &pgErr) || pgErr.Code != "23514" {
				t.Fatalf("booking must reject non-working device: %v", err)
			}
			var count int
			if err := f.pool.QueryRow(f.ctx, "SELECT COUNT(*) FROM reservations").Scan(&count); err != nil || count != 0 {
				t.Fatalf("failed booking left rows: %d %v", count, err)
			}
		})
	}
}

func TestDevicePGStalePlaceSnapshotsConflictInsteadOfLockingOutOfOrder(t *testing.T) {
	for _, deleting := range []bool{false, true} {
		t.Run(fmt.Sprintf("delete=%v", deleting), func(t *testing.T) {
			f, svc := newDevicePGFixture(t)
			d := existingDevicePG(t, f, f.places[0])
			target := emptyDevicePGPlace(t, f, 20)
			gate := &devicePGSnapshotGate{ZoneRepository: repository.NewZoneRepository(), read: make(chan struct{}), release: make(chan struct{})}
			var once sync.Once
			release := func() { once.Do(func() { close(gate.release) }) }
			defer release()
			stale := make(chan error, 1)
			go func() {
				guarded := NewDeviceUseCase(gate)
				if deleting {
					stale <- guarded.DeleteDevice(f.ctx, f.db, d.DeviceID)
					return
				}
				_, err := guarded.UpdateDevice(f.ctx, f.db, d.DeviceID, UpdateDeviceInput{CPU: deviceText("stale CPU")})
				stale <- err
			}()
			waitPlacePGSignal(t, f.ctx, gate.read)
			if _, err := svc.UpdateDevice(f.ctx, f.db, d.DeviceID, UpdateDeviceInput{PlaceID: &target}); err != nil {
				t.Fatal(err)
			}
			release()
			if err := waitPlacePGResult(t, f.ctx, stale); !errors.Is(err, ErrDeviceStateConflict) {
				t.Fatalf("stale snapshot must return409 conflict: %v", err)
			}
			stored, err := svc.GetDevice(f.ctx, f.db, d.DeviceID)
			if err != nil || stored.PlaceID != target || stored.CPU == "stale CPU" {
				t.Fatalf("stale request changed device: %+v %v", stored, err)
			}
		})
	}
}

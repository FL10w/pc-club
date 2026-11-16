//go:build integration

package service

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5/pgconn"
)

func newPlacePGFixture(t *testing.T) (*sessionPGFixture, PlaceUseCase) {
	t.Helper()
	f := newSessionPGFixture(t, "75", "0")
	return f, NewPlaceUseCase(repository.NewZoneRepository())
}

func createPlacePG(t *testing.T, f *sessionPGFixture, svc PlaceUseCase, zoneID int64, number int) *model.Place {
	t.Helper()
	place, err := svc.CreatePlace(f.ctx, f.db, CreatePlaceInput{ZoneID: zoneID, PlaceNumber: number})
	if err != nil {
		t.Fatal(err)
	}
	return place
}

func TestPlacePGCRUDFiltersPaginationAndTimestamps(t *testing.T) {
	f, svc := newPlacePGFixture(t)
	zoneID := f.insertID("INSERT INTO zones(name) VALUES ('A03 isolated zone') RETURNING zone_id")
	empty, err := svc.ListPlaces(f.ctx, f.db, PlaceFilter{Limit: 50, ZoneID: &zoneID})
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty zone: %#v %v", empty, err)
	}
	first := createPlacePG(t, f, svc, zoneID, 1)
	second, err := svc.CreatePlace(f.ctx, f.db, CreatePlaceInput{ZoneID: zoneID, PlaceNumber: 2, Status: placeStatus("maintenance")})
	if err != nil || first.PlaceID <= 0 || first.Status != "active" || first.CreatedAt.IsZero() || !first.UpdatedAt.Valid || second.Status != "maintenance" {
		t.Fatalf("create results: first=%+v second=%+v err=%v", first, second, err)
	}
	for _, page := range []struct {
		offset int
		want   int64
	}{{0, first.PlaceID}, {1, second.PlaceID}} {
		got, err := svc.ListPlaces(f.ctx, f.db, PlaceFilter{Limit: 1, Offset: page.offset, ZoneID: &zoneID})
		if err != nil || len(got) != 1 || got[0].PlaceID != page.want {
			t.Fatalf("page %+v: %+v %v", page, got, err)
		}
	}
	filtered, err := svc.ListPlaces(f.ctx, f.db, PlaceFilter{Limit: 50, ZoneID: &zoneID, Status: placeStatus("maintenance")})
	if err != nil || len(filtered) != 1 || filtered[0].PlaceID != second.PlaceID {
		t.Fatalf("combined filter: %+v %v", filtered, err)
	}
	global, err := svc.ListPlaces(f.ctx, f.db, PlaceFilter{Limit: 100, Status: placeStatus("maintenance")})
	if err != nil || len(global) != 1 || global[0].PlaceID != second.PlaceID {
		t.Fatalf("status filter: %+v %v", global, err)
	}
	got, err := svc.GetPlace(f.ctx, f.db, first.PlaceID)
	if err != nil || got.PlaceNumber != 1 || got.ZoneID != zoneID {
		t.Fatalf("get: %+v %v", got, err)
	}
	updated, err := svc.UpdatePlace(f.ctx, f.db, first.PlaceID, UpdatePlaceInput{PlaceNumber: placeNumber(7)})
	if err != nil || updated.PlaceNumber != 7 || updated.Status != "active" || updated.ZoneID != zoneID || !updated.CreatedAt.Equal(first.CreatedAt) || !updated.UpdatedAt.Valid || !updated.UpdatedAt.Time.After(first.UpdatedAt.Time) {
		t.Fatalf("partial update/timestamp trigger: %+v %v", updated, err)
	}
	if err := svc.DeletePlace(f.ctx, f.db, first.PlaceID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GetPlace(f.ctx, f.db, first.PlaceID); !errors.Is(err, ErrPlaceNotFound) {
		t.Fatalf("deleted get: %v", err)
	}
	if err := svc.DeletePlace(f.ctx, f.db, first.PlaceID); !errors.Is(err, ErrPlaceNotFound) {
		t.Fatalf("repeated delete: %v", err)
	}
	if _, err := svc.CreatePlace(f.ctx, f.db, CreatePlaceInput{ZoneID: 999999, PlaceNumber: 1}); !errors.Is(err, ErrZoneNotFound) {
		t.Fatalf("missing create zone: %v", err)
	}
}

func TestPlacePGNumbersAreUniqueOnlyWithinTheirZoneAndFailuresRollBack(t *testing.T) {
	f, svc := newPlacePGFixture(t)
	zoneID := f.insertID("INSERT INTO zones(name) VALUES ('A03 second zone') RETURNING zone_id")
	first := createPlacePG(t, f, svc, f.zoneID, 20)
	second := createPlacePG(t, f, svc, zoneID, 20)
	if _, err := svc.CreatePlace(f.ctx, f.db, CreatePlaceInput{ZoneID: f.zoneID, PlaceNumber: 20}); !errors.Is(err, ErrPlaceNumberTaken) {
		t.Fatalf("duplicate create: %v", err)
	}
	if _, err := svc.UpdatePlace(f.ctx, f.db, second.PlaceID, UpdatePlaceInput{ZoneID: &f.zoneID, Status: placeStatus("maintenance")}); !errors.Is(err, ErrPlaceNumberTaken) {
		t.Fatalf("duplicate zone move: %v", err)
	}
	stored, err := svc.GetPlace(f.ctx, f.db, second.PlaceID)
	if err != nil || stored.ZoneID != zoneID || stored.Status != "active" {
		t.Fatalf("unique failure lost rollback: %+v %v", stored, err)
	}
	if _, err := svc.UpdatePlace(f.ctx, f.db, first.PlaceID, UpdatePlaceInput{PlaceNumber: placeNumber(1)}); !errors.Is(err, ErrPlaceNumberTaken) {
		t.Fatalf("duplicate number PATCH: %v", err)
	}
	if _, err := svc.UpdatePlace(f.ctx, f.db, second.PlaceID, UpdatePlaceInput{ZoneID: placeInt64(999999)}); !errors.Is(err, ErrZoneNotFound) {
		t.Fatalf("missing new zone: %v", err)
	}
	if got, err := svc.UpdatePlace(f.ctx, f.db, second.PlaceID, UpdatePlaceInput{PlaceNumber: placeNumber(2147483647), Status: placeStatus("retired")}); err != nil || got.PlaceNumber != 2147483647 || got.Status != "retired" {
		t.Fatalf("largest valid number: %+v %v", got, err)
	}
}

func TestPlacePGSessionAndReservationHistoryProtectsStateAndZone(t *testing.T) {
	f, svc := newPlacePGFixture(t)
	otherZone := f.insertID("INSERT INTO zones(name) VALUES ('A03 target') RETURNING zone_id")
	session, err := f.start("cash", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdatePlace(f.ctx, f.db, f.places[0], UpdatePlaceInput{Status: placeStatus("maintenance")}); !errors.Is(err, ErrPlaceStateConflict) {
		t.Fatalf("active session must block maintenance: %v", err)
	}
	if _, err := svc.UpdatePlace(f.ctx, f.db, f.places[0], UpdatePlaceInput{ZoneID: &otherZone}); !errors.Is(err, ErrPlaceHistoryConflict) {
		t.Fatalf("session history must block transfer: %v", err)
	}
	if _, err := svc.UpdatePlace(f.ctx, f.db, f.places[0], UpdatePlaceInput{PlaceNumber: placeNumber(100)}); err != nil {
		t.Fatalf("renumbering must preserve active status/session: %v", err)
	}
	if err := f.svc.CompleteSession(f.ctx, f.db, session.SessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdatePlace(f.ctx, f.db, f.places[0], UpdatePlaceInput{Status: placeStatus("maintenance")}); err != nil {
		t.Fatalf("completed session must allow maintenance: %v", err)
	}
	if _, err := svc.UpdatePlace(f.ctx, f.db, f.places[0], UpdatePlaceInput{ZoneID: &otherZone}); !errors.Is(err, ErrPlaceHistoryConflict) {
		t.Fatalf("completed session must still block transfer: %v", err)
	}
	for i, tc := range []struct {
		name, status, starts, ends string
		block                      bool
	}{
		{"pending future", "pending", "1 hour", "2 hours", true},
		{"confirmed future", "confirmed", "1 hour", "2 hours", true},
		{"confirmed ongoing", "confirmed", "-10 minutes", "10 minutes", true},
		{"cancelled future", "cancelled", "1 hour", "2 hours", false},
		{"expired pending", "pending", "-2 hours", "-1 hour", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := f.places[i+1]
			f.exec("INSERT INTO reservations(user_id,place_id,starts_at,ends_at,status) VALUES ($1,$2,CURRENT_TIMESTAMP+$3::interval,CURRENT_TIMESTAMP+$4::interval,$5)", f.userID, id, tc.starts, tc.ends, tc.status)
			_, err := svc.UpdatePlace(f.ctx, f.db, id, UpdatePlaceInput{Status: placeStatus("retired")})
			if tc.block && !errors.Is(err, ErrPlaceStateConflict) {
				t.Fatalf("live booking must block retirement: %v", err)
			}
			if !tc.block && err != nil {
				t.Fatalf("inactive/expired booking should permit retirement: %v", err)
			}
			if _, err := svc.UpdatePlace(f.ctx, f.db, id, UpdatePlaceInput{ZoneID: &otherZone}); !errors.Is(err, ErrPlaceHistoryConflict) {
				t.Fatalf("any reservation history must block transfer: %v", err)
			}
		})
	}
}

func TestPlacePGDeleteNeverCascadesToDevicesReservationsOrSessions(t *testing.T) {
	f, svc := newPlacePGFixture(t)
	for _, relation := range []string{"devices", "reservations", "sessions"} {
		t.Run(relation, func(t *testing.T) {
			place := createPlacePG(t, f, svc, f.zoneID, 20)
			switch relation {
			case "devices":
				f.exec("INSERT INTO devices(place_id,cpu,gpu,ram_gb) VALUES ($1,'test cpu','test gpu',16)", place.PlaceID)
			case "reservations":
				f.exec("INSERT INTO reservations(user_id,place_id,starts_at,ends_at,status) VALUES ($1,$2,CURRENT_TIMESTAMP+INTERVAL '1 hour',CURRENT_TIMESTAMP+INTERVAL '2 hours','cancelled')", f.userID, place.PlaceID)
			case "sessions":
				// Session start needs installed equipment; CRUD creation does not.
				f.exec("INSERT INTO devices(place_id,cpu,gpu,ram_gb) VALUES ($1,'test cpu','test gpu',16)", place.PlaceID)
				session, err := f.svc.StartSession(f.ctx, f.db, f.userID, place.PlaceID, f.tariff, 60, "", "cash")
				if err != nil {
					t.Fatal(err)
				}
				if err := f.svc.CompleteSession(f.ctx, f.db, session.SessionID); err != nil {
					t.Fatal(err)
				}
				// Isolate the sessions FK from the equipment FK.
				f.exec("DELETE FROM devices WHERE place_id=$1", place.PlaceID)
			}
			if err := svc.DeletePlace(f.ctx, f.db, place.PlaceID); !errors.Is(err, ErrPlaceHasRelations) {
				t.Fatalf("delete with %s: %v", relation, err)
			}
			var count int
			if err := f.pool.QueryRow(f.ctx, "SELECT COUNT(*) FROM "+relation+" WHERE place_id=$1", place.PlaceID).Scan(&count); err != nil || count != 1 {
				t.Fatalf("delete cascaded to %s: count=%d err=%v", relation, count, err)
			}
			if _, err := svc.GetPlace(f.ctx, f.db, place.PlaceID); err != nil {
				t.Fatalf("failed delete removed place: %v", err)
			}
			// Use a different valid number for the next subtest.
			if _, err := svc.UpdatePlace(f.ctx, f.db, place.PlaceID, UpdatePlaceInput{PlaceNumber: placeNumber(30 + int(place.PlaceID))}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPlacePGConcurrentCreatesAndPartialUpdates(t *testing.T) {
	f, svc := newPlacePGFixture(t)
	start := make(chan struct{})
	results := make(chan error, 4)
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := svc.CreatePlace(f.ctx, f.db, CreatePlaceInput{ZoneID: f.zoneID, PlaceNumber: 20})
			results <- err
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	successes, conflicts := 0, 0
	for err := range results {
		if err == nil {
			successes++
		} else if errors.Is(err, ErrPlaceNumberTaken) {
			conflicts++
		} else {
			t.Fatalf("unexpected concurrent create: %v", err)
		}
	}
	if successes != 1 || conflicts != 3 {
		t.Fatalf("create results: successes=%d conflicts=%d", successes, conflicts)
	}
	page, err := svc.ListPlaces(f.ctx, f.db, PlaceFilter{Limit: 100, ZoneID: &f.zoneID})
	if err != nil {
		t.Fatal(err)
	}
	id := page[len(page)-1].PlaceID
	start = make(chan struct{})
	updates := make(chan error, 2)
	for _, input := range []UpdatePlaceInput{{PlaceNumber: placeNumber(21)}, {Status: placeStatus("maintenance")}} {
		wg.Add(1)
		go func(input UpdatePlaceInput) {
			defer wg.Done()
			<-start
			_, err := svc.UpdatePlace(f.ctx, f.db, id, input)
			updates <- err
		}(input)
	}
	close(start)
	wg.Wait()
	close(updates)
	for err := range updates {
		if err != nil {
			t.Fatal(err)
		}
	}
	got, err := svc.GetPlace(f.ctx, f.db, id)
	if err != nil || got.PlaceNumber != 21 || got.Status != "maintenance" {
		t.Fatalf("lost concurrent fields: %+v %v", got, err)
	}
}

// Gates hold real row locks, not a mock lock. PostgreSQL's activity view proves
// the competing request actually waits before the first transaction continues.
type placePGLockGate struct {
	repository.ZoneRepository
	locked, release chan struct{}
}

func (g *placePGLockGate) GetPlaceByIDForUpdate(ctx context.Context, db database.DB, id int64) (*model.Place, error) {
	place, err := g.ZoneRepository.GetPlaceByIDForUpdate(ctx, db, id)
	if err != nil {
		return nil, err
	}
	close(g.locked)
	select {
	case <-g.release:
		return place, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type placePGSessionGate struct {
	repository.SessionRepository
	inserted, release chan struct{}
}

func (g *placePGSessionGate) StartSession(ctx context.Context, db database.DB, s *model.Session) (int64, error) {
	id, err := g.SessionRepository.StartSession(ctx, db, s)
	if err != nil {
		return 0, err
	}
	close(g.inserted)
	select {
	case <-g.release:
		return id, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

func waitPlacePGSignal(t *testing.T, ctx context.Context, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for row lock gate")
	}
}

func waitPlacePGResult(t *testing.T, ctx context.Context, result <-chan error) error {
	t.Helper()
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for competing operation")
	}
	return nil
}

func waitPlacePGBlockedRequest(t *testing.T, f *sessionPGFixture) {
	t.Helper()
	ctx, cancel := context.WithTimeout(f.ctx, 5*time.Second)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var blocked bool
		if err := f.pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE datname=current_database() AND pid<>pg_backend_pid() AND wait_event_type='Lock')").Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("competing request never waited on the place row lock")
		case <-ticker.C:
		}
	}
}

func TestPlacePGMaintenanceWaitsForSessionAndThenConflicts(t *testing.T) {
	f, svc := newPlacePGFixture(t)
	gate := &placePGSessionGate{SessionRepository: repository.NewSessionRepository(), inserted: make(chan struct{}), release: make(chan struct{})}
	var once sync.Once
	release := func() { once.Do(func() { close(gate.release) }) }
	defer release()
	sessions := NewSessionUseCase(gate, repository.NewUserRepository(), repository.NewTariffRepository(), repository.NewZoneRepository(), repository.NewMoneyRepository(), repository.NewAuditRepository())
	started, patched := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := sessions.StartSession(f.ctx, f.db, f.userID, f.places[0], f.tariff, 60, "", "cash")
		started <- err
	}()
	waitPlacePGSignal(t, f.ctx, gate.inserted)
	go func() {
		_, err := svc.UpdatePlace(f.ctx, f.db, f.places[0], UpdatePlaceInput{Status: placeStatus("maintenance")})
		patched <- err
	}()
	waitPlacePGBlockedRequest(t, f)
	release()
	if err := waitPlacePGResult(t, f.ctx, started); err != nil {
		t.Fatalf("session: %v", err)
	}
	if err := waitPlacePGResult(t, f.ctx, patched); !errors.Is(err, ErrPlaceStateConflict) {
		t.Fatalf("maintenance must see committed session: %v", err)
	}
	place, err := svc.GetPlace(f.ctx, f.db, f.places[0])
	if err != nil || place.Status != "active" {
		t.Fatalf("conflicting PATCH changed place: %+v %v", place, err)
	}
}

func TestPlacePGSessionWaitsForMaintenanceAndRollsBack(t *testing.T) {
	f, _ := newPlacePGFixture(t)
	gate := &placePGLockGate{ZoneRepository: repository.NewZoneRepository(), locked: make(chan struct{}), release: make(chan struct{})}
	var once sync.Once
	release := func() { once.Do(func() { close(gate.release) }) }
	defer release()
	svc := NewPlaceUseCase(gate)
	patched, started := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := svc.UpdatePlace(f.ctx, f.db, f.places[0], UpdatePlaceInput{Status: placeStatus("maintenance")})
		patched <- err
	}()
	waitPlacePGSignal(t, f.ctx, gate.locked)
	go func() { _, err := f.start("cash", "", 0); started <- err }()
	waitPlacePGBlockedRequest(t, f)
	release()
	if err := waitPlacePGResult(t, f.ctx, patched); err != nil {
		t.Fatalf("maintenance: %v", err)
	}
	if err := waitPlacePGResult(t, f.ctx, started); !errors.Is(err, ErrPlaceNotFound) {
		t.Fatalf("session must reject newly inactive place: %v", err)
	}
	var count int
	if err := f.pool.QueryRow(f.ctx, "SELECT (SELECT COUNT(*) FROM sessions)+(SELECT COUNT(*) FROM payments)").Scan(&count); err != nil || count != 0 {
		t.Fatalf("failed session left writes: count=%d err=%v", count, err)
	}
}

func TestPlacePGMaintenanceWaitsForReservationAndThenConflicts(t *testing.T) {
	f, svc := newPlacePGFixture(t)
	tx, err := f.pool.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(f.ctx)
	if _, err := tx.Exec(f.ctx, "INSERT INTO reservations(user_id,place_id,starts_at,ends_at,status) VALUES ($1,$2,CURRENT_TIMESTAMP+INTERVAL '1 hour',CURRENT_TIMESTAMP+INTERVAL '2 hours','pending')", f.userID, f.places[0]); err != nil {
		t.Fatal(err)
	}
	patched := make(chan error, 1)
	go func() {
		_, err := svc.UpdatePlace(f.ctx, f.db, f.places[0], UpdatePlaceInput{Status: placeStatus("maintenance")})
		patched <- err
	}()
	waitPlacePGBlockedRequest(t, f)
	if err := tx.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := waitPlacePGResult(t, f.ctx, patched); !errors.Is(err, ErrPlaceStateConflict) {
		t.Fatalf("maintenance must see committed reservation: %v", err)
	}
}

func TestPlacePGReservationWaitsForMaintenanceAndRollsBack(t *testing.T) {
	f, _ := newPlacePGFixture(t)
	gate := &placePGLockGate{ZoneRepository: repository.NewZoneRepository(), locked: make(chan struct{}), release: make(chan struct{})}
	var once sync.Once
	release := func() { once.Do(func() { close(gate.release) }) }
	defer release()
	svc := NewPlaceUseCase(gate)
	patched, reserved := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := svc.UpdatePlace(f.ctx, f.db, f.places[0], UpdatePlaceInput{Status: placeStatus("maintenance")})
		patched <- err
	}()
	waitPlacePGSignal(t, f.ctx, gate.locked)
	go func() {
		_, err := f.pool.Exec(f.ctx, "INSERT INTO reservations(user_id,place_id,starts_at,ends_at,status) VALUES ($1,$2,CURRENT_TIMESTAMP+INTERVAL '1 hour',CURRENT_TIMESTAMP+INTERVAL '2 hours','confirmed')", f.userID, f.places[0])
		reserved <- err
	}()
	waitPlacePGBlockedRequest(t, f)
	release()
	if err := waitPlacePGResult(t, f.ctx, patched); err != nil {
		t.Fatalf("maintenance: %v", err)
	}
	var pgErr *pgconn.PgError
	if err := waitPlacePGResult(t, f.ctx, reserved); !errors.As(err, &pgErr) || pgErr.Code != "23514" {
		t.Fatalf("reservation must reject newly inactive place: %v", err)
	}
	var count int
	if err := f.pool.QueryRow(f.ctx, "SELECT COUNT(*) FROM reservations").Scan(&count); err != nil || count != 0 {
		t.Fatalf("failed reservation left writes: count=%d err=%v", count, err)
	}
}

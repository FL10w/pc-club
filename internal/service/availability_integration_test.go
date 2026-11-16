//go:build integration

package service

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
	"time"

	"myproject/internal/model"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5"
)

func newAvailabilityPGFixture(t *testing.T) (*sessionPGFixture, AvailabilityUseCase) {
	t.Helper()
	f := newSessionPGFixture(t, "75", "0")
	return f, NewAvailabilityUseCase(repository.NewAvailabilityRepository(), repository.NewZoneRepository(), time.Now)
}

func availabilityPGTimes(t *testing.T, f *sessionPGFixture) (time.Time, time.Time) {
	t.Helper()
	var now time.Time
	if err := f.pool.QueryRow(f.ctx, "SELECT statement_timestamp()").Scan(&now); err != nil {
		t.Fatal(err)
	}
	return now.Add(24 * time.Hour).Truncate(time.Second), now.Add(25 * time.Hour).Truncate(time.Second)
}

func availabilityPGPlace(t *testing.T, f *sessionPGFixture, zoneID int64, number int, placeStatus, deviceStatus string) int64 {
	t.Helper()
	id := f.insertID("INSERT INTO places(zone_id,place_number,status) VALUES ($1,$2,$3) RETURNING place_id", zoneID, number, placeStatus)
	if deviceStatus != "" {
		f.exec("INSERT INTO devices(place_id,cpu,gpu,ram_gb,status) VALUES ($1,'A06 CPU','A06 GPU',32,$2)", id, deviceStatus)
	}
	return id
}

func availabilityPGSearch(t *testing.T, f *sessionPGFixture, svc AvailabilityUseCase, from, to time.Time, zoneID *int64) []model.AvailablePlace {
	t.Helper()
	result, err := svc.FindAvailablePlaces(f.ctx, f.db, AvailabilityFilter{StartsAt: from, EndsAt: to, ZoneID: zoneID, Limit: 100})
	if err != nil || result == nil || result.Places == nil {
		t.Fatalf("availability result=%+v err=%v", result, err)
	}
	return result.Places
}

func availabilityPGContains(places []model.AvailablePlace, id int64) bool {
	for _, place := range places {
		if place.PlaceID == id {
			return true
		}
	}
	return false
}

func TestAvailabilityPGOperationalStatesAndProjection(t *testing.T) {
	f, svc := newAvailabilityPGFixture(t)
	from, to := availabilityPGTimes(t, f)
	for number, tc := range []struct {
		place, device string
		want          bool
	}{
		{"active", "working", true}, {"maintenance", "working", false}, {"retired", "working", false},
		{"active", "", false}, {"active", "maintenance", false}, {"active", "retired", false},
	} {
		id := availabilityPGPlace(t, f, f.zoneID, 20+number, tc.place, tc.device)
		places := availabilityPGSearch(t, f, svc, from, to, &f.zoneID)
		if availabilityPGContains(places, id) != tc.want {
			t.Fatalf("place=%s device=%s result=%+v", tc.place, tc.device, places)
		}
		if tc.want {
			for _, place := range places {
				if place.PlaceID == id && (place.ZoneID != f.zoneID || place.ZoneName != "B04 zone" || place.PlaceNumber != 20+number || place.DeviceID <= 0 || place.CPU != "A06 CPU" || place.GPU != "A06 GPU" || place.RamGB != 32) {
					t.Fatalf("incorrect projection: %+v", place)
				}
			}
		}
	}
	inactive := f.insertID("INSERT INTO zones(name,is_active) VALUES ('A06 inactive',false) RETURNING zone_id")
	id := availabilityPGPlace(t, f, inactive, 1, "active", "working")
	if got := availabilityPGSearch(t, f, svc, from, to, &inactive); len(got) != 0 {
		t.Fatalf("inactive zone: %+v", got)
	}
	if got := availabilityPGSearch(t, f, svc, from, to, nil); availabilityPGContains(got, id) {
		t.Fatal("inactive zone included without a filter")
	}
}

func TestAvailabilityPGReservationOverlapsHalfOpenBoundariesAndStatuses(t *testing.T) {
	f, svc := newAvailabilityPGFixture(t)
	from, to := availabilityPGTimes(t, f)
	for number, tc := range []struct {
		name, status string
		start, end   time.Duration
		blocked      bool
	}{
		{"equal", "confirmed", 0, time.Hour, true},
		{"starts inside", "confirmed", 30 * time.Minute, 90 * time.Minute, true},
		{"ends inside", "confirmed", -30 * time.Minute, 30 * time.Minute, true},
		{"covers query", "confirmed", -30 * time.Minute, 90 * time.Minute, true},
		{"inside query", "confirmed", 15 * time.Minute, 45 * time.Minute, true},
		{"ends on start", "confirmed", -time.Hour, 0, false},
		{"starts on end", "confirmed", time.Hour, 2 * time.Hour, false},
		{"before query", "confirmed", -2 * time.Hour, -time.Hour, false},
		{"after query", "confirmed", 2 * time.Hour, 3 * time.Hour, false},
		{"cancelled", "cancelled", 0, time.Hour, false},
		{"completed", "completed", 0, time.Hour, false},
		{"no show", "no_show", 0, time.Hour, false},
		{"pending", "pending", 0, time.Hour, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := availabilityPGPlace(t, f, f.zoneID, 20+number, "active", "working")
			f.exec("INSERT INTO reservations(user_id,place_id,starts_at,ends_at,status) VALUES ($1,$2,$3,$4,$5)", f.userID, id, from.Add(tc.start), from.Add(tc.end), tc.status)
			got := availabilityPGSearch(t, f, svc, from, to, &f.zoneID)
			if availabilityPGContains(got, id) == tc.blocked {
				t.Fatalf("reservation status=%s %s..%s returned=%v", tc.status, tc.start, tc.end, availabilityPGContains(got, id))
			}
		})
	}
}

// Each session has a real succeeded payment and a correct tariff snapshot.
// Its immutable timestamps are set during INSERT, never patched afterwards.
func availabilityPGSession(t *testing.T, f *sessionPGFixture, placeID int64, started time.Time, duration int, status string) int64 {
	t.Helper()
	var zoneID int64
	if err := f.pool.QueryRow(f.ctx, "SELECT zone_id FROM places WHERE place_id=$1", placeID).Scan(&zoneID); err != nil {
		t.Fatal(err)
	}
	user := f.insertID("INSERT INTO users(username,email,password_hash) VALUES ($1,$2,'unused') RETURNING user_id", fmt.Sprintf("a06-user-%d", placeID), fmt.Sprintf("a06-%d@example.test", placeID))
	tariff := f.insertID("INSERT INTO tariffs(zone_id,name,duration_minutes,price) VALUES ($1,$2,$3,75) RETURNING tariff_id", zoneID, fmt.Sprintf("A06 tariff %d", placeID), duration)
	tx, err := f.pool.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(f.ctx)
	var id int64
	err = tx.QueryRow(f.ctx, `INSERT INTO sessions(user_id,place_id,tariff_id,duration_minutes,started_at,planned_end_at,base_price,discount_amount,total_price) VALUES ($1,$2,$3,$4,$5,$6,75,0,75) RETURNING session_id`, user, placeID, tariff, duration, started, started.Add(time.Duration(duration)*time.Minute)).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(f.ctx, "INSERT INTO payments(user_id,session_id,amount,purpose,method,status,paid_at) VALUES ($1,$2,75,'session','cash','succeeded',CURRENT_TIMESTAMP)", user, id); err != nil {
		t.Fatal(err)
	}
	if status != "active" {
		if _, err = tx.Exec(f.ctx, "UPDATE sessions SET status=$2,ended_at=$3 WHERE session_id=$1", id, status, started.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	if err = tx.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestAvailabilityPGActiveSessionIntervalsAndNonblockingHistory(t *testing.T) {
	f, svc := newAvailabilityPGFixture(t)
	var now time.Time
	if err := f.pool.QueryRow(f.ctx, "SELECT statement_timestamp()").Scan(&now); err != nil {
		t.Fatal(err)
	}
	now = now.Truncate(time.Second)
	from, to := now.Add(30*time.Minute), now.Add(90*time.Minute)
	for number, tc := range []struct {
		name, status string
		started      time.Time
		duration     int
		blocked      bool
	}{
		{"partial active", "active", now.Add(-15 * time.Minute), 60, true},
		{"covering active", "active", now.Add(-15 * time.Minute), 120, true},
		{"ends on start", "active", now.Add(-30 * time.Minute), 60, false},
		{"completed", "completed", now.Add(-15 * time.Minute), 120, false},
		{"cancelled", "cancelled", now.Add(-15 * time.Minute), 120, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			place := availabilityPGPlace(t, f, f.zoneID, 20+number, "active", "working")
			availabilityPGSession(t, f, place, tc.started, tc.duration, tc.status)
			got := availabilityPGSearch(t, f, svc, from, to, &f.zoneID)
			if availabilityPGContains(got, place) == tc.blocked {
				t.Fatalf("session status=%s returned=%v", tc.status, availabilityPGContains(got, place))
			}
		})
	}
}

func TestAvailabilityPGOverdueActiveSessionRemainsUnavailableUntilCompleted(t *testing.T) {
	f, svc := newAvailabilityPGFixture(t)
	var now time.Time
	if err := f.pool.QueryRow(f.ctx, "SELECT statement_timestamp()").Scan(&now); err != nil {
		t.Fatal(err)
	}
	place := availabilityPGPlace(t, f, f.zoneID, 20, "active", "working")
	from, to := now.Add(time.Minute), now.Add(time.Hour)
	// This booking already exists when the session becomes overdue. A07 rejects
	// new bookings on an overdue occupied place, while preserving earlier ones.
	f.exec("INSERT INTO reservations(user_id,place_id,starts_at,ends_at,status) VALUES ($1,$2,$3,$4,'confirmed')", f.userID, place, from.Add(2*time.Hour), to.Add(2*time.Hour))
	session := availabilityPGSession(t, f, place, now.Add(-2*time.Hour).Truncate(time.Microsecond), 60, "active")
	if got := availabilityPGSearch(t, f, svc, from, to, &f.zoneID); availabilityPGContains(got, place) {
		t.Fatal("overdue physically occupied place returned for an imminent interval")
	}
	if got := availabilityPGSearch(t, f, svc, from.Add(24*time.Hour), to.Add(24*time.Hour), &f.zoneID); availabilityPGContains(got, place) {
		t.Fatal("overdue place must conservatively remain unavailable for future searches")
	}
	if err := f.svc.CompleteSession(f.ctx, f.db, session); err != nil {
		t.Fatal(err)
	}
	if got := availabilityPGSearch(t, f, svc, from, to, &f.zoneID); !availabilityPGContains(got, place) {
		t.Fatal("completed overdue session still blocks an unrelated interval")
	}
	if got := availabilityPGSearch(t, f, svc, from.Add(2*time.Hour), to.Add(2*time.Hour), &f.zoneID); availabilityPGContains(got, place) {
		t.Fatal("existing future reservation disappeared from availability checks")
	}
	var status string
	if err := f.pool.QueryRow(f.ctx, "SELECT status FROM reservations WHERE place_id=$1", place).Scan(&status); err != nil || status != "confirmed" {
		t.Fatalf("search changed the future booking: %s %v", status, err)
	}
}

func TestAvailabilityPGZoneFilteringPaginationAndStableOrder(t *testing.T) {
	f, svc := newAvailabilityPGFixture(t)
	from, to := availabilityPGTimes(t, f)
	zone := f.insertID("INSERT INTO zones(name) VALUES ('A06 second zone') RETURNING zone_id")
	first := availabilityPGPlace(t, f, zone, 9, "active", "working")
	second := availabilityPGPlace(t, f, zone, 1, "active", "working")
	for offset, want := range []int64{first, second} {
		result, err := svc.FindAvailablePlaces(f.ctx, f.db, AvailabilityFilter{StartsAt: from, EndsAt: to, ZoneID: &zone, Limit: 1, Offset: offset})
		if err != nil || len(result.Places) != 1 || result.Places[0].PlaceID != want {
			t.Fatalf("page %d result=%+v err=%v", offset, result, err)
		}
	}
	all := availabilityPGSearch(t, f, svc, from, to, nil)
	for i := 1; i < len(all); i++ {
		if all[i-1].PlaceID >= all[i].PlaceID {
			t.Fatalf("unstable order: %+v", all)
		}
	}
	result, err := svc.FindAvailablePlaces(f.ctx, f.db, AvailabilityFilter{StartsAt: from, EndsAt: to, ZoneID: &zone, Limit: 50, Offset: 100})
	if err != nil || result.Places == nil || len(result.Places) != 0 {
		t.Fatalf("empty page: %+v %v", result, err)
	}
	missing := int64(999999)
	if _, err := svc.FindAvailablePlaces(f.ctx, f.db, AvailabilityFilter{StartsAt: from, EndsAt: to, ZoneID: &missing, Limit: 50}); err != ErrZoneNotFound {
		t.Fatalf("missing zone should be404: %v", err)
	}
}

func availabilityPGSnapshot(t *testing.T, f *sessionPGFixture) map[string]string {
	t.Helper()
	state := make(map[string]string)
	for _, table := range []string{"zones", "places", "devices", "reservations", "sessions", "payments", "balance_transactions", "audit_log"} {
		var data string
		// Table names are fixed test constants, never request input.
		query := "SELECT COALESCE(jsonb_agg(to_jsonb(t) ORDER BY to_jsonb(t)::text),'[]'::jsonb)::text FROM public." + table + " AS t"
		if err := f.pool.QueryRow(f.ctx, query).Scan(&data); err != nil {
			t.Fatal(err)
		}
		state[table] = data
	}
	return state
}

func TestAvailabilityPGSearchIsReadOnlyAndDoesNotReserve(t *testing.T) {
	f, svc := newAvailabilityPGFixture(t)
	from, to := availabilityPGTimes(t, f)
	before := availabilityPGSnapshot(t, f)
	tx, err := f.pool.BeginTx(f.ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(f.ctx)
	first, err := svc.FindAvailablePlaces(f.ctx, tx, AvailabilityFilter{StartsAt: from, EndsAt: to, ZoneID: &f.zoneID, Limit: 50})
	if err != nil {
		t.Fatalf("search should work in a read-only transaction without row locks: %v", err)
	}
	second := availabilityPGSearch(t, f, svc, from, to, &f.zoneID)
	if !reflect.DeepEqual(first.Places, second) || len(second) != 10 {
		t.Fatalf("search reserved or changed places: first=%+v second=%+v", first.Places, second)
	}
	if after := availabilityPGSnapshot(t, f); !reflect.DeepEqual(before, after) {
		t.Fatal("availability modified persisted project data")
	}
}

func TestAvailabilityPGMigrationIsRepeatableAndLegacyHelperMatches(t *testing.T) {
	f, svc := newAvailabilityPGFixture(t)
	from, to := availabilityPGTimes(t, f)
	script, err := os.ReadFile(filepath.Join("..", "..", "SQL_Scripts", "a06_availability.sql"))
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := f.pool.Exec(f.ctx, string(script), pgx.QueryExecModeSimpleProtocol); err != nil {
			t.Fatal(err)
		}
	}
	actual := availabilityPGSearch(t, f, svc, from, to, &f.zoneID)
	want := make([]int64, 0, len(actual))
	for _, place := range actual {
		want = append(want, place.PlaceID)
	}
	var legacy []int64
	if err := f.pool.QueryRow(f.ctx, "SELECT ARRAY(SELECT place_id FROM public.get_available_places($1,$2,$3) ORDER BY place_id)", from, to, f.zoneID).Scan(&legacy); err != nil {
		t.Fatal(err)
	}
	sort.Slice(want, func(i, j int) bool { return want[i] < want[j] })
	if !reflect.DeepEqual(want, legacy) {
		t.Fatalf("legacy helper differs: legacy=%v canonical=%v", legacy, want)
	}
	for _, end := range []time.Time{from, from.Add(-time.Minute)} {
		if _, err := f.pool.Exec(f.ctx, "SELECT * FROM public.get_available_places($1,$2,NULL)", from, end); err == nil {
			t.Fatal("legacy helper stopped rejecting invalid intervals")
		}
	}
}

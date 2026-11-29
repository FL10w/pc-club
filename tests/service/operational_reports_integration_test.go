//go:build integration

package service_test

import (
	"testing"
	"time"

	"myproject/internal/model"
	"myproject/internal/repository"
	"myproject/internal/service"

	"github.com/jackc/pgx/v5"
)

func operationalReportSession(t *testing.T, f *sessionPGFixture, user, place, tariff int64, started time.Time, status string, actualMinutes int) int64 {
	t.Helper()
	tx, err := f.pool.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(f.ctx)
	var ended any
	if status != "active" {
		ended = started.Add(time.Duration(actualMinutes) * time.Minute)
	}
	var id int64
	var amount string
	if err := tx.QueryRow(f.ctx, `INSERT INTO sessions(user_id,place_id,tariff_id,duration_minutes,started_at,planned_end_at,ended_at,base_price,discount_amount,total_price,status)
        SELECT $1,$2,tariff_id,duration_minutes,$4::timestamptz,$4::timestamptz+make_interval(mins=>duration_minutes),$5,price,0,price,$6 FROM tariffs WHERE tariff_id=$3 RETURNING session_id,total_price::text`, user, place, tariff, started, ended, status).Scan(&id, &amount); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(f.ctx, `INSERT INTO payments(user_id,session_id,amount,purpose,method,status,paid_at) VALUES($1,$2,$3,'session','cash','succeeded',$4)`, user, id, amount, started); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	return id
}

func operationalReportFixture(t *testing.T) (*sessionPGFixture, *service.ReportService) {
	t.Helper()
	f := newSessionPGFixture(t, "100", "0")
	return f, service.NewReportService(repository.NewReportRepository())
}

func TestOperationalReportPGZoneUtilizationKnownUnionAndBoundaries(t *testing.T) {
	f, svc := operationalReportFixture(t)
	from := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
	to := from.Add(2 * time.Hour)
	operationalReportSession(t, f, f.userID, f.places[0], f.tariff, from, "completed", 60)
	operationalReportSession(t, f, f.userID, f.places[0], f.tariff, from.Add(30*time.Minute), "completed", 60)
	operationalReportSession(t, f, f.userID, f.places[1], f.tariff, from.Add(30*time.Minute), "cancelled", 15)
	operationalReportSession(t, f, f.userID, f.places[2], f.tariff, from.Add(time.Hour), "active", 0)
	// Half-open boundaries: these do not occupy any time inside [from,to).
	operationalReportSession(t, f, f.userID, f.places[3], f.tariff, from.Add(-time.Hour), "completed", 60)
	operationalReportSession(t, f, f.userID, f.places[4], f.tariff, to, "completed", 60)
	emptyZone := f.insertID("INSERT INTO zones(name) VALUES('Report empty') RETURNING zone_id")
	rows, err := svc.ZoneUtilization(f.ctx, f.db, model.ReportFilter{From: from, To: to, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("zone rows=%+v", rows)
	}
	first := rows[0]
	if first.ZoneID != f.zoneID || first.PlaceCount != 10 || first.SessionCount != 4 || first.OccupiedMinutes != 165 || first.CapacityMinutes != 1200 || first.UtilizationPercent == nil || *first.UtilizationPercent != 13.75 {
		t.Fatalf("wrong known utilization: %+v", first)
	}
	if rows[1].ZoneID != emptyZone || rows[1].PlaceCount != 0 || rows[1].UtilizationPercent != nil {
		t.Fatalf("zero capacity must be null: %+v", rows[1])
	}
	// A second zero-capacity zone ties on rank; pagination must break the tie by ID.
	f.insertID("INSERT INTO zones(name) VALUES('Report empty 2') RETURNING zone_id")
	page, err := svc.ZoneUtilization(f.ctx, f.db, model.ReportFilter{From: from, To: to, Limit: 1, Offset: 1})
	if err != nil || len(page) != 1 || page[0].ZoneID != emptyZone || page[0].Rank != 2 {
		t.Fatalf("report pagination=%+v %v", page, err)
	}
}

func TestOperationalReportPGReservationCohortTrendKnownValues(t *testing.T) {
	f, svc := operationalReportFixture(t)
	from := time.Date(2026, 9, 30, 21, 0, 0, 0, time.UTC)
	to := from.Add(3 * 24 * time.Hour)
	for i, status := range []string{"confirmed", "cancelled", "completed", "no_show", "pending"} {
		created := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
		starts := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
		if i >= 2 {
			created = created.Add(2 * 24 * time.Hour)
			starts = starts.Add(24 * time.Hour)
		}
		f.exec(`INSERT INTO reservations(user_id,place_id,starts_at,ends_at,status,created_at) VALUES($1,$2,$3,$4,$5,$6)`, f.userID, f.places[i], starts, starts.Add(time.Hour), status, created)
	}
	rows, err := svc.ReservationTrends(f.ctx, f.db, model.ReportFilter{From: from, To: to, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("expected all three Moscow calendar days: %+v", rows)
	}
	third, second, first := rows[0], rows[1], rows[2]
	if third.Day != "2026-10-03" || third.Total != 3 || third.Completed != 1 || third.NoShow != 1 || third.Pending != 1 || third.PreviousDayTotal == nil || *third.PreviousDayTotal != 0 || third.DayChange == nil || *third.DayChange != 3 || third.Rolling7DayAverage != 1.67 || third.AverageLeadMinutes == nil || *third.AverageLeadMinutes != 4500 {
		t.Fatalf("day3 wrong: %+v", third)
	}
	if second.Day != "2026-10-02" || second.Total != 0 || second.AverageLeadMinutes != nil || second.Rolling7DayAverage != 1 || second.DayChange == nil || *second.DayChange != -2 {
		t.Fatalf("zero day wrong: %+v", second)
	}
	if first.Total != 2 || first.Confirmed != 1 || first.Cancelled != 1 || first.PreviousDayTotal != nil || first.DayChange != nil || first.Rolling7DayAverage != 2 {
		t.Fatalf("first day wrong: %+v", first)
	}
}

func TestOperationalReportPGTariffUsageKnownSnapshotSharesAndEmptyTariff(t *testing.T) {
	f, svc := operationalReportFixture(t)
	from := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(24 * time.Hour)
	other := newFixtureUser(t, f, "report-player")
	second := f.insertID("INSERT INTO tariffs(zone_id,name,duration_minutes,price) VALUES($1,'Report half hour',30,50) RETURNING tariff_id", f.zoneID)
	unused := f.insertID("INSERT INTO tariffs(zone_id,name,duration_minutes,price) VALUES($1,'Report unused',90,150) RETURNING tariff_id", f.zoneID)
	operationalReportSession(t, f, f.userID, f.places[0], f.tariff, from.Add(time.Hour), "completed", 60)
	operationalReportSession(t, f, f.userID, f.places[0], f.tariff, from.Add(3*time.Hour), "completed", 60)
	operationalReportSession(t, f, other, f.places[0], f.tariff, from.Add(5*time.Hour), "cancelled", 15)
	operationalReportSession(t, f, other, f.places[0], second, from.Add(7*time.Hour), "completed", 30)
	rows, err := svc.TariffUsage(f.ctx, f.db, model.ReportFilter{From: from, To: to, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("tariff rows: %+v", rows)
	}
	if rows[0].TariffID != f.tariff || rows[0].SessionCount != 3 || rows[0].UniqueUsers != 2 || rows[0].CompletedSessions != 2 || rows[0].CancelledSessions != 1 || rows[0].BookedMinutes != 180 || rows[0].AverageBookedMinutes == nil || *rows[0].AverageBookedMinutes != 60 || rows[0].SharePercent == nil || *rows[0].SharePercent != 75 {
		t.Fatalf("primary tariff wrong: %+v", rows[0])
	}
	if rows[1].TariffID != second || rows[1].BookedMinutes != 30 || rows[1].SharePercent == nil || *rows[1].SharePercent != 25 {
		t.Fatalf("second tariff wrong: %+v", rows[1])
	}
	if rows[2].TariffID != unused || rows[2].SessionCount != 0 || rows[2].AverageBookedMinutes != nil || rows[2].SharePercent == nil || *rows[2].SharePercent != 0 {
		t.Fatalf("unused tariff wrong: %+v", rows[2])
	}
	page, err := svc.TariffUsage(f.ctx, f.db, model.ReportFilter{From: from, To: to, Limit: 1, Offset: 1})
	if err != nil || len(page) != 1 || page[0].TariffID != second || page[0].Rank != 2 || page[0].SharePercent == nil || *page[0].SharePercent != 25 {
		t.Fatalf("tariff page lost its full-report rank or share: %+v %v", page, err)
	}
}

func TestOperationalReportsPGCanRunInReadOnlyTransaction(t *testing.T) {
	f, svc := operationalReportFixture(t)
	var before, after int
	if err := f.pool.QueryRow(f.ctx, "SELECT count(*) FROM audit_log").Scan(&before); err != nil {
		t.Fatal(err)
	}
	tx, err := f.pool.BeginTx(f.ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(f.ctx)
	filter := model.ReportFilter{From: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), To: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), Limit: 50}
	if _, err := svc.ZoneUtilization(f.ctx, tx, filter); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ReservationTrends(f.ctx, tx, filter); err != nil {
		t.Fatal(err)
	}
	rows, err := svc.TariffUsage(f.ctx, tx, filter)
	if err != nil || len(rows) != 1 || rows[0].SharePercent != nil {
		t.Fatalf("empty tariff cohorts: %+v %v", rows, err)
	}
	if err := tx.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.pool.QueryRow(f.ctx, "SELECT count(*) FROM audit_log").Scan(&after); err != nil || after != before {
		t.Fatalf("read reports changed audit: %d->%d %v", before, after, err)
	}
}

func TestOperationalReportsPGMoscowCalendarDoesNotUseConnectionTimezone(t *testing.T) {
	f, svc := operationalReportFixture(t)
	tx, err := f.pool.BeginTx(f.ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(f.ctx)
	// Apia skipped 2011-12-30. Report days belong to Moscow and must not skip it.
	if _, err := tx.Exec(f.ctx, "SET LOCAL TIME ZONE 'Pacific/Apia'"); err != nil {
		t.Fatal(err)
	}
	// Moscow used UTC+4 at that historical date.
	from := time.Date(2011, 12, 28, 20, 0, 0, 0, time.UTC)
	rows, err := svc.ReservationTrends(f.ctx, tx, model.ReportFilter{From: from, To: from.Add(3 * 24 * time.Hour), Limit: 50})
	if err != nil || len(rows) != 3 || rows[0].Day != "2011-12-31" || rows[1].Day != "2011-12-30" || rows[2].Day != "2011-12-29" {
		t.Fatalf("report used connection calendar: %+v %v", rows, err)
	}
}

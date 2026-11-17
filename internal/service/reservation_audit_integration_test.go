//go:build integration

package service

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type reservationAuditPGEntry struct {
	ID, EntityID int64
	Operation    string
	Old, New     map[string]any
	Actor        sql.NullInt64
	ChangedAt    time.Time
}

func reservationAuditPGEntries(t *testing.T, f *sessionPGFixture, id int64) []reservationAuditPGEntry {
	t.Helper()
	rows, err := f.pool.Query(f.ctx, `SELECT audit_id,entity_id,operation,old_data,new_data,actor_user_id,changed_at FROM audit_log WHERE entity_name='reservations' AND entity_id=$1 ORDER BY audit_id`, id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	entries := make([]reservationAuditPGEntry, 0)
	for rows.Next() {
		var entry reservationAuditPGEntry
		var oldData, newData []byte
		if err := rows.Scan(&entry.ID, &entry.EntityID, &entry.Operation, &oldData, &newData, &entry.Actor, &entry.ChangedAt); err != nil {
			t.Fatal(err)
		}
		if oldData != nil {
			if err := json.Unmarshal(oldData, &entry.Old); err != nil {
				t.Fatal(err)
			}
		}
		if newData != nil {
			if err := json.Unmarshal(newData, &entry.New); err != nil {
				t.Fatal(err)
			}
		}
		entries = append(entries, entry)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return entries
}

func reservationAuditPGSnapshot(t *testing.T, f *sessionPGFixture) string {
	t.Helper()
	var snapshot string
	if err := f.pool.QueryRow(f.ctx, `SELECT jsonb_build_object(
		'reservations',(SELECT jsonb_agg(to_jsonb(r) ORDER BY reservation_id) FROM reservations r),
		'audit',(SELECT jsonb_agg(to_jsonb(a) ORDER BY audit_id) FROM audit_log a),
		'payments',(SELECT jsonb_agg(to_jsonb(p) ORDER BY payment_id) FROM payments p),
		'ledger',(SELECT jsonb_agg(to_jsonb(b) ORDER BY transaction_id) FROM balance_transactions b))::text`).Scan(&snapshot); err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func reservationAuditPGTime(t *testing.T, value any) time.Time {
	t.Helper()
	text, ok := value.(string)
	if !ok {
		t.Fatalf("expected timestamp, got %#v", value)
	}
	stamp, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		t.Fatal(err)
	}
	return stamp
}

func TestReservationAuditPGFullSnapshotsTimeChangesAndActions(t *testing.T) {
	f, svc := newReservationPGFixture(t)
	from, to := reservationPGTimes(t, f)
	r := createReservationPG(t, f, svc, f.userID, f.places[0], from, to)
	entries := reservationAuditPGEntries(t, f, r.ReservationID)
	if len(entries) != 1 || entries[0].Operation != "INSERT" || entries[0].Old != nil || entries[0].EntityID != r.ReservationID || entries[0].Actor.Valid || entries[0].ChangedAt.IsZero() {
		t.Fatalf("invalid creation audit: %+v", entries)
	}
	first := entries[0].New
	keys := []string{"reservation_id", "user_id", "place_id", "starts_at", "ends_at", "status", "note", "created_at", "updated_at"}
	if len(first) != len(keys) {
		t.Fatalf("expected full reservation snapshot only, got %v", first)
	}
	for _, key := range keys {
		if _, ok := first[key]; !ok {
			t.Fatalf("missing snapshot field %s", key)
		}
	}
	if first["status"] != "pending" || first["note"] != nil || first["reservation_id"] != float64(r.ReservationID) || first["user_id"] != float64(f.userID) || first["place_id"] != float64(f.places[0]) {
		t.Fatalf("incorrect created snapshot: %v", first)
	}
	newFrom, newTo, note := from.Add(time.Hour), to.Add(time.Hour), "A10 changed note"
	if _, err := svc.UpdateReservation(f.ctx, f.db, r.ReservationID, UpdateReservationInput{StartsAt: &newFrom, EndsAt: &newTo, Note: &note}); err != nil {
		t.Fatal(err)
	}
	entries = reservationAuditPGEntries(t, f, r.ReservationID)
	if len(entries) != 2 || entries[1].Operation != "UPDATE" || !reflect.DeepEqual(entries[1].Old, first) || !reservationAuditPGTime(t, entries[1].New["starts_at"]).Equal(newFrom) || !reservationAuditPGTime(t, entries[1].New["ends_at"]).Equal(newTo) || entries[1].New["note"] != note {
		t.Fatalf("old/new time snapshots incorrect: %+v", entries)
	}
	if _, err := svc.ConfirmReservation(f.ctx, f.db, r.ReservationID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CancelReservation(f.ctx, f.db, r.ReservationID); err != nil {
		t.Fatal(err)
	}
	entries = reservationAuditPGEntries(t, f, r.ReservationID)
	if len(entries) != 4 || entries[2].Old["status"] != "pending" || entries[2].New["status"] != "confirmed" || entries[3].Old["status"] != "confirmed" || entries[3].New["status"] != "cancelled" {
		t.Fatalf("confirmation/cancellation missing: %+v", entries)
	}
	for i := 1; i < len(entries); i++ {
		if !reflect.DeepEqual(entries[i-1].New, entries[i].Old) || entries[i].ChangedAt.Before(entries[i-1].ChangedAt) || entries[i].Actor.Valid {
			t.Fatalf("broken audit chain at %d: %+v", i, entries)
		}
	}
}

func TestReservationAuditPGNoopSQLAndRepeatedActionsDoNotDuplicate(t *testing.T) {
	f, svc := newReservationPGFixture(t)
	from, to := reservationPGTimes(t, f)
	r := createReservationPG(t, f, svc, f.userID, f.places[0], from, to)
	f.exec("UPDATE reservations SET note=note WHERE reservation_id=$1", r.ReservationID)
	f.exec("UPDATE reservations SET updated_at=clock_timestamp() WHERE reservation_id=$1", r.ReservationID)
	if got := reservationPGAuditCount(t, f, r.ReservationID); got != 1 {
		t.Fatalf("no-op SQL audit count=%d", got)
	}
	if _, err := svc.ConfirmReservation(f.ctx, f.db, r.ReservationID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ConfirmReservation(f.ctx, f.db, r.ReservationID); err != nil {
		t.Fatal(err)
	}
	f.exec("UPDATE reservations SET status=status WHERE reservation_id=$1", r.ReservationID)
	if got := reservationPGAuditCount(t, f, r.ReservationID); got != 2 {
		t.Fatalf("duplicate confirmation audit=%d", got)
	}
	if _, err := svc.CancelReservation(f.ctx, f.db, r.ReservationID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CancelReservation(f.ctx, f.db, r.ReservationID); err != nil {
		t.Fatal(err)
	}
	if got := reservationPGAuditCount(t, f, r.ReservationID); got != 3 {
		t.Fatalf("duplicate cancellation audit=%d", got)
	}
}

func TestReservationAuditPGTrustedActorIsLocalAndEventTimeIsActual(t *testing.T) {
	f, _ := newReservationPGFixture(t)
	from, to := reservationPGTimes(t, f)
	actor := reservationPGOtherUser(t, f, "a10-actor")
	conn, err := f.pool.Acquire(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	tx, err := conn.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(f.ctx)
	var txStarted time.Time
	if err := tx.QueryRow(f.ctx, "SELECT transaction_timestamp()").Scan(&txStarted); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(f.ctx, "SELECT pg_sleep(0.02)"); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(f.ctx, "SELECT set_config('app.user_id',$1,true)", fmt.Sprint(actor)); err != nil {
		t.Fatal(err)
	}
	var first int64
	if err := tx.QueryRow(f.ctx, `INSERT INTO reservations(user_id,place_id,starts_at,ends_at,status) VALUES($1,$2,$3,$4,'pending') RETURNING reservation_id`, f.userID, f.places[0], from, to).Scan(&first); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	entries := reservationAuditPGEntries(t, f, first)
	if len(entries) != 1 || !entries[0].Actor.Valid || entries[0].Actor.Int64 != actor || !entries[0].ChangedAt.After(txStarted.Add(10*time.Millisecond)) {
		t.Fatalf("actor or event clock incorrect: %+v, transaction started %v", entries, txStarted)
	}
	var actorAfter sql.NullString
	if err := conn.QueryRow(f.ctx, "SELECT NULLIF(current_setting('app.user_id',true),'')").Scan(&actorAfter); err != nil || actorAfter.Valid {
		t.Fatalf("transaction-local actor leaked: %+v %v", actorAfter, err)
	}
	var second int64
	if err := conn.QueryRow(f.ctx, `INSERT INTO reservations(user_id,place_id,starts_at,ends_at,status) VALUES($1,$2,$3,$4,'pending') RETURNING reservation_id`, f.userID, f.places[1], from, to).Scan(&second); err != nil {
		t.Fatal(err)
	}
	entries = reservationAuditPGEntries(t, f, second)
	if len(entries) != 1 || entries[0].Actor.Valid {
		t.Fatalf("unknown actor must remain NULL: %+v", entries)
	}
}

func TestReservationAuditPGFailuresRollBackChangesAndAudit(t *testing.T) {
	f, svc := newReservationPGFixture(t)
	from, to := reservationPGTimes(t, f)
	r := createReservationPG(t, f, svc, f.userID, f.places[0], from, to)
	before := reservationAuditPGSnapshot(t, f)
	if _, err := svc.CreateReservation(f.ctx, f.db, CreateReservationInput{UserID: f.userID, PlaceID: f.places[0], StartsAt: from, EndsAt: to}); !errors.Is(err, ErrReservationConflict) {
		t.Fatalf("overlap error=%v", err)
	}
	if reservationAuditPGSnapshot(t, f) != before {
		t.Fatal("failed overlap created a false audit")
	}
	tx, err := f.pool.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(f.ctx)
	if _, err := tx.Exec(f.ctx, "UPDATE reservations SET note='rolled back' WHERE reservation_id=$1", r.ReservationID); err != nil {
		t.Fatal(err)
	}
	var inside int
	if err := tx.QueryRow(f.ctx, "SELECT count(*) FROM audit_log WHERE entity_name='reservations' AND entity_id=$1", r.ReservationID).Scan(&inside); err != nil || inside != 2 {
		t.Fatalf("audit not in main transaction: count=%d %v", inside, err)
	}
	if err := tx.Rollback(f.ctx); err != nil {
		t.Fatal(err)
	}
	if reservationAuditPGSnapshot(t, f) != before {
		t.Fatal("rollback kept reservation or audit changes")
	}
	f.exec(`CREATE FUNCTION a10_fail_mandatory_audit() RETURNS TRIGGER LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'A10 required audit failed'; END $$;
		CREATE TRIGGER a10_fail_mandatory_audit BEFORE INSERT ON audit_log FOR EACH ROW WHEN(NEW.entity_name='reservations') EXECUTE FUNCTION a10_fail_mandatory_audit()`)
	for _, action := range []string{"create", "change", "confirm", "cancel"} {
		var failure error
		switch action {
		case "create":
			_, failure = svc.CreateReservation(f.ctx, f.db, CreateReservationInput{UserID: f.userID, PlaceID: f.places[1], StartsAt: from, EndsAt: to})
		case "change":
			note := "must not persist"
			_, failure = svc.UpdateReservation(f.ctx, f.db, r.ReservationID, UpdateReservationInput{Note: &note})
		case "confirm":
			_, failure = svc.ConfirmReservation(f.ctx, f.db, r.ReservationID)
		case "cancel":
			_, failure = svc.CancelReservation(f.ctx, f.db, r.ReservationID)
		}
		if failure == nil || reservationAuditPGSnapshot(t, f) != before {
			t.Fatalf("%s did not roll back with required audit: %v", action, failure)
		}
	}
}

func TestReservationAuditPGConcurrentEditsHaveOneOrderedHistory(t *testing.T) {
	f, svc := newReservationPGFixture(t)
	from, to := reservationPGTimes(t, f)
	r := createReservationPG(t, f, svc, f.userID, f.places[0], from, to)
	start := make(chan struct{})
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for _, note := range []string{"first contender", "second contender"} {
		wg.Add(1)
		go func(note string) {
			defer wg.Done()
			<-start
			_, err := svc.UpdateReservation(f.ctx, f.db, r.ReservationID, UpdateReservationInput{Note: &note})
			results <- err
		}(note)
	}
	close(start)
	wg.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Fatal(err)
		}
	}
	entries := reservationAuditPGEntries(t, f, r.ReservationID)
	if len(entries) != 3 {
		t.Fatalf("expected create and two successful edits, got %+v", entries)
	}
	for i := 1; i < len(entries); i++ {
		if entries[i].Operation != "UPDATE" || !reflect.DeepEqual(entries[i-1].New, entries[i].Old) {
			t.Fatalf("concurrent audit chain broke at %d: %+v", i, entries)
		}
	}
	stored, err := svc.GetReservation(f.ctx, f.db, r.ReservationID)
	if err != nil || entries[2].New["note"] != stored.Note.String {
		t.Fatalf("audit is not final row: %v %+v", err, stored)
	}
}

func TestReservationAuditPGHistoryIsAppendOnly(t *testing.T) {
	f, svc := newReservationPGFixture(t)
	from, to := reservationPGTimes(t, f)
	r := createReservationPG(t, f, svc, f.userID, f.places[0], from, to)
	before := reservationAuditPGSnapshot(t, f)
	for _, query := range []string{
		"UPDATE audit_log SET new_data='{}'::jsonb WHERE entity_name='reservations' AND entity_id=$1",
		"DELETE FROM audit_log WHERE entity_name='reservations' AND entity_id=$1",
	} {
		_, err := f.pool.Exec(f.ctx, query, r.ReservationID)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Fatalf("audit mutation allowed: %s error=%v", query, err)
		}
	}
	_, err := f.pool.Exec(f.ctx, "TRUNCATE audit_log")
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Fatalf("audit truncation allowed: %v", err)
	}
	if reservationAuditPGSnapshot(t, f) != before {
		t.Fatal("audit history changed")
	}
}

func TestReservationAuditPGDirectDeleteKeepsPriorHistoryAndOldSnapshot(t *testing.T) {
	f, svc := newReservationPGFixture(t)
	from, to := reservationPGTimes(t, f)
	r := createReservationPG(t, f, svc, f.userID, f.places[0], from, to)
	created := reservationAuditPGEntries(t, f, r.ReservationID)
	// There is no reservation DELETE API. A trusted maintenance SQL caller
	// still uses the same trigger, and cannot cascade away the audit history.
	f.exec("DELETE FROM reservations WHERE reservation_id=$1", r.ReservationID)
	entries := reservationAuditPGEntries(t, f, r.ReservationID)
	if len(entries) != 2 || entries[1].Operation != "DELETE" || entries[1].New != nil || !reflect.DeepEqual(entries[1].Old, created[0].New) {
		t.Fatalf("delete lost historical row or old snapshot: %+v", entries)
	}
	var rows int
	if err := f.pool.QueryRow(f.ctx, "SELECT count(*) FROM reservations WHERE reservation_id=$1", r.ReservationID).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("maintenance delete did not remove booking: rows=%d %v", rows, err)
	}
}

func TestReservationAuditPGSessionCompletionAndB11RemainAtomic(t *testing.T) {
	f := newSessionPGFixture(t, "75", "200")
	now := time.Now().UTC()
	booking := sessionLifecycleBooking(t, f, f.userID, f.places[0], "confirmed", now.Add(-time.Minute), now.Add(2*time.Hour))
	session, err := f.svc.StartSessionWithReservation(f.ctx, f.db, f.userID, f.places[0], f.tariff, 60, "", "balance", booking)
	if err != nil {
		t.Fatal(err)
	}
	if got := reservationPGAuditCount(t, f, booking); got != 1 {
		t.Fatalf("start prematurely audited booking completion: %d", got)
	}
	paymentID := financialAuditPayment(t, f, "session_id", session.SessionID)
	var ledgerID int64
	if err := f.pool.QueryRow(f.ctx, "SELECT transaction_id FROM balance_transactions WHERE payment_id=$1", paymentID).Scan(&ledgerID); err != nil {
		t.Fatal(err)
	}
	if financialAuditCount(t, f, "payments", paymentID) != 1 || financialAuditCount(t, f, "balance_transactions", ledgerID) != 1 {
		t.Fatal("B11 financial audit missing or duplicated")
	}
	if err := f.svc.CompleteSession(f.ctx, f.db, session.SessionID); err != nil {
		t.Fatal(err)
	}
	entries := reservationAuditPGEntries(t, f, booking)
	if len(entries) != 2 || entries[1].Old["status"] != "confirmed" || entries[1].New["status"] != "completed" {
		t.Fatalf("session completion audit incorrect: %+v", entries)
	}
	before := reservationAuditPGSnapshot(t, f)
	if err := f.svc.CompleteSession(f.ctx, f.db, session.SessionID); err != nil {
		t.Fatal(err)
	}
	if reservationAuditPGSnapshot(t, f) != before {
		t.Fatal("repeat completion changed financial or reservation audit history")
	}
	f.exec("SELECT assert_user_balance(user_id) FROM users")
}

func TestReservationAuditPGMigrationReapplyPreservesHistoryAndOneTrigger(t *testing.T) {
	f, svc := newReservationPGFixture(t)
	from, to := reservationPGTimes(t, f)
	r := createReservationPG(t, f, svc, f.userID, f.places[0], from, to)
	before := reservationAuditPGSnapshot(t, f)
	script, err := os.ReadFile(filepath.Join("..", "..", "SQL_Scripts", "a10_reservation_audit.sql"))
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := f.pool.Exec(f.ctx, string(script), pgx.QueryExecModeSimpleProtocol); err != nil {
			t.Fatal(err)
		}
	}
	if reservationAuditPGSnapshot(t, f) != before {
		t.Fatal("reapplying audit migration rewrote history")
	}
	var triggers int
	if err := f.pool.QueryRow(f.ctx, `SELECT count(*) FROM pg_trigger WHERE tgrelid='reservations'::regclass AND tgname='trg_audit_reservations' AND NOT tgisinternal AND tgenabled='O'`).Scan(&triggers); err != nil || triggers != 1 {
		t.Fatalf("reservation audit triggers=%d %v", triggers, err)
	}
	if _, err := svc.ConfirmReservation(f.ctx, f.db, r.ReservationID); err != nil {
		t.Fatal(err)
	}
	if reservationPGAuditCount(t, f, r.ReservationID) != 2 {
		t.Fatal("reapplying migration duplicated or disabled audit")
	}
}

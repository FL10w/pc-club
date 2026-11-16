//go:build integration

package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func newReservationPGFixture(t *testing.T) (*sessionPGFixture, ReservationUseCase) {
	t.Helper()
	f := newSessionPGFixture(t, "75", "0")
	return f, NewReservationUseCase(repository.NewReservationRepository(repository.NewSessionRepository()), repository.NewUserRepository(), repository.NewZoneRepository(), time.Now)
}

func reservationPGTimes(t *testing.T, f *sessionPGFixture) (time.Time, time.Time) {
	t.Helper()
	var now time.Time
	if err := f.pool.QueryRow(f.ctx, "SELECT statement_timestamp()").Scan(&now); err != nil {
		t.Fatal(err)
	}
	from := now.UTC().Truncate(time.Second).Add(24 * time.Hour)
	return from, from.Add(time.Hour)
}

func createReservationPG(t *testing.T, f *sessionPGFixture, svc ReservationUseCase, user, place int64, from, to time.Time) *model.Reservation {
	t.Helper()
	r, err := svc.CreateReservation(f.ctx, f.db, CreateReservationInput{UserID: user, PlaceID: place, StartsAt: from, EndsAt: to})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func reservationPGAuditCount(t *testing.T, f *sessionPGFixture, id int64) int {
	t.Helper()
	var count int
	if err := f.pool.QueryRow(f.ctx, "SELECT COUNT(*) FROM audit_log WHERE entity_name='reservations' AND entity_id=$1", id).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func reservationPGOtherUser(t *testing.T, f *sessionPGFixture, suffix string) int64 {
	t.Helper()
	return f.insertID("INSERT INTO users(username,email,password_hash) VALUES ($1,$2,'unused') RETURNING user_id", "a07-"+suffix, "a07-"+suffix+"@example.test")
}

func TestReservationPGCRUDHalfOpenIntervalsAndFilters(t *testing.T) {
	f, svc := newReservationPGFixture(t)
	from, to := reservationPGTimes(t, f)
	empty, err := svc.ListReservations(f.ctx, f.db, ReservationFilter{Limit: 50})
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty list=%#v err=%v", empty, err)
	}
	first := createReservationPG(t, f, svc, f.userID, f.places[0], from, to)
	otherUser := reservationPGOtherUser(t, f, "other")
	second := createReservationPG(t, f, svc, otherUser, f.places[1], from, to)
	third := createReservationPG(t, f, svc, f.userID, f.places[0], to, to.Add(time.Hour))
	if first.ReservationID <= 0 || first.Status != "pending" || first.Note.Valid || first.CreatedAt.IsZero() || !first.UpdatedAt.Valid {
		t.Fatalf("created=%+v", first)
	}
	page, err := svc.ListReservations(f.ctx, f.db, ReservationFilter{Limit: 1, Offset: 1})
	if err != nil || len(page) != 1 || page[0].ReservationID != second.ReservationID {
		t.Fatalf("page=%+v err=%v", page, err)
	}
	for _, filter := range []ReservationFilter{{Limit: 50, UserID: &f.userID}, {Limit: 50, PlaceID: &first.PlaceID}} {
		rows, err := svc.ListReservations(f.ctx, f.db, filter)
		if err != nil || len(rows) != 2 || rows[0].ReservationID != first.ReservationID || rows[1].ReservationID != third.ReservationID {
			t.Fatalf("filtered=%+v err=%v", rows, err)
		}
	}
	confirmed, err := svc.ConfirmReservation(f.ctx, f.db, first.ReservationID)
	if err != nil || confirmed.Status != "confirmed" {
		t.Fatalf("confirm=%+v err=%v", confirmed, err)
	}
	rows, err := svc.ListReservations(f.ctx, f.db, ReservationFilter{Limit: 50, Status: reservationUnitText("confirmed")})
	if err != nil || len(rows) != 1 || rows[0].ReservationID != first.ReservationID {
		t.Fatalf("status filter=%+v %v", rows, err)
	}
	missing := int64(9223372036854775807)
	if _, err := svc.GetReservation(f.ctx, f.db, missing); !errors.Is(err, ErrReservationNotFound) {
		t.Fatalf("missing GET=%v", err)
	}
	if rows, err := svc.ListReservations(f.ctx, f.db, ReservationFilter{Limit: 50, UserID: &missing}); err != nil || rows == nil || len(rows) != 0 {
		t.Fatalf("empty userfilter=%#v %v", rows, err)
	}
}

func TestReservationPGOverlapPermutationsAndAdjacentBoundaries(t *testing.T) {
	f, svc := newReservationPGFixture(t)
	from, to := reservationPGTimes(t, f)
	for i, tc := range []struct {
		name       string
		start, end time.Duration
		conflict   bool
	}{
		{"equal", 0, time.Hour, true}, {"starts inside", 30 * time.Minute, 90 * time.Minute, true},
		{"ends inside", -30 * time.Minute, 30 * time.Minute, true}, {"covers", -time.Hour, 2 * time.Hour, true},
		{"inside", 15 * time.Minute, 45 * time.Minute, true}, {"touches before", -time.Hour, 0, false}, {"touches after", time.Hour, 2 * time.Hour, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			place := availabilityPGPlace(t, f, f.zoneID, 20+i, "active", "working")
			base := createReservationPG(t, f, svc, f.userID, place, from, to)
			_, err := svc.CreateReservation(f.ctx, f.db, CreateReservationInput{UserID: f.userID, PlaceID: place, StartsAt: from.Add(tc.start), EndsAt: from.Add(tc.end)})
			if tc.conflict {
				if !errors.Is(err, ErrReservationConflict) || reservationPGAuditCount(t, f, base.ReservationID) != 1 {
					t.Fatalf("conflict=%v", err)
				}
			} else if err != nil {
				t.Fatalf("half-open boundary rejected: %v", err)
			}
		})
	}
	var exclusion bool
	if err := f.pool.QueryRow(f.ctx, "SELECT EXISTS(SELECT 1 FROM pg_constraint WHERE conrelid='reservations'::regclass AND conname='ex_reservations_no_overlap' AND contype='x')").Scan(&exclusion); err != nil || !exclusion {
		t.Fatalf("EXCLUDE protection missing: %v", err)
	}
}

func TestReservationPGSelfPatchMoveConflictAndCancellationRelease(t *testing.T) {
	f, svc := newReservationPGFixture(t)
	from, to := reservationPGTimes(t, f)
	first := createReservationPG(t, f, svc, f.userID, f.places[0], from, to)
	second := createReservationPG(t, f, svc, f.userID, f.places[1], from, to.Add(time.Minute))
	updated, err := svc.UpdateReservation(f.ctx, f.db, first.ReservationID, UpdateReservationInput{EndsAt: reservationUnitTime(to.Add(time.Minute)), Note: reservationUnitText("original note")})
	if err != nil || !updated.EndsAt.Equal(to.Add(time.Minute)) || updated.Note.String != "original note" {
		t.Fatalf("self-patch=%+v err=%v", updated, err)
	}
	before := reservationPGAuditCount(t, f, first.ReservationID)
	if _, err := svc.UpdateReservation(f.ctx, f.db, first.ReservationID, UpdateReservationInput{PlaceID: &second.PlaceID, Note: reservationUnitText("must roll back")}); !errors.Is(err, ErrReservationConflict) {
		t.Fatalf("move conflict=%v", err)
	}
	stored, err := svc.GetReservation(f.ctx, f.db, first.ReservationID)
	if err != nil || stored.PlaceID != first.PlaceID || stored.Note.String != "original note" || reservationPGAuditCount(t, f, first.ReservationID) != before {
		t.Fatalf("failed move persisted=%+v err=%v", stored, err)
	}
	if _, err := svc.CancelReservation(f.ctx, f.db, second.ReservationID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateReservation(f.ctx, f.db, first.ReservationID, UpdateReservationInput{PlaceID: &second.PlaceID, NoteSet: true}); err != nil {
		t.Fatal(err)
	}
	stored, err = svc.GetReservation(f.ctx, f.db, first.ReservationID)
	if err != nil || stored.PlaceID != second.PlaceID || stored.Note.Valid {
		t.Fatalf("move/null=%+v err=%v", stored, err)
	}
	if _, err := svc.UpdateReservation(f.ctx, f.db, first.ReservationID, UpdateReservationInput{Note: reservationUnitText("")}); err != nil {
		t.Fatal(err)
	}
	stored, err = svc.GetReservation(f.ctx, f.db, first.ReservationID)
	if err != nil || !stored.Note.Valid || stored.Note.String != "" {
		t.Fatalf("empty string must differ from NULL: %+v %v", stored, err)
	}
}

func TestReservationPGActionsAuditExactlyOnceAndNoPayment(t *testing.T) {
	f, svc := newReservationPGFixture(t)
	from, to := reservationPGTimes(t, f)
	r := createReservationPG(t, f, svc, f.userID, f.places[0], from, to)
	if _, err := svc.ConfirmReservation(f.ctx, f.db, r.ReservationID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ConfirmReservation(f.ctx, f.db, r.ReservationID); err != nil {
		t.Fatal(err)
	}
	if count := reservationPGAuditCount(t, f, r.ReservationID); count != 2 {
		t.Fatalf("duplicate confirm audit count=%d", count)
	}
	if _, err := svc.CancelReservation(f.ctx, f.db, r.ReservationID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CancelReservation(f.ctx, f.db, r.ReservationID); err != nil {
		t.Fatal(err)
	}
	if count := reservationPGAuditCount(t, f, r.ReservationID); count != 3 {
		t.Fatalf("duplicate cancel audit count=%d", count)
	}
	var oldStatus, newStatus string
	var actorNull bool
	if err := f.pool.QueryRow(f.ctx, "SELECT old_data->>'status',new_data->>'status',actor_user_id IS NULL FROM audit_log WHERE entity_name='reservations' AND entity_id=$1 AND operation='UPDATE' ORDER BY audit_id DESC LIMIT 1", r.ReservationID).Scan(&oldStatus, &newStatus, &actorNull); err != nil || oldStatus != "confirmed" || newStatus != "cancelled" || !actorNull {
		t.Fatalf("audit %s->%s nullactor=%v err=%v", oldStatus, newStatus, actorNull, err)
	}
	if _, err := svc.UpdateReservation(f.ctx, f.db, r.ReservationID, UpdateReservationInput{Note: reservationUnitText("terminal mutation")}); !errors.Is(err, ErrReservationStateConflict) {
		t.Fatalf("cancelled mutation=%v", err)
	}
	var count int
	if err := f.pool.QueryRow(f.ctx, "SELECT (SELECT COUNT(*) FROM sessions)+(SELECT COUNT(*) FROM payments)+(SELECT COUNT(*) FROM balance_transactions)").Scan(&count); err != nil || count != 0 {
		t.Fatalf("reservation created financial operations: %d %v", count, err)
	}
}

func TestReservationPGTerminalTransitionsAndInactiveCleanup(t *testing.T) {
	f, svc := newReservationPGFixture(t)
	var now time.Time
	if err := f.pool.QueryRow(f.ctx, "SELECT statement_timestamp()").Scan(&now); err != nil {
		t.Fatal(err)
	}
	for i, tc := range []struct{ old, target string }{{"confirmed", "completed"}, {"pending", "no_show"}} {
		id := f.insertID("INSERT INTO reservations(user_id,place_id,starts_at,ends_at,status) VALUES ($1,$2,$3,$4,$5) RETURNING reservation_id", f.userID, f.places[i], now.Add(-2*time.Hour), now.Add(-time.Hour), tc.old)
		got, err := svc.UpdateReservation(f.ctx, f.db, id, UpdateReservationInput{Status: &tc.target})
		if err != nil || got.Status != tc.target {
			t.Fatalf("outcome %+v %v", got, err)
		}
		if _, err := svc.CancelReservation(f.ctx, f.db, id); !errors.Is(err, ErrReservationStateConflict) {
			t.Fatalf("terminal cancel=%v", err)
		}
		if _, err := f.pool.Exec(f.ctx, "UPDATE reservations SET note='forbidden' WHERE reservation_id=$1", id); err == nil {
			t.Fatal("raw SQL modified terminal reservation")
		}
	}
	from, to := reservationPGTimes(t, f)
	r := createReservationPG(t, f, svc, f.userID, f.places[2], from, to)
	for _, target := range []string{"completed", "no_show"} {
		if _, err := svc.UpdateReservation(f.ctx, f.db, r.ReservationID, UpdateReservationInput{Status: &target}); !errors.Is(err, ErrReservationStateConflict) {
			t.Fatalf("premature %s=%v", target, err)
		}
	}
	f.exec("UPDATE users SET status='blocked' WHERE user_id=$1", f.userID)
	f.exec("UPDATE places SET status='maintenance' WHERE place_id=$1", r.PlaceID)
	f.exec("UPDATE devices SET status='maintenance' WHERE place_id=$1", r.PlaceID)
	if _, err := svc.ConfirmReservation(f.ctx, f.db, r.ReservationID); !errors.Is(err, ErrReservationUserInactive) {
		t.Fatalf("blocked owner confirm=%v", err)
	}
	if got, err := svc.UpdateReservation(f.ctx, f.db, r.ReservationID, UpdateReservationInput{Note: reservationUnitText("cleanup note")}); err != nil || got.Note.String != "cleanup note" {
		t.Fatalf("cleanup note=%+v %v", got, err)
	}
	if got, err := svc.CancelReservation(f.ctx, f.db, r.ReservationID); err != nil || got.Status != "cancelled" {
		t.Fatalf("inactive cleanup=%+v %v", got, err)
	}
}

func TestReservationPGActiveAndOverdueSessionsFollowAvailability(t *testing.T) {
	f, svc := newReservationPGFixture(t)
	session, err := f.start("cash", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	soon := time.Now().UTC().Add(10 * time.Minute)
	if _, err := svc.CreateReservation(f.ctx, f.db, CreateReservationInput{UserID: f.userID, PlaceID: f.places[0], StartsAt: soon, EndsAt: soon.Add(20 * time.Minute)}); !errors.Is(err, ErrReservationConflict) {
		t.Fatalf("session conflict=%v", err)
	}
	createReservationPG(t, f, svc, f.userID, f.places[0], session.PlannedEndAt, session.PlannedEndAt.Add(time.Hour))
	if err := f.svc.CompleteSession(f.ctx, f.db, session.SessionID); err != nil {
		t.Fatal(err)
	}
	createReservationPG(t, f, svc, f.userID, f.places[0], soon, soon.Add(20*time.Minute))
	// Build an overdue active session on a different place without changing an
	// immutable session snapshot after insertion.
	overdue := reservationPGInsertPaidSession(t, f, f.places[1], 0, time.Now().UTC().Add(-2*time.Hour))
	from, to := reservationPGTimes(t, f)
	if _, err := svc.CreateReservation(f.ctx, f.db, CreateReservationInput{UserID: f.userID, PlaceID: f.places[1], StartsAt: from, EndsAt: to}); !errors.Is(err, ErrReservationConflict) {
		t.Fatalf("overdue conflict=%v", err)
	}
	if err := f.svc.CompleteSession(f.ctx, f.db, overdue); err != nil {
		t.Fatal(err)
	}
	createReservationPG(t, f, svc, f.userID, f.places[1], from, to)
}

func reservationPGInsertPaidSession(t *testing.T, f *sessionPGFixture, place, reservation int64, started time.Time) int64 {
	t.Helper()
	tx, err := f.pool.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(f.ctx)
	id, err := reservationPGInsertSession(f, tx, place, reservation, started)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	return id
}
func reservationPGInsertSession(f *sessionPGFixture, tx pgx.Tx, place, reservation int64, started time.Time) (int64, error) {
	var reservationID any
	if reservation != 0 {
		reservationID = reservation
	}
	started = started.UTC().Truncate(time.Microsecond)
	var id int64
	err := tx.QueryRow(f.ctx, `INSERT INTO sessions(user_id,place_id,tariff_id,reservation_id,duration_minutes,started_at,planned_end_at,base_price,discount_amount,total_price) VALUES ($1,$2,$3,$4,60,$5,$6,75,0,75) RETURNING session_id`, f.userID, place, f.tariff, reservationID, started, started.Add(time.Hour)).Scan(&id)
	if err == nil {
		_, err = tx.Exec(f.ctx, `INSERT INTO payments(user_id,session_id,amount,purpose,method,status,paid_at) VALUES ($1,$2,75,'session','cash','succeeded',CURRENT_TIMESTAMP)`, f.userID, id)
	}
	return id, err
}

func TestReservationPGUsedReservationCannotChangeEvenAfterSessionEnds(t *testing.T) {
	f, svc := newReservationPGFixture(t)
	now := time.Now().UTC()
	id := f.insertID("INSERT INTO reservations(user_id,place_id,starts_at,ends_at,status) VALUES ($1,$2,$3,$4,'confirmed') RETURNING reservation_id", f.userID, f.places[0], now.Add(-5*time.Minute), now.Add(2*time.Hour))
	session := reservationPGInsertPaidSession(t, f, f.places[0], id, now)
	for _, afterComplete := range []bool{false, true} {
		if afterComplete {
			if err := f.svc.CompleteSession(f.ctx, f.db, session); err != nil {
				t.Fatal(err)
			}
		}
		for _, action := range []string{"patch", "confirm", "cancel"} {
			var err error
			switch action {
			case "patch":
				_, err = svc.UpdateReservation(f.ctx, f.db, id, UpdateReservationInput{Note: reservationUnitText("forbidden")})
			case "confirm":
				_, err = svc.ConfirmReservation(f.ctx, f.db, id)
			case "cancel":
				_, err = svc.CancelReservation(f.ctx, f.db, id)
			}
			if !errors.Is(err, ErrReservationStateConflict) {
				t.Fatalf("used %s completed=%v err=%v", action, afterComplete, err)
			}
		}
	}
	var pgErr *pgconn.PgError
	if _, err := f.pool.Exec(f.ctx, "UPDATE reservations SET note='forbidden' WHERE reservation_id=$1", id); !errors.As(err, &pgErr) || pgErr.Code != "23514" || pgErr.ConstraintName != "a07_reservation_state" {
		t.Fatalf("raw used reservation mutation=%v", err)
	}
	// A08 adds the legitimate, atomic reservation completion audit. Rejected
	// manual changes still add no entries before or after the session ends.
	if count := reservationPGAuditCount(t, f, id); count != 2 {
		t.Fatalf("rejected used updates created audit: %d", count)
	}
}

func TestReservationPGAuditFailureRollsBackCreationAndCancellation(t *testing.T) {
	f, svc := newReservationPGFixture(t)
	from, to := reservationPGTimes(t, f)
	r := createReservationPG(t, f, svc, f.userID, f.places[0], from, to)
	f.exec(`CREATE FUNCTION a07_test_fail_audit() RETURNS TRIGGER LANGUAGE plpgsql AS $$ BEGIN IF NEW.entity_name='reservations' THEN RAISE EXCEPTION 'test mandatory reservation audit failure'; END IF; RETURN NEW; END $$; CREATE TRIGGER a07_test_fail_audit BEFORE INSERT ON audit_log FOR EACH ROW EXECUTE FUNCTION a07_test_fail_audit();`)
	if _, err := svc.CreateReservation(f.ctx, f.db, CreateReservationInput{UserID: f.userID, PlaceID: f.places[1], StartsAt: from, EndsAt: to}); err == nil {
		t.Fatal("reservation committed despite mandatory audit failure")
	}
	if _, err := svc.CancelReservation(f.ctx, f.db, r.ReservationID); err == nil {
		t.Fatal("cancellation committed despite mandatory audit failure")
	}
	stored, err := svc.GetReservation(f.ctx, f.db, r.ReservationID)
	var count int
	if err != nil || stored.Status != "pending" || reservationPGAuditCount(t, f, r.ReservationID) != 1 {
		t.Fatalf("failed audit changed booking=%+v %v", stored, err)
	}
	if err := f.pool.QueryRow(f.ctx, "SELECT COUNT(*) FROM reservations").Scan(&count); err != nil || count != 1 {
		t.Fatalf("failed insert left rows: %d %v", count, err)
	}
}

func TestReservationPGConcurrentOwnersGetExactlyOneBooking(t *testing.T) {
	f, svc := newReservationPGFixture(t)
	from, to := reservationPGTimes(t, f)
	users := []int64{f.userID}
	for i := 1; i < 4; i++ {
		users = append(users, reservationPGOtherUser(t, f, fmt.Sprint(i)))
	}
	start := make(chan struct{})
	results := make(chan error, len(users))
	var wg sync.WaitGroup
	for _, user := range users {
		wg.Add(1)
		go func(user int64) {
			defer wg.Done()
			<-start
			_, err := svc.CreateReservation(f.ctx, f.db, CreateReservationInput{UserID: user, PlaceID: f.places[0], StartsAt: from, EndsAt: to})
			results <- err
		}(user)
	}
	close(start)
	wg.Wait()
	close(results)
	winners, conflicts := 0, 0
	for err := range results {
		if err == nil {
			winners++
		} else if errors.Is(err, ErrReservationConflict) {
			conflicts++
		} else {
			t.Fatal(err)
		}
	}
	if winners != 1 || conflicts != 3 {
		t.Fatalf("winners=%d conflicts=%d", winners, conflicts)
	}
	var bookings, audits int
	if err := f.pool.QueryRow(f.ctx, "SELECT (SELECT COUNT(*) FROM reservations),(SELECT COUNT(*) FROM audit_log WHERE entity_name='reservations')").Scan(&bookings, &audits); err != nil || bookings != 1 || audits != 1 {
		t.Fatalf("bookings=%d audits=%d err=%v", bookings, audits, err)
	}
}

type reservationPGCreateGate struct {
	repository.ReservationRepository
	created, release chan struct{}
}

func (g *reservationPGCreateGate) CreateReservation(ctx context.Context, db database.DB, r *model.Reservation) (int64, error) {
	id, err := g.ReservationRepository.CreateReservation(ctx, db, r)
	if err != nil {
		return 0, err
	}
	close(g.created)
	select {
	case <-g.release:
		return id, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

type reservationPGSnapshotGate struct {
	repository.ReservationRepository
	read, release chan struct{}
}

func (g *reservationPGSnapshotGate) GetReservationByID(ctx context.Context, db database.DB, id int64) (*model.Reservation, error) {
	r, err := g.ReservationRepository.GetReservationByID(ctx, db, id)
	if err != nil {
		return nil, err
	}
	close(g.read)
	select {
	case <-g.release:
		return r, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestReservationPGSessionAndBookingCreationSerializeBothOrders(t *testing.T) {
	for _, bookingFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("booking-first=%v", bookingFirst), func(t *testing.T) {
			f, svc := newReservationPGFixture(t)
			owner := reservationPGOtherUser(t, f, "race")
			from := time.Now().UTC().Add(5 * time.Minute)
			to := from.Add(time.Hour)
			booked, started := make(chan error, 1), make(chan error, 1)
			var release func()
			if bookingFirst {
				gate := &reservationPGCreateGate{ReservationRepository: repository.NewReservationRepository(repository.NewSessionRepository()), created: make(chan struct{}), release: make(chan struct{})}
				var once sync.Once
				release = func() { once.Do(func() { close(gate.release) }) }
				defer release()
				svc = NewReservationUseCase(gate, repository.NewUserRepository(), repository.NewZoneRepository(), time.Now)
				go func() {
					_, err := svc.CreateReservation(f.ctx, f.db, CreateReservationInput{UserID: owner, PlaceID: f.places[0], StartsAt: from, EndsAt: to})
					booked <- err
				}()
				waitPlacePGSignal(t, f.ctx, gate.created)
				go func() { _, err := f.start("cash", "", 0); started <- err }()
			} else {
				gate := &placePGSessionGate{SessionRepository: repository.NewSessionRepository(), inserted: make(chan struct{}), release: make(chan struct{})}
				var once sync.Once
				release = func() { once.Do(func() { close(gate.release) }) }
				defer release()
				sessions := NewSessionUseCase(gate, repository.NewUserRepository(), repository.NewTariffRepository(), repository.NewZoneRepository(), repository.NewMoneyRepository(), repository.NewAuditRepository())
				go func() {
					_, err := sessions.StartSession(f.ctx, f.db, f.userID, f.places[0], f.tariff, 60, "", "cash")
					started <- err
				}()
				waitPlacePGSignal(t, f.ctx, gate.inserted)
				go func() {
					_, err := svc.CreateReservation(f.ctx, f.db, CreateReservationInput{UserID: owner, PlaceID: f.places[0], StartsAt: from, EndsAt: to})
					booked <- err
				}()
			}
			waitPlacePGBlockedRequest(t, f)
			release()
			bookingErr, sessionErr := waitPlacePGResult(t, f.ctx, booked), waitPlacePGResult(t, f.ctx, started)
			if bookingFirst {
				if bookingErr != nil || !errors.Is(sessionErr, ErrPlaceUnavailable) {
					t.Fatalf("booking=%v session=%v", bookingErr, sessionErr)
				}
				f.assertState("0.00", 0, 0, 0, 0)
			} else if !errors.Is(bookingErr, ErrReservationConflict) || sessionErr != nil {
				t.Fatalf("booking=%v session=%v", bookingErr, sessionErr)
			}
		})
	}
}

func TestReservationPGStalePlaceSnapshotCannotMutateMovedReservation(t *testing.T) {
	f, svc := newReservationPGFixture(t)
	from, to := reservationPGTimes(t, f)
	r := createReservationPG(t, f, svc, f.userID, f.places[0], from, to)
	gate := &reservationPGSnapshotGate{ReservationRepository: repository.NewReservationRepository(repository.NewSessionRepository()), read: make(chan struct{}), release: make(chan struct{})}
	var once sync.Once
	release := func() { once.Do(func() { close(gate.release) }) }
	defer release()
	stale := NewReservationUseCase(gate, repository.NewUserRepository(), repository.NewZoneRepository(), time.Now)
	done := make(chan error, 1)
	go func() { _, err := stale.CancelReservation(f.ctx, f.db, r.ReservationID); done <- err }()
	waitPlacePGSignal(t, f.ctx, gate.read)
	if _, err := svc.UpdateReservation(f.ctx, f.db, r.ReservationID, UpdateReservationInput{PlaceID: &f.places[1]}); err != nil {
		t.Fatal(err)
	}
	release()
	if err := waitPlacePGResult(t, f.ctx, done); !errors.Is(err, ErrReservationStateConflict) {
		t.Fatalf("stale cancellation=%v", err)
	}
	stored, err := svc.GetReservation(f.ctx, f.db, r.ReservationID)
	if err != nil || stored.PlaceID != f.places[1] || stored.Status != "pending" {
		t.Fatalf("stale request changed row=%+v %v", stored, err)
	}
}

func TestReservationPGMigrationIsRepeatableWithoutDuplicateAudit(t *testing.T) {
	f, svc := newReservationPGFixture(t)
	from, to := reservationPGTimes(t, f)
	r := createReservationPG(t, f, svc, f.userID, f.places[0], from, to)
	script, err := os.ReadFile(filepath.Join("..", "..", "SQL_Scripts", "a07_reservations.sql"))
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := f.pool.Exec(f.ctx, string(script), pgx.QueryExecModeSimpleProtocol); err != nil {
			t.Fatal(err)
		}
	}
	stored, err := svc.GetReservation(f.ctx, f.db, r.ReservationID)
	if err != nil || stored.Status != "pending" || !stored.StartsAt.Equal(from) || reservationPGAuditCount(t, f, r.ReservationID) != 1 {
		t.Fatalf("migration changed data=%+v %v", stored, err)
	}
	if _, err := svc.ConfirmReservation(f.ctx, f.db, r.ReservationID); err != nil {
		t.Fatal(err)
	}
	if reservationPGAuditCount(t, f, r.ReservationID) != 2 {
		t.Fatal("repeat migration duplicated audit triggers")
	}
}

func TestReservationPGRawConfirmationRechecksDeadlineAfterPlaceLockWait(t *testing.T) {
	f, svc := newReservationPGFixture(t)
	var from time.Time
	if err := f.pool.QueryRow(f.ctx, "SELECT clock_timestamp()+INTERVAL '700 milliseconds'").Scan(&from); err != nil {
		t.Fatal(err)
	}
	r := createReservationPG(t, f, svc, f.userID, f.places[0], from, from.Add(time.Hour))
	controller, err := f.pool.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer controller.Rollback(f.ctx)
	if _, err := controller.Exec(f.ctx, "SELECT place_id FROM places WHERE place_id=$1 FOR UPDATE", r.PlaceID); err != nil {
		t.Fatal(err)
	}
	confirmed := make(chan error, 1)
	go func() {
		_, err := f.pool.Exec(f.ctx, "UPDATE reservations SET status='confirmed' WHERE reservation_id=$1", r.ReservationID)
		confirmed <- err
	}()
	waitPlacePGBlockedRequest(t, f)
	var beganBeforeDeadline bool
	if err := f.pool.QueryRow(f.ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE datname=current_database() AND wait_event_type='Lock' AND query ILIKE 'UPDATE reservations SET status=%' AND query_start<$1)`, from).Scan(&beganBeforeDeadline); err != nil || !beganBeforeDeadline {
		t.Fatalf("raw confirmation did not begin before the deadline: %v %v", beganBeforeDeadline, err)
	}
	ctx, cancel := context.WithTimeout(f.ctx, 3*time.Second)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var elapsed bool
		if err := f.pool.QueryRow(ctx, "SELECT clock_timestamp()>$1", from).Scan(&elapsed); err != nil {
			t.Fatal(err)
		}
		if elapsed {
			break
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			t.Fatal("deadline did not elapse while confirmation held a place-lock wait")
		}
	}
	if err := controller.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	var pgErr *pgconn.PgError
	if err := waitPlacePGResult(t, f.ctx, confirmed); !errors.As(err, &pgErr) || pgErr.Code != "23514" || pgErr.ConstraintName != "a07_reservation_state" {
		t.Fatalf("late raw confirmation should fail after the lock wait: %v", err)
	}
	stored, err := svc.GetReservation(f.ctx, f.db, r.ReservationID)
	if err != nil || stored.Status != "pending" || reservationPGAuditCount(t, f, r.ReservationID) != 1 {
		t.Fatalf("late confirmation changed reservation or audit: %+v %v", stored, err)
	}
}

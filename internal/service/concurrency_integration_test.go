//go:build integration

package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/repository"
)

// Build independent service/repository objects against the same PostgreSQL
// pool. Correctness must come from database locks and constraints, not shared
// Go service state; the same calls work across separate server instances.
func concurrencyPGReservations() ReservationUseCase {
	return NewReservationUseCase(repository.NewReservationRepository(repository.NewSessionRepository()), repository.NewUserRepository(), repository.NewZoneRepository(), time.Now)
}

func concurrencyPGSessions() SessionUseCase {
	return NewSessionUseCase(repository.NewSessionRepository(), repository.NewUserRepository(), repository.NewTariffRepository(), repository.NewZoneRepository(), repository.NewMoneyRepository(), repository.NewAuditRepository())
}

func concurrencyPGRun(t *testing.T, count int, run func(int) error) []error {
	t.Helper()
	ready := make(chan struct{})
	results := make(chan error, count)
	var wg sync.WaitGroup
	for i := range count {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-ready
			results <- run(i)
		}()
	}
	close(ready)
	wg.Wait()
	close(results)
	errors := make([]error, 0, count)
	for err := range results {
		errors = append(errors, err)
	}
	return errors
}

func concurrencyPGCount(t *testing.T, f *sessionPGFixture, query string, want int, args ...any) {
	t.Helper()
	var count int
	if err := f.pool.QueryRow(f.ctx, query, args...).Scan(&count); err != nil || count != want {
		t.Fatalf("database count=%d want=%d err=%v query=%s", count, want, err, query)
	}
}

func concurrencyPGOneWinner(t *testing.T, results []error, conflict ...error) {
	t.Helper()
	winners := 0
	for _, err := range results {
		if err == nil {
			winners++
			continue
		}
		recognized := false
		for _, want := range conflict {
			recognized = recognized || errors.Is(err, want)
		}
		if !recognized {
			t.Fatalf("unexpected concurrent operation error: %v", err)
		}
	}
	if winners != 1 {
		t.Fatalf("got %d successful concurrent claims; want exactly one (results=%v)", winners, results)
	}
}

func concurrencyPGAssertInvariants(t *testing.T, f *sessionPGFixture) {
	t.Helper()
	for _, query := range []string{
		`SELECT count(*) FROM reservations a JOIN reservations b
		 ON a.reservation_id<b.reservation_id AND a.place_id=b.place_id
		 WHERE a.status IN ('pending','confirmed') AND b.status IN ('pending','confirmed')
		 AND tstzrange(a.starts_at,a.ends_at,'[)') && tstzrange(b.starts_at,b.ends_at,'[)')`,
		`SELECT count(*) FROM (SELECT place_id FROM sessions WHERE status='active' GROUP BY place_id HAVING count(*)>1) x`,
		`SELECT count(*) FROM (SELECT user_id FROM sessions WHERE status='active' GROUP BY user_id HAVING count(*)>1) x`,
		`SELECT count(*) FROM reservations r JOIN sessions s USING(place_id)
		 WHERE r.status IN ('pending','confirmed') AND s.status='active'
		 AND r.reservation_id IS DISTINCT FROM s.reservation_id
		 AND tstzrange(r.starts_at,r.ends_at,'[)') && tstzrange(s.started_at,
		 CASE WHEN s.planned_end_at<=clock_timestamp() THEN NULL ELSE s.planned_end_at END,'[)')`,
		`SELECT count(*) FROM (SELECT session_id FROM payments WHERE purpose='session' AND status='succeeded' GROUP BY session_id HAVING count(*)>1) x`,
		`SELECT count(*) FROM (SELECT payment_id,transaction_type FROM balance_transactions WHERE payment_id IS NOT NULL GROUP BY payment_id,transaction_type HAVING count(*)>1) x`,
		`SELECT count(*) FROM users WHERE balance<0`,
	} {
		concurrencyPGCount(t, f, query, 0)
	}
	// This function independently compares every stored balance with its real
	// ledger and raises an exception on a partially committed financial write.
	f.exec("SELECT assert_user_balance(user_id) FROM users")
}

func TestConcurrencyPGTenOverlappingReservationsHaveOneWinner(t *testing.T) {
	f, _ := newReservationPGFixture(t)
	from, to := reservationPGTimes(t, f)
	users := make([]int64, 10)
	for i := range users {
		users[i] = reservationPGOtherUser(t, f, fmt.Sprintf("a09-overlap-%d", i))
	}
	instances := []ReservationUseCase{concurrencyPGReservations(), concurrencyPGReservations()}
	results := concurrencyPGRun(t, len(users), func(i int) error {
		_, err := instances[i%len(instances)].CreateReservation(f.ctx, f.db, CreateReservationInput{UserID: users[i], PlaceID: f.places[0], StartsAt: from, EndsAt: to})
		return err
	})
	concurrencyPGOneWinner(t, results, ErrReservationConflict)
	concurrencyPGCount(t, f, "SELECT count(*) FROM reservations", 1)
	concurrencyPGCount(t, f, "SELECT count(*) FROM audit_log WHERE entity_name='reservations' AND operation='INSERT'", 1)
	concurrencyPGCount(t, f, "SELECT count(*) FROM payments", 0)
	concurrencyPGAssertInvariants(t, f)
}

func TestConcurrencyPGTenIndependentPlacesAllSucceed(t *testing.T) {
	f, _ := newReservationPGFixture(t)
	from, to := reservationPGTimes(t, f)
	users := make([]int64, len(f.places))
	for i := range users {
		users[i] = reservationPGOtherUser(t, f, fmt.Sprintf("a09-independent-%d", i))
	}
	instances := []ReservationUseCase{concurrencyPGReservations(), concurrencyPGReservations()}
	for _, err := range concurrencyPGRun(t, len(f.places), func(i int) error {
		_, err := instances[i%len(instances)].CreateReservation(f.ctx, f.db, CreateReservationInput{UserID: users[i], PlaceID: f.places[i], StartsAt: from, EndsAt: to})
		return err
	}) {
		if err != nil {
			t.Fatalf("independent place unexpectedly conflicted: %v", err)
		}
	}
	concurrencyPGCount(t, f, "SELECT count(*) FROM reservations", 10)
	concurrencyPGCount(t, f, "SELECT count(*) FROM audit_log WHERE entity_name='reservations' AND operation='INSERT'", 10)
	concurrencyPGAssertInvariants(t, f)
}

func TestConcurrencyPGSessionStartsKeepOnePaymentAndWalletDebit(t *testing.T) {
	for _, sameUser := range []bool{false, true} {
		t.Run(fmt.Sprintf("same-user=%v", sameUser), func(t *testing.T) {
			f := newSessionPGFixture(t, "75.25", "200")
			users, places := []int64{f.userID, f.userID}, []int64{f.places[0], f.places[1]}
			if !sameUser {
				users[1] = reservationPGOtherUser(t, f, "a09-wallet-race")
				places[1] = places[0]
				if _, err := f.balance.TopUp(f.ctx, f.db, users[1], "200", "card", "a09-other-funding"); err != nil {
					t.Fatal(err)
				}
			}
			instances := []SessionUseCase{concurrencyPGSessions(), concurrencyPGSessions()}
			results := concurrencyPGRun(t, 2, func(i int) error {
				_, err := instances[i].StartSession(f.ctx, f.db, users[i], places[i], f.tariff, 60, "", "balance")
				return err
			})
			want := ErrPlaceUnavailable
			if sameUser {
				want = ErrAlreadyActiveSession
			}
			concurrencyPGOneWinner(t, results, want)
			concurrencyPGCount(t, f, "SELECT count(*) FROM sessions WHERE status='active'", 1)
			concurrencyPGCount(t, f, "SELECT count(*) FROM payments WHERE purpose='session' AND method='balance' AND amount=75.25 AND status='succeeded'", 1)
			concurrencyPGCount(t, f, "SELECT count(*) FROM balance_transactions WHERE transaction_type='session_payment' AND amount=-75.25", 1)
			concurrencyPGCount(t, f, "SELECT count(*) FROM audit_log WHERE entity_name='sessions' AND operation='INSERT'", 1)
			var balance string
			if err := f.pool.QueryRow(f.ctx, "SELECT sum(balance)::text FROM users").Scan(&balance); err != nil {
				t.Fatal(err)
			}
			wantBalance := "124.75"
			if !sameUser {
				wantBalance = "324.75"
			}
			if balance != wantBalance {
				t.Fatalf("race charged more than once: total balance=%s want=%s", balance, wantBalance)
			}
			concurrencyPGAssertInvariants(t, f)
		})
	}
}

func TestConcurrencyPGReservationAndSessionSerializeBothOrders(t *testing.T) {
	for _, bookingFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("booking-first=%v", bookingFirst), func(t *testing.T) {
			f := newSessionPGFixture(t, "75.25", "200")
			owner := reservationPGOtherUser(t, f, "a09-mixed")
			from := time.Now().UTC().Add(5 * time.Minute)
			bookings := concurrencyPGReservations()
			booked, started := make(chan error, 1), make(chan error, 1)
			var release func()
			if bookingFirst {
				gate := &reservationPGCreateGate{ReservationRepository: repository.NewReservationRepository(repository.NewSessionRepository()), created: make(chan struct{}), release: make(chan struct{})}
				var once sync.Once
				release = func() { once.Do(func() { close(gate.release) }) }
				defer release()
				bookings = NewReservationUseCase(gate, repository.NewUserRepository(), repository.NewZoneRepository(), time.Now)
				go func() {
					_, err := bookings.CreateReservation(f.ctx, f.db, CreateReservationInput{UserID: owner, PlaceID: f.places[0], StartsAt: from, EndsAt: from.Add(time.Hour)})
					booked <- err
				}()
				waitPlacePGSignal(t, f.ctx, gate.created)
				go func() {
					_, err := concurrencyPGSessions().StartSession(f.ctx, f.db, f.userID, f.places[0], f.tariff, 60, "", "balance")
					started <- err
				}()
			} else {
				gate := &placePGSessionGate{SessionRepository: repository.NewSessionRepository(), inserted: make(chan struct{}), release: make(chan struct{})}
				var once sync.Once
				release = func() { once.Do(func() { close(gate.release) }) }
				defer release()
				sessions := NewSessionUseCase(gate, repository.NewUserRepository(), repository.NewTariffRepository(), repository.NewZoneRepository(), repository.NewMoneyRepository(), repository.NewAuditRepository())
				go func() {
					_, err := sessions.StartSession(f.ctx, f.db, f.userID, f.places[0], f.tariff, 60, "", "balance")
					started <- err
				}()
				waitPlacePGSignal(t, f.ctx, gate.inserted)
				go func() {
					_, err := bookings.CreateReservation(f.ctx, f.db, CreateReservationInput{UserID: owner, PlaceID: f.places[0], StartsAt: from, EndsAt: from.Add(time.Hour)})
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
				f.assertState("200.00", 0, 0, 0, 0)
				concurrencyPGCount(t, f, "SELECT count(*) FROM reservations", 1)
			} else {
				if sessionErr != nil || !errors.Is(bookingErr, ErrReservationConflict) {
					t.Fatalf("booking=%v session=%v", bookingErr, sessionErr)
				}
				f.assertState("124.75", 1, 1, 1, 1)
				concurrencyPGCount(t, f, "SELECT count(*) FROM reservations", 0)
			}
			concurrencyPGAssertInvariants(t, f)
		})
	}
}

type concurrencyPGReservationGate struct {
	repository.ReservationRepository
	beforeCreate     bool
	reached, release chan struct{}
}

func (g *concurrencyPGReservationGate) wait(ctx context.Context) error {
	close(g.reached)
	select {
	case <-g.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (g *concurrencyPGReservationGate) CreateReservation(ctx context.Context, db database.DB, r *model.Reservation) (int64, error) {
	if g.beforeCreate {
		if err := g.wait(ctx); err != nil {
			return 0, err
		}
	}
	return g.ReservationRepository.CreateReservation(ctx, db, r)
}

func (g *concurrencyPGReservationGate) UpdateReservation(ctx context.Context, db database.DB, r *model.Reservation) error {
	if err := g.ReservationRepository.UpdateReservation(ctx, db, r); err != nil {
		return err
	}
	return g.wait(ctx)
}

func TestConcurrencyPGCancellationAndCreationSerializeBothOrders(t *testing.T) {
	for _, cancellationFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancel-first=%v", cancellationFirst), func(t *testing.T) {
			f, bookings := newReservationPGFixture(t)
			from, to := reservationPGTimes(t, f)
			old := createReservationPG(t, f, bookings, f.userID, f.places[0], from, to)
			newOwner := reservationPGOtherUser(t, f, "a09-replacement")
			gate := &concurrencyPGReservationGate{ReservationRepository: repository.NewReservationRepository(repository.NewSessionRepository()), beforeCreate: !cancellationFirst, reached: make(chan struct{}), release: make(chan struct{})}
			var once sync.Once
			release := func() { once.Do(func() { close(gate.release) }) }
			defer release()
			gated := NewReservationUseCase(gate, repository.NewUserRepository(), repository.NewZoneRepository(), time.Now)
			cancelled, created := make(chan error, 1), make(chan error, 1)
			create := func(svc ReservationUseCase) {
				_, err := svc.CreateReservation(f.ctx, f.db, CreateReservationInput{UserID: newOwner, PlaceID: old.PlaceID, StartsAt: from, EndsAt: to})
				created <- err
			}
			cancel := func(svc ReservationUseCase) {
				_, err := svc.CancelReservation(f.ctx, f.db, old.ReservationID)
				cancelled <- err
			}
			if cancellationFirst {
				go cancel(gated)
				waitPlacePGSignal(t, f.ctx, gate.reached)
				go create(bookings)
			} else {
				go create(gated)
				waitPlacePGSignal(t, f.ctx, gate.reached)
				go cancel(bookings)
			}
			waitPlacePGBlockedRequest(t, f)
			release()
			cancelErr, createErr := waitPlacePGResult(t, f.ctx, cancelled), waitPlacePGResult(t, f.ctx, created)
			if cancelErr != nil {
				t.Fatal(cancelErr)
			}
			wantRows, wantAudits := 1, 2
			if cancellationFirst {
				if createErr != nil {
					t.Fatal(createErr)
				}
				wantRows, wantAudits = 2, 3
			} else if !errors.Is(createErr, ErrReservationConflict) {
				t.Fatalf("create before cancellation must conflict: %v", createErr)
			}
			concurrencyPGCount(t, f, "SELECT count(*) FROM reservations", wantRows)
			concurrencyPGCount(t, f, "SELECT count(*) FROM reservations WHERE reservation_id=$1 AND status='cancelled'", 1, old.ReservationID)
			concurrencyPGCount(t, f, "SELECT count(*) FROM audit_log WHERE entity_name='reservations'", wantAudits)
			concurrencyPGAssertInvariants(t, f)
		})
	}
}

func TestConcurrencyPGReschedulingIntoOneIntervalHasOneWinner(t *testing.T) {
	f, bookings := newReservationPGFixture(t)
	from, to := reservationPGTimes(t, f)
	other := reservationPGOtherUser(t, f, "a09-reschedule")
	first := createReservationPG(t, f, bookings, f.userID, f.places[0], from, to)
	second := createReservationPG(t, f, bookings, other, f.places[0], from.Add(2*time.Hour), to.Add(2*time.Hour))
	targetFrom, targetTo := from.Add(4*time.Hour), to.Add(4*time.Hour)
	rows := []*model.Reservation{first, second}
	instances := []ReservationUseCase{concurrencyPGReservations(), concurrencyPGReservations()}
	results := concurrencyPGRun(t, 2, func(i int) error {
		_, err := instances[i].UpdateReservation(f.ctx, f.db, rows[i].ReservationID, UpdateReservationInput{StartsAt: &targetFrom, EndsAt: &targetTo})
		return err
	})
	concurrencyPGOneWinner(t, results, ErrReservationConflict)
	concurrencyPGCount(t, f, "SELECT count(*) FROM reservations WHERE starts_at=$1 AND ends_at=$2", 1, targetFrom, targetTo)
	concurrencyPGCount(t, f, "SELECT count(*) FROM reservations WHERE (reservation_id=$1 AND starts_at=$2 AND ends_at=$3) OR (reservation_id=$4 AND starts_at=$5 AND ends_at=$6)", 1, first.ReservationID, first.StartsAt, first.EndsAt, second.ReservationID, second.StartsAt, second.EndsAt)
	concurrencyPGCount(t, f, "SELECT count(*) FROM audit_log WHERE entity_name='reservations' AND operation='UPDATE'", 1)
	concurrencyPGCount(t, f, "SELECT count(*) FROM reservations", 2)
	concurrencyPGAssertInvariants(t, f)
}

func TestConcurrencyPGOpposingPlaceMovesUseConsistentLockOrder(t *testing.T) {
	f, bookings := newReservationPGFixture(t)
	from, to := reservationPGTimes(t, f)
	other := reservationPGOtherUser(t, f, "a09-opposing-move")
	first := createReservationPG(t, f, bookings, f.userID, f.places[0], from, to)
	second := createReservationPG(t, f, bookings, other, f.places[1], from, to)
	rows, targets := []*model.Reservation{first, second}, []int64{second.PlaceID, first.PlaceID}
	instances := []ReservationUseCase{concurrencyPGReservations(), concurrencyPGReservations()}
	for _, err := range concurrencyPGRun(t, 2, func(i int) error {
		_, err := instances[i].UpdateReservation(f.ctx, f.db, rows[i].ReservationID, UpdateReservationInput{PlaceID: &targets[i]})
		return err
	}) {
		if !errors.Is(err, ErrReservationConflict) {
			t.Fatalf("opposing move must conflict without a deadlock: %v", err)
		}
	}
	concurrencyPGCount(t, f, "SELECT count(*) FROM reservations WHERE (reservation_id=$1 AND place_id=$2) OR (reservation_id=$3 AND place_id=$4)", 2, first.ReservationID, first.PlaceID, second.ReservationID, second.PlaceID)
	concurrencyPGCount(t, f, "SELECT count(*) FROM audit_log WHERE entity_name='reservations' AND operation='UPDATE'", 0)
	concurrencyPGAssertInvariants(t, f)
}

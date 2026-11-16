package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type reservationUnitTx struct {
	pgx.Tx
	commits, rollbacks int
	commitErr          error
}

func (tx *reservationUnitTx) Commit(context.Context) error   { tx.commits++; return tx.commitErr }
func (tx *reservationUnitTx) Rollback(context.Context) error { tx.rollbacks++; return nil }

type reservationUnitDB struct {
	database.DB
	tx       *reservationUnitTx
	beginErr error
	begins   int
}

func (db *reservationUnitDB) Begin(context.Context) (pgx.Tx, error) {
	db.begins++
	return db.tx, db.beginErr
}

type reservationUnitRepo struct {
	repository.ReservationRepository
	create func(database.DB, *model.Reservation) (int64, error)
	get    func(database.DB, int64) (*model.Reservation, error)
	lock   func(database.DB, int64) (*model.Reservation, error)
	list   func(database.DB, repository.ReservationFilter) ([]*model.Reservation, error)
	used   func(database.DB, int64) (bool, error)
	update func(database.DB, *model.Reservation) error
}

func (r *reservationUnitRepo) CreateReservation(_ context.Context, db database.DB, v *model.Reservation) (int64, error) {
	return r.create(db, v)
}
func (r *reservationUnitRepo) GetReservationByID(_ context.Context, db database.DB, id int64) (*model.Reservation, error) {
	return r.get(db, id)
}
func (r *reservationUnitRepo) GetReservationByIDForUpdate(_ context.Context, db database.DB, id int64) (*model.Reservation, error) {
	return r.lock(db, id)
}
func (r *reservationUnitRepo) ListReservations(_ context.Context, db database.DB, f repository.ReservationFilter) ([]*model.Reservation, error) {
	return r.list(db, f)
}
func (r *reservationUnitRepo) ReservationHasSession(_ context.Context, db database.DB, id int64) (bool, error) {
	return r.used(db, id)
}
func (r *reservationUnitRepo) UpdateReservation(_ context.Context, db database.DB, v *model.Reservation) error {
	return r.update(db, v)
}

type reservationUnitUsers struct {
	repository.UserRepository
	lock func(database.DB, int64) (*model.User, error)
}

func (r *reservationUnitUsers) GetByIDForUpdate(_ context.Context, db database.DB, id int64) (*model.User, error) {
	return r.lock(db, id)
}

type reservationUnitZones struct {
	repository.ZoneRepository
	place  func(database.DB, int64) (*model.Place, error)
	zone   func(database.DB, int64) (*model.Zone, error)
	device func(database.DB, int64) (*model.Device, error)
}

func (r *reservationUnitZones) GetPlaceByIDForUpdate(_ context.Context, db database.DB, id int64) (*model.Place, error) {
	return r.place(db, id)
}
func (r *reservationUnitZones) GetZoneByID(_ context.Context, db database.DB, id int64) (*model.Zone, error) {
	return r.zone(db, id)
}
func (r *reservationUnitZones) GetDeviceByPlace(_ context.Context, db database.DB, id int64) (*model.Device, error) {
	return r.device(db, id)
}

type reservationUnitHarness struct {
	db     *reservationUnitDB
	repo   *reservationUnitRepo
	users  *reservationUnitUsers
	zones  *reservationUnitZones
	now    time.Time
	stored model.Reservation
	events []string
	writes int
}

func newReservationUnitHarness() *reservationUnitHarness {
	now := time.Date(2026, time.November, 16, 12, 0, 0, 0, time.UTC)
	h := &reservationUnitHarness{db: &reservationUnitDB{tx: &reservationUnitTx{}}, now: now,
		stored: model.Reservation{ReservationID: 9, UserID: 7, PlaceID: 20, StartsAt: now.Add(time.Hour), EndsAt: now.Add(2 * time.Hour), Status: "pending", Note: sql.NullString{String: "original", Valid: true}, CreatedAt: now, UpdatedAt: sql.NullTime{Time: now, Valid: true}}}
	h.users = &reservationUnitUsers{lock: func(db database.DB, id int64) (*model.User, error) {
		h.record(db, fmt.Sprintf("user:%d", id))
		return &model.User{UserID: id, Status: "active"}, nil
	}}
	h.zones = &reservationUnitZones{
		place: func(db database.DB, id int64) (*model.Place, error) {
			h.record(db, fmt.Sprintf("place:%d", id))
			return &model.Place{PlaceID: id, ZoneID: 3, Status: "active"}, nil
		},
		zone: func(db database.DB, id int64) (*model.Zone, error) {
			h.record(db, "zone")
			return &model.Zone{ZoneID: id, IsActive: true}, nil
		},
		device: func(db database.DB, id int64) (*model.Device, error) {
			h.record(db, "device")
			return &model.Device{DeviceID: 5, PlaceID: id, Status: "working"}, nil
		},
	}
	h.repo = &reservationUnitRepo{
		get: func(db database.DB, id int64) (*model.Reservation, error) {
			h.events = append(h.events, "read")
			v := h.stored
			return &v, nil
		},
		lock: func(db database.DB, id int64) (*model.Reservation, error) {
			h.record(db, "reservation")
			v := h.stored
			return &v, nil
		},
		used: func(db database.DB, id int64) (bool, error) { h.record(db, "usage"); return false, nil },
		create: func(db database.DB, v *model.Reservation) (int64, error) {
			h.record(db, "create")
			h.writes++
			v.CreatedAt = h.now
			v.UpdatedAt = sql.NullTime{Time: h.now, Valid: true}
			h.stored = *v
			return 9, nil
		},
		update: func(db database.DB, v *model.Reservation) error {
			h.record(db, "update")
			h.writes++
			v.UpdatedAt = sql.NullTime{Time: h.now.Add(time.Second), Valid: true}
			h.stored = *v
			return nil
		},
		list: func(db database.DB, f repository.ReservationFilter) ([]*model.Reservation, error) {
			v := h.stored
			return []*model.Reservation{&v}, nil
		},
	}
	return h
}
func (h *reservationUnitHarness) record(db database.DB, event string) {
	if db != h.db.tx {
		panic("reservation write escaped transaction")
	}
	h.events = append(h.events, event)
}
func (h *reservationUnitHarness) service() ReservationUseCase {
	return NewReservationUseCase(h.repo, h.users, h.zones, func() time.Time { return h.now })
}
func (h *reservationUnitHarness) input() CreateReservationInput {
	return CreateReservationInput{UserID: 7, PlaceID: 20, StartsAt: h.now.Add(time.Hour), EndsAt: h.now.Add(2 * time.Hour)}
}
func reservationUnitText(v string) *string       { return &v }
func reservationUnitID(v int64) *int64           { return &v }
func reservationUnitTime(v time.Time) *time.Time { return &v }

func TestReservationCreateIsPendingAtomicAndNormalizesTime(t *testing.T) {
	for _, note := range []*string{nil, reservationUnitText(""), reservationUnitText("  customer note  ")} {
		h := newReservationUnitHarness()
		input := h.input()
		input.Note = note
		input.StartsAt = input.StartsAt.In(time.FixedZone("offset", 3*60*60)).Add(123 * time.Nanosecond)
		got, err := h.service().CreateReservation(context.Background(), h.db, input)
		if err != nil || got.ReservationID != 9 || got.Status != "pending" || got.UserID != 7 || got.PlaceID != 20 || got.StartsAt.Location() != time.UTC || got.StartsAt.Nanosecond()%1000 != 0 || got.CreatedAt.IsZero() || !got.UpdatedAt.Valid || h.db.tx.commits != 1 || h.writes != 1 {
			t.Fatalf("create=%+v err=%v writes=%d", got, err, h.writes)
		}
		if got.Note.Valid != (note != nil) || (note != nil && got.Note.String != *note) {
			t.Fatalf("note changed: %+v", got.Note)
		}
		if len(h.events) < 3 || h.events[0] != "user:7" || h.events[1] != "place:20" || h.events[len(h.events)-1] != "create" {
			t.Fatalf("create lock order: %v", h.events)
		}
	}
}

func TestReservationCreateRejectsInvalidInputBeforeStorage(t *testing.T) {
	h := newReservationUnitHarness()
	valid := h.input()
	for _, tc := range []struct {
		input CreateReservationInput
		want  error
	}{
		{CreateReservationInput{}, ErrInvalidReservationData},
		{CreateReservationInput{UserID: -1, PlaceID: 20, StartsAt: valid.StartsAt, EndsAt: valid.EndsAt}, ErrInvalidReservationData},
		{CreateReservationInput{UserID: 7, PlaceID: 0, StartsAt: valid.StartsAt, EndsAt: valid.EndsAt}, ErrInvalidReservationData},
		{CreateReservationInput{UserID: 7, PlaceID: 20, StartsAt: valid.StartsAt, EndsAt: valid.StartsAt}, ErrInvalidReservationInterval},
		{CreateReservationInput{UserID: 7, PlaceID: 20, StartsAt: valid.EndsAt, EndsAt: valid.StartsAt}, ErrInvalidReservationInterval},
		{CreateReservationInput{UserID: 7, PlaceID: 20, StartsAt: h.now.Add(-time.Second), EndsAt: valid.EndsAt}, ErrInvalidReservationInterval},
		{CreateReservationInput{UserID: 7, PlaceID: 20, StartsAt: valid.StartsAt, EndsAt: valid.StartsAt.Add(31 * 24 * time.Hour)}, ErrInvalidReservationInterval},
		{CreateReservationInput{UserID: 7, PlaceID: 20, StartsAt: valid.StartsAt, EndsAt: valid.EndsAt, Note: reservationUnitText("bad\x00note")}, ErrInvalidReservationData},
	} {
		h := newReservationUnitHarness()
		if _, err := h.service().CreateReservation(context.Background(), h.db, tc.input); !errors.Is(err, tc.want) || h.db.begins != 0 {
			t.Fatalf("input %+v err=%v begins=%d", tc.input, err, h.db.begins)
		}
	}
}

func TestReservationCreateChecksMissingAndInactiveResources(t *testing.T) {
	for _, stage := range []string{"missing user", "blocked user", "missing place", "inactive place", "missing zone", "inactive zone", "missing device", "broken device"} {
		t.Run(stage, func(t *testing.T) {
			h := newReservationUnitHarness()
			want := ErrReservationUnavailable
			switch stage {
			case "missing user":
				h.users.lock = func(database.DB, int64) (*model.User, error) { return nil, pgx.ErrNoRows }
				want = ErrUserNotFound
			case "blocked user":
				h.users.lock = func(database.DB, int64) (*model.User, error) { return &model.User{UserID: 7, Status: "blocked"}, nil }
				want = ErrReservationUserInactive
			case "missing place":
				h.zones.place = func(database.DB, int64) (*model.Place, error) { return nil, pgx.ErrNoRows }
				want = ErrPlaceNotFound
			case "inactive place":
				h.zones.place = func(database.DB, int64) (*model.Place, error) {
					return &model.Place{PlaceID: 20, ZoneID: 3, Status: "maintenance"}, nil
				}
			case "missing zone":
				h.zones.zone = func(database.DB, int64) (*model.Zone, error) { return nil, pgx.ErrNoRows }
				want = ErrZoneNotFound
			case "inactive zone":
				h.zones.zone = func(database.DB, int64) (*model.Zone, error) { return &model.Zone{ZoneID: 3, IsActive: false}, nil }
			case "missing device":
				h.zones.device = func(database.DB, int64) (*model.Device, error) { return nil, pgx.ErrNoRows }
			case "broken device":
				h.zones.device = func(database.DB, int64) (*model.Device, error) { return &model.Device{Status: "maintenance"}, nil }
			}
			if _, err := h.service().CreateReservation(context.Background(), h.db, h.input()); !errors.Is(err, want) || h.db.tx.commits != 0 || h.db.tx.rollbacks == 0 || h.writes != 0 {
				t.Fatalf("stage=%s err=%v", stage, err)
			}
		})
	}
}

func TestReservationGetListAndValidation(t *testing.T) {
	h := newReservationUnitHarness()
	filter := ReservationFilter{Limit: 10, Offset: 2, UserID: reservationUnitID(7), PlaceID: reservationUnitID(20), Status: reservationUnitText("confirmed")}
	h.repo.list = func(_ database.DB, got repository.ReservationFilter) ([]*model.Reservation, error) {
		if got.Limit != 10 || got.Offset != 2 || *got.UserID != 7 || *got.PlaceID != 20 || *got.Status != "confirmed" {
			t.Fatalf("filter: %+v", got)
		}
		return nil, nil
	}
	if list, err := h.service().ListReservations(context.Background(), nil, filter); err != nil || list == nil || len(list) != 0 {
		t.Fatalf("list=%#v err=%v", list, err)
	}
	if got, err := h.service().GetReservation(context.Background(), nil, 9); err != nil || got.ReservationID != 9 {
		t.Fatalf("get=%+v %v", got, err)
	}
	for _, id := range []int64{0, -1} {
		if _, err := h.service().GetReservation(context.Background(), nil, id); !errors.Is(err, ErrInvalidReservationID) {
			t.Fatal(err)
		}
	}
	for _, f := range []ReservationFilter{{}, {Limit: 101}, {Limit: 50, Offset: -1}} {
		if _, err := h.service().ListReservations(context.Background(), nil, f); !errors.Is(err, ErrInvalidPagination) {
			t.Fatalf("pagination: %v", err)
		}
	}
	for _, f := range []ReservationFilter{{Limit: 50, UserID: reservationUnitID(0)}, {Limit: 50, PlaceID: reservationUnitID(-1)}, {Limit: 50, Status: reservationUnitText("unknown")}} {
		if _, err := h.service().ListReservations(context.Background(), nil, f); !errors.Is(err, ErrInvalidReservationFilter) {
			t.Fatalf("filter: %v", err)
		}
	}
}

func TestReservationPatchPreservesFieldsAndLocksParentsInOrder(t *testing.T) {
	for _, tc := range []struct {
		input     UpdateReservationInput
		wantNote  sql.NullString
		wantPlace int64
	}{
		{UpdateReservationInput{NoteSet: true}, sql.NullString{}, 20},
		{UpdateReservationInput{Note: reservationUnitText("")}, sql.NullString{String: "", Valid: true}, 20},
		{UpdateReservationInput{PlaceID: reservationUnitID(10)}, sql.NullString{String: "original", Valid: true}, 10},
	} {
		h := newReservationUnitHarness()
		original := h.stored
		got, err := h.service().UpdateReservation(context.Background(), h.db, 9, tc.input)
		if err != nil || got.Note != tc.wantNote || got.PlaceID != tc.wantPlace || !got.StartsAt.Equal(original.StartsAt) || !got.EndsAt.Equal(original.EndsAt) || got.Status != "pending" || got.UserID != original.UserID || h.db.tx.commits != 1 {
			t.Fatalf("PATCH=%+v err=%v", got, err)
		}
		locks := []string{}
		for _, event := range h.events {
			if event == "user:7" || event == "place:10" || event == "place:20" || event == "reservation" {
				locks = append(locks, event)
			}
		}
		want := []string{"user:7", "place:20", "reservation"}
		if tc.wantPlace == 10 {
			want = []string{"user:7", "place:10", "place:20", "reservation"}
		}
		if !reflect.DeepEqual(locks, want) {
			t.Fatalf("lock order=%v want=%v", locks, want)
		}
	}
	for _, mutate := range []func(*model.Reservation){func(v *model.Reservation) { v.PlaceID = 30 }, func(v *model.Reservation) { v.UserID = 8 }} {
		h := newReservationUnitHarness()
		h.repo.lock = func(database.DB, int64) (*model.Reservation, error) { v := h.stored; mutate(&v); return &v, nil }
		if _, err := h.service().UpdateReservation(context.Background(), h.db, 9, UpdateReservationInput{Note: reservationUnitText("changed")}); !errors.Is(err, ErrReservationStateConflict) || h.writes != 0 || h.db.tx.commits != 0 {
			t.Fatalf("stale PATCH: %v", err)
		}
	}
}

func TestReservationActionsAreIdempotentAndCancellationAllowsCleanup(t *testing.T) {
	for _, status := range []string{"pending", "confirmed"} {
		h := newReservationUnitHarness()
		h.stored.Status = status
		got, err := h.service().ConfirmReservation(context.Background(), h.db, 9)
		wantWrites := 1
		if status == "confirmed" {
			wantWrites = 0
		}
		if err != nil || got.Status != "confirmed" || h.writes != wantWrites {
			t.Fatalf("confirm %s: %+v %v writes=%d", status, got, err, h.writes)
		}
	}
	for _, status := range []string{"pending", "confirmed", "cancelled"} {
		h := newReservationUnitHarness()
		h.stored.Status = status
		h.users.lock = func(database.DB, int64) (*model.User, error) { return &model.User{UserID: 7, Status: "blocked"}, nil }
		h.zones.zone = func(database.DB, int64) (*model.Zone, error) { return &model.Zone{IsActive: false}, nil }
		h.zones.device = func(database.DB, int64) (*model.Device, error) { return nil, pgx.ErrNoRows }
		got, err := h.service().CancelReservation(context.Background(), h.db, 9)
		wantWrites := 1
		if status == "cancelled" {
			wantWrites = 0
		}
		if err != nil || got.Status != "cancelled" || h.writes != wantWrites {
			t.Fatalf("cancel %s: %+v %v writes=%d", status, got, err, h.writes)
		}
	}
}

func TestReservationTerminalUsedAndElapsedRules(t *testing.T) {
	for _, status := range []string{"cancelled", "completed", "no_show"} {
		h := newReservationUnitHarness()
		h.stored.Status = status
		if _, err := h.service().UpdateReservation(context.Background(), h.db, 9, UpdateReservationInput{Note: reservationUnitText("changed")}); !errors.Is(err, ErrReservationStateConflict) || h.writes != 0 {
			t.Fatalf("terminal %s: %v", status, err)
		}
	}
	for _, action := range []string{"patch", "confirm", "cancel"} {
		h := newReservationUnitHarness()
		h.repo.used = func(database.DB, int64) (bool, error) { return true, nil }
		var err error
		switch action {
		case "patch":
			_, err = h.service().UpdateReservation(context.Background(), h.db, 9, UpdateReservationInput{Note: reservationUnitText("changed")})
		case "confirm":
			_, err = h.service().ConfirmReservation(context.Background(), h.db, 9)
		case "cancel":
			_, err = h.service().CancelReservation(context.Background(), h.db, 9)
		}
		if !errors.Is(err, ErrReservationStateConflict) || h.writes != 0 {
			t.Fatalf("used %s: %v", action, err)
		}
	}
	for _, status := range []string{"completed", "no_show"} {
		h := newReservationUnitHarness()
		h.stored.Status = "confirmed"
		h.stored.StartsAt = h.now.Add(-2 * time.Hour)
		h.stored.EndsAt = h.now.Add(-time.Hour)
		if got, err := h.service().UpdateReservation(context.Background(), h.db, 9, UpdateReservationInput{Status: &status}); err != nil || got.Status != status {
			t.Fatalf("outcome %s: %+v %v", status, got, err)
		}
	}
	h := newReservationUnitHarness()
	h.stored.StartsAt = h.now.Add(-time.Minute)
	if _, err := h.service().UpdateReservation(context.Background(), h.db, 9, UpdateReservationInput{PlaceID: reservationUnitID(10)}); !errors.Is(err, ErrReservationStateConflict) {
		t.Fatalf("moving begun reservation: %v", err)
	}
	if _, err := h.service().UpdateReservation(context.Background(), h.db, 9, UpdateReservationInput{Note: reservationUnitText("late note")}); err != nil {
		t.Fatalf("note-only open reservation: %v", err)
	}
	for _, input := range []UpdateReservationInput{{}, {Status: reservationUnitText("confirmed")}, {Status: reservationUnitText("cancelled")}, {Status: reservationUnitText("no_show"), Note: reservationUnitText("mixed")}} {
		h := newReservationUnitHarness()
		if _, err := h.service().UpdateReservation(context.Background(), h.db, 9, input); !errors.Is(err, ErrInvalidReservationData) {
			t.Fatalf("invalid PATCH %+v: %v", input, err)
		}
	}
}

func TestReservationFailuresRollBackWithoutEscapingErrors(t *testing.T) {
	failure := errors.New("storage unavailable")
	for _, stage := range []string{"begin", "read", "user", "place", "lock", "usage", "update", "commit"} {
		t.Run(stage, func(t *testing.T) {
			h := newReservationUnitHarness()
			switch stage {
			case "begin":
				h.db.beginErr = failure
			case "read":
				h.repo.get = func(database.DB, int64) (*model.Reservation, error) { return nil, failure }
			case "user":
				h.users.lock = func(database.DB, int64) (*model.User, error) { return nil, failure }
			case "place":
				h.zones.place = func(database.DB, int64) (*model.Place, error) { return nil, failure }
			case "lock":
				h.repo.lock = func(database.DB, int64) (*model.Reservation, error) { return nil, failure }
			case "usage":
				h.repo.used = func(database.DB, int64) (bool, error) { return false, failure }
			case "update":
				h.repo.update = func(database.DB, *model.Reservation) error { return failure }
			case "commit":
				h.db.tx.commitErr = failure
			}
			if _, err := h.service().UpdateReservation(context.Background(), h.db, 9, UpdateReservationInput{Note: reservationUnitText("changed")}); !errors.Is(err, failure) || (stage != "begin" && h.db.tx.rollbacks == 0) || (stage != "commit" && h.db.tx.commits != 0) {
				t.Fatalf("stage=%s err=%v commits=%d rollback=%d", stage, err, h.db.tx.commits, h.db.tx.rollbacks)
			}
		})
	}
}

func TestReservationPostgresErrorsHaveDomainMeaning(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want error
	}{
		{&pgconn.PgError{Code: "23P01", ConstraintName: "ex_reservations_no_overlap"}, ErrReservationConflict},
		{&pgconn.PgError{Code: "23514", ConstraintName: "a07_reservation_state"}, ErrReservationStateConflict},
		{&pgconn.PgError{Code: "23514", ConstraintName: "ck_reservation_time"}, ErrInvalidReservationInterval},
		{&pgconn.PgError{Code: "23503", ConstraintName: "reservations_user_id_fkey"}, ErrUserNotFound},
		{&pgconn.PgError{Code: "23503", ConstraintName: "reservations_place_id_fkey"}, ErrPlaceNotFound},
		{&pgconn.PgError{Code: "40001"}, ErrTransactionRetryable}, {&pgconn.PgError{Code: "40P01"}, ErrTransactionRetryable},
	} {
		h := newReservationUnitHarness()
		h.repo.create = func(database.DB, *model.Reservation) (int64, error) { return 0, tc.err }
		if _, err := h.service().CreateReservation(context.Background(), h.db, h.input()); !errors.Is(err, tc.want) {
			t.Fatalf("map %v: %v", tc.err, err)
		}
	}
	h := newReservationUnitHarness()
	h.repo.get = func(database.DB, int64) (*model.Reservation, error) { return nil, pgx.ErrNoRows }
	if _, err := h.service().GetReservation(context.Background(), nil, 9); !errors.Is(err, ErrReservationNotFound) {
		t.Fatalf("missing: %v", err)
	}
}

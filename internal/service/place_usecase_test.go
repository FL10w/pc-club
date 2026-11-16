package service

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"testing"
	"time"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type placeUnitTx struct {
	pgx.Tx
	commits, rollbacks int
	commitErr          error
}

func (tx *placeUnitTx) Commit(context.Context) error   { tx.commits++; return tx.commitErr }
func (tx *placeUnitTx) Rollback(context.Context) error { tx.rollbacks++; return nil }

type placeUnitDB struct {
	database.DB
	tx       *placeUnitTx
	beginErr error
}

func (db *placeUnitDB) Begin(context.Context) (pgx.Tx, error) { return db.tx, db.beginErr }

// Unexpected calls panic; the tests exercise service decisions without SQL.
type placeUnitRepo struct {
	repository.ZoneRepository
	zone   func(database.DB, int64) (*model.Zone, error)
	create func(database.DB, *model.Place) (int64, error)
	get    func(database.DB, int64) (*model.Place, error)
	list   func(database.DB, repository.PlaceFilter) ([]*model.Place, error)
	lock   func(database.DB, int64) (*model.Place, error)
	usage  func(database.DB, int64) (repository.PlaceUsage, error)
	update func(database.DB, *model.Place) error
	delete func(database.DB, int64) error
}

func (r *placeUnitRepo) GetZoneByID(_ context.Context, db database.DB, id int64) (*model.Zone, error) {
	if r.zone == nil {
		return &model.Zone{ZoneID: id, IsActive: true}, nil
	}
	return r.zone(db, id)
}
func (r *placeUnitRepo) CreatePlace(_ context.Context, db database.DB, p *model.Place) (int64, error) {
	return r.create(db, p)
}
func (r *placeUnitRepo) GetPlaceByID(_ context.Context, db database.DB, id int64) (*model.Place, error) {
	return r.get(db, id)
}
func (r *placeUnitRepo) ListPlaces(_ context.Context, db database.DB, filter repository.PlaceFilter) ([]*model.Place, error) {
	return r.list(db, filter)
}
func (r *placeUnitRepo) GetPlaceByIDForUpdate(_ context.Context, db database.DB, id int64) (*model.Place, error) {
	return r.lock(db, id)
}
func (r *placeUnitRepo) GetPlaceUsage(_ context.Context, db database.DB, id int64) (repository.PlaceUsage, error) {
	if r.usage == nil {
		return repository.PlaceUsage{}, nil
	}
	return r.usage(db, id)
}
func (r *placeUnitRepo) UpdatePlace(_ context.Context, db database.DB, p *model.Place) error {
	return r.update(db, p)
}
func (r *placeUnitRepo) DeletePlace(_ context.Context, db database.DB, id int64) error {
	return r.delete(db, id)
}

func placeInt64(value int64) *int64    { return &value }
func placeNumber(value int) *int       { return &value }
func placeStatus(value string) *string { return &value }

func TestPlaceCreateDefaultsAndDoesNotRequireAComputer(t *testing.T) {
	for _, status := range []*string{nil, placeStatus("active"), placeStatus("maintenance"), placeStatus("retired")} {
		wantStatus := "active"
		if status != nil {
			wantStatus = *status
		}
		repo := &placeUnitRepo{
			zone: func(_ database.DB, id int64) (*model.Zone, error) {
				if id != 7 {
					t.Fatalf("wrong zone ID: %d", id)
				}
				return &model.Zone{ZoneID: 7}, nil
			},
			create: func(_ database.DB, p *model.Place) (int64, error) {
				if p.ZoneID != 7 || p.PlaceNumber != 2147483647 || p.Status != wantStatus {
					t.Fatalf("wrong create data: %+v", p)
				}
				p.CreatedAt = time.Now().UTC()
				p.UpdatedAt = sql.NullTime{Time: p.CreatedAt, Valid: true}
				return 23, nil
			},
		}
		got, err := NewPlaceUseCase(repo).CreatePlace(context.Background(), nil, CreatePlaceInput{ZoneID: 7, PlaceNumber: 2147483647, Status: status})
		if err != nil || got == nil || got.PlaceID != 23 || got.Status != wantStatus || got.CreatedAt.IsZero() || !got.UpdatedAt.Valid {
			t.Fatalf("created place: %+v, %v", got, err)
		}
	}
}

func TestPlaceCreateRejectsInvalidDataBeforeStorage(t *testing.T) {
	for _, input := range []CreatePlaceInput{
		{}, {ZoneID: -1, PlaceNumber: 1}, {ZoneID: 1, PlaceNumber: 0}, {ZoneID: 1, PlaceNumber: -1},
		{ZoneID: 1, PlaceNumber: 2147483648}, {ZoneID: 1, PlaceNumber: 1, Status: placeStatus("")},
		{ZoneID: 1, PlaceNumber: 1, Status: placeStatus("busy")}, {ZoneID: 1, PlaceNumber: 1, Status: placeStatus("ACTIVE")},
	} {
		if _, err := NewPlaceUseCase(&placeUnitRepo{}).CreatePlace(context.Background(), nil, input); !errors.Is(err, ErrInvalidPlaceData) {
			t.Fatalf("input %+v: %v", input, err)
		}
	}
	repo := &placeUnitRepo{zone: func(database.DB, int64) (*model.Zone, error) { return nil, pgx.ErrNoRows }}
	if _, err := NewPlaceUseCase(repo).CreatePlace(context.Background(), nil, CreatePlaceInput{ZoneID: 7, PlaceNumber: 1}); !errors.Is(err, ErrZoneNotFound) {
		t.Fatalf("missing zone: %v", err)
	}
}

func TestPlaceGetListFiltersAndEmptyArray(t *testing.T) {
	want := model.Place{PlaceID: 3, ZoneID: 7, PlaceNumber: 5, Status: "maintenance"}
	filter := PlaceFilter{Limit: 2, Offset: 4, ZoneID: placeInt64(7), Status: placeStatus("maintenance")}
	repo := &placeUnitRepo{
		get: func(_ database.DB, id int64) (*model.Place, error) {
			if id != 3 {
				t.Fatalf("wrong get ID: %d", id)
			}
			return &want, nil
		},
		list: func(_ database.DB, got repository.PlaceFilter) ([]*model.Place, error) {
			if got.Limit != filter.Limit || got.Offset != filter.Offset || got.ZoneID == nil || *got.ZoneID != 7 || got.Status == nil || *got.Status != "maintenance" {
				t.Fatalf("wrong filter: %+v", got)
			}
			return []*model.Place{&want}, nil
		},
	}
	svc := NewPlaceUseCase(repo)
	got, err := svc.GetPlace(context.Background(), nil, 3)
	if err != nil || !reflect.DeepEqual(got, &want) {
		t.Fatalf("get: %+v %v", got, err)
	}
	page, err := svc.ListPlaces(context.Background(), nil, filter)
	if err != nil || len(page) != 1 || page[0].PlaceID != 3 {
		t.Fatalf("page: %+v %v", page, err)
	}
	repo.list = func(database.DB, repository.PlaceFilter) ([]*model.Place, error) { return nil, nil }
	page, err = svc.ListPlaces(context.Background(), nil, filter)
	if err != nil || page == nil || len(page) != 0 {
		t.Fatalf("empty list: %#v %v", page, err)
	}
}

func TestPlaceRejectsBadIDsPaginationAndFilters(t *testing.T) {
	svc := NewPlaceUseCase(&placeUnitRepo{})
	for _, id := range []int64{0, -1} {
		if _, err := svc.GetPlace(context.Background(), nil, id); !errors.Is(err, ErrInvalidPlaceID) {
			t.Fatalf("getID: %v", err)
		}
		if _, err := svc.UpdatePlace(context.Background(), nil, id, UpdatePlaceInput{Status: placeStatus("active")}); !errors.Is(err, ErrInvalidPlaceID) {
			t.Fatalf("patchID: %v", err)
		}
		if err := svc.DeletePlace(context.Background(), nil, id); !errors.Is(err, ErrInvalidPlaceID) {
			t.Fatalf("deleteID: %v", err)
		}
	}
	for _, filter := range []PlaceFilter{{Limit: 0}, {Limit: 101}, {Limit: 50, Offset: -1}} {
		if _, err := svc.ListPlaces(context.Background(), nil, filter); !errors.Is(err, ErrInvalidPagination) {
			t.Fatalf("page %+v: %v", filter, err)
		}
	}
	for _, filter := range []PlaceFilter{{Limit: 50, ZoneID: placeInt64(0)}, {Limit: 50, ZoneID: placeInt64(-1)}, {Limit: 50, Status: placeStatus("")}, {Limit: 50, Status: placeStatus("busy")}} {
		if _, err := svc.ListPlaces(context.Background(), nil, filter); !errors.Is(err, ErrInvalidPlaceFilter) {
			t.Fatalf("filter %+v: %v", filter, err)
		}
	}
	if _, err := svc.UpdatePlace(context.Background(), nil, 1, UpdatePlaceInput{}); !errors.Is(err, ErrInvalidPlaceData) {
		t.Fatalf("empty PATCH: %v", err)
	}
}

func TestPlacePatchUsesLockedTransactionAndPreservesOmittedFields(t *testing.T) {
	for _, tc := range []struct {
		name   string
		input  UpdatePlaceInput
		zone   int64
		number int
		status string
	}{
		{"number", UpdatePlaceInput{PlaceNumber: placeNumber(6)}, 7, 6, "active"},
		{"status", UpdatePlaceInput{Status: placeStatus("retired")}, 7, 5, "retired"},
		{"zone", UpdatePlaceInput{ZoneID: placeInt64(8)}, 8, 5, "active"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := &placeUnitDB{tx: &placeUnitTx{}}
			locked := false
			created := time.Date(2026, 11, 16, 1, 0, 0, 0, time.UTC)
			updated := created.Add(time.Minute)
			repo := &placeUnitRepo{
				lock: func(got database.DB, id int64) (*model.Place, error) {
					if got != db.tx || id != 3 {
						t.Fatal("lock must use the update transaction")
					}
					locked = true
					return &model.Place{PlaceID: 3, ZoneID: 7, PlaceNumber: 5, Status: "active", CreatedAt: created}, nil
				},
				usage: func(got database.DB, id int64) (repository.PlaceUsage, error) {
					if !locked || got != db.tx || id != 3 {
						t.Fatal("usage must be checked after the row lock in the same transaction")
					}
					return repository.PlaceUsage{}, nil
				},
				zone: func(got database.DB, id int64) (*model.Zone, error) {
					if got != db.tx || id != 8 {
						t.Fatal("new zone must be checked in the update transaction")
					}
					return &model.Zone{ZoneID: 8}, nil
				},
				update: func(got database.DB, p *model.Place) error {
					if !locked || got != db.tx || p.PlaceID != 3 || p.ZoneID != tc.zone || p.PlaceNumber != tc.number || p.Status != tc.status || !p.CreatedAt.Equal(created) {
						t.Fatalf("merged update: %+v", p)
					}
					p.UpdatedAt = sql.NullTime{Time: updated, Valid: true}
					return nil
				},
			}
			got, err := NewPlaceUseCase(repo).UpdatePlace(context.Background(), db, 3, tc.input)
			if err != nil || got == nil || !got.UpdatedAt.Valid || !got.UpdatedAt.Time.Equal(updated) || db.tx.commits != 1 {
				t.Fatalf("PATCH: %+v %v commits=%d", got, err, db.tx.commits)
			}
		})
	}
}

func TestPlacePatchRejectsUsageConflictsAndRollsBack(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input UpdatePlaceInput
		usage repository.PlaceUsage
		want  error
	}{
		{"active session", UpdatePlaceInput{Status: placeStatus("maintenance")}, repository.PlaceUsage{HasHistory: true, HasActiveSession: true}, ErrPlaceStateConflict},
		{"future reservation", UpdatePlaceInput{Status: placeStatus("retired")}, repository.PlaceUsage{HasHistory: true, HasUpcomingReservations: true}, ErrPlaceStateConflict},
		{"move with history", UpdatePlaceInput{ZoneID: placeInt64(8)}, repository.PlaceUsage{HasHistory: true}, ErrPlaceHistoryConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := &placeUnitDB{tx: &placeUnitTx{}}
			locked := false
			repo := &placeUnitRepo{
				lock: func(got database.DB, _ int64) (*model.Place, error) {
					if got != db.tx {
						t.Fatal("wrong lock transaction")
					}
					locked = true
					return &model.Place{PlaceID: 3, ZoneID: 7, PlaceNumber: 5, Status: "active"}, nil
				},
				usage: func(got database.DB, _ int64) (repository.PlaceUsage, error) {
					if !locked || got != db.tx {
						t.Fatal("unsafe usage check")
					}
					return tc.usage, nil
				},
			}
			if _, err := NewPlaceUseCase(repo).UpdatePlace(context.Background(), db, 3, tc.input); !errors.Is(err, tc.want) || db.tx.commits != 0 || db.tx.rollbacks == 0 {
				t.Fatalf("conflict: %v commits=%d rollbacks=%d", err, db.tx.commits, db.tx.rollbacks)
			}
		})
	}
}

func TestPlacePatchRollsBackStorageAndValidationFailures(t *testing.T) {
	failure := errors.New("storage unavailable")
	for _, stage := range []string{"begin", "lock", "usage", "zone", "update", "commit", "invalid"} {
		t.Run(stage, func(t *testing.T) {
			db := &placeUnitDB{tx: &placeUnitTx{}}
			if stage == "begin" {
				db.beginErr = failure
			}
			if stage == "commit" {
				db.tx.commitErr = failure
			}
			wrote := false
			repo := &placeUnitRepo{
				lock: func(database.DB, int64) (*model.Place, error) {
					if stage == "lock" {
						return nil, failure
					}
					return &model.Place{PlaceID: 3, ZoneID: 7, PlaceNumber: 5, Status: "active"}, nil
				},
				usage: func(database.DB, int64) (repository.PlaceUsage, error) {
					if stage == "usage" {
						return repository.PlaceUsage{}, failure
					}
					return repository.PlaceUsage{}, nil
				},
				zone: func(database.DB, int64) (*model.Zone, error) {
					if stage == "zone" {
						return nil, failure
					}
					return &model.Zone{ZoneID: 8}, nil
				},
				update: func(database.DB, *model.Place) error {
					wrote = true
					if stage == "update" {
						return failure
					}
					return nil
				},
			}
			input := UpdatePlaceInput{ZoneID: placeInt64(8)}
			want := failure
			if stage == "invalid" {
				input = UpdatePlaceInput{PlaceNumber: placeNumber(0)}
				want = ErrInvalidPlaceData
			}
			_, err := NewPlaceUseCase(repo).UpdatePlace(context.Background(), db, 3, input)
			if !errors.Is(err, want) || (stage != "begin" && db.tx.rollbacks == 0) || (stage != "commit" && db.tx.commits != 0) || (stage == "invalid" && wrote) {
				t.Fatalf("stage %s: err=%v commits=%d rollbacks=%d wrote=%v", stage, err, db.tx.commits, db.tx.rollbacks, wrote)
			}
		})
	}
}

func TestPlaceDatabaseErrorsMapToExpectedDomainErrors(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want error
	}{
		{&pgconn.PgError{Code: "23505", ConstraintName: "uq_places_zone_number"}, ErrPlaceNumberTaken},
		{&pgconn.PgError{Code: "23503", ConstraintName: "places_zone_id_fkey"}, ErrZoneNotFound},
		{&pgconn.PgError{Code: "23514", ConstraintName: "places_place_number_check"}, ErrInvalidPlaceData},
		{&pgconn.PgError{Code: "23514", ConstraintName: "places_status_check"}, ErrInvalidPlaceData},
		{&pgconn.PgError{Code: "40001"}, ErrPlaceStateConflict},
		{&pgconn.PgError{Code: "40P01"}, ErrPlaceStateConflict},
	} {
		repo := &placeUnitRepo{create: func(database.DB, *model.Place) (int64, error) { return 0, tc.err }}
		if _, err := NewPlaceUseCase(repo).CreatePlace(context.Background(), nil, CreatePlaceInput{ZoneID: 7, PlaceNumber: 5}); !errors.Is(err, tc.want) {
			t.Fatalf("map %v: got %v want %v", tc.err, err, tc.want)
		}
	}
	for _, code := range []string{"23503", "23001"} {
		repo := &placeUnitRepo{delete: func(database.DB, int64) error {
			return &pgconn.PgError{Code: code, ConstraintName: "devices_place_id_fkey"}
		}}
		if err := NewPlaceUseCase(repo).DeletePlace(context.Background(), nil, 3); !errors.Is(err, ErrPlaceHasRelations) {
			t.Fatalf("delete FK %s: %v", code, err)
		}
	}
	repo := &placeUnitRepo{get: func(database.DB, int64) (*model.Place, error) { return nil, pgx.ErrNoRows }, delete: func(database.DB, int64) error { return pgx.ErrNoRows }}
	if _, err := NewPlaceUseCase(repo).GetPlace(context.Background(), nil, 3); !errors.Is(err, ErrPlaceNotFound) {
		t.Fatalf("missing place: %v", err)
	}
	if err := NewPlaceUseCase(repo).DeletePlace(context.Background(), nil, 3); !errors.Is(err, ErrPlaceNotFound) {
		t.Fatalf("missing delete: %v", err)
	}
	repo.delete = func(database.DB, int64) error { return nil }
	if err := NewPlaceUseCase(repo).DeletePlace(context.Background(), nil, 3); err != nil {
		t.Fatalf("free delete: %v", err)
	}
}

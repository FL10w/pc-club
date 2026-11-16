package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type zoneUnitTx struct {
	pgx.Tx
	commits, rollbacks int
	commitErr          error
}

func (tx *zoneUnitTx) Commit(context.Context) error   { tx.commits++; return tx.commitErr }
func (tx *zoneUnitTx) Rollback(context.Context) error { tx.rollbacks++; return nil }

type zoneUnitDB struct {
	database.DB
	tx       *zoneUnitTx
	beginErr error
	begins   int
}

func (db *zoneUnitDB) Begin(context.Context) (pgx.Tx, error) {
	db.begins++
	return db.tx, db.beginErr
}

// Unexpected repository calls panic: validation must not query the database,
// and PATCH must obtain the row lock rather than use an ordinary stale read.
type zoneUnitRepo struct {
	repository.ZoneRepository
	create func(database.DB, *model.Zone) (int64, error)
	get    func(database.DB, int64) (*model.Zone, error)
	list   func(database.DB, int, int) ([]*model.Zone, error)
	lock   func(database.DB, int64) (*model.Zone, error)
	update func(database.DB, *model.Zone) error
	delete func(database.DB, int64) error
}

func (r *zoneUnitRepo) CreateZone(_ context.Context, db database.DB, z *model.Zone) (int64, error) {
	return r.create(db, z)
}
func (r *zoneUnitRepo) GetZoneByID(_ context.Context, db database.DB, id int64) (*model.Zone, error) {
	return r.get(db, id)
}
func (r *zoneUnitRepo) ListZones(_ context.Context, db database.DB, limit, offset int) ([]*model.Zone, error) {
	return r.list(db, limit, offset)
}
func (r *zoneUnitRepo) GetZoneByIDForUpdate(_ context.Context, db database.DB, id int64) (*model.Zone, error) {
	return r.lock(db, id)
}
func (r *zoneUnitRepo) UpdateZone(_ context.Context, db database.DB, z *model.Zone) error {
	return r.update(db, z)
}
func (r *zoneUnitRepo) DeleteZone(_ context.Context, db database.DB, id int64) error {
	return r.delete(db, id)
}

func zoneString(value string) *string { return &value }
func zoneActive(value bool) *bool     { return &value }

func TestZoneCreateNormalizesNameAndPreservesNullableDescriptionAndFalse(t *testing.T) {
	for _, tc := range []struct {
		name        string
		active      *bool
		description *string
	}{
		{"defaults", nil, nil},
		{"explicit false", zoneActive(false), zoneString("")},
		{"description", zoneActive(true), zoneString("  Keep description spaces  ")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			repo := &zoneUnitRepo{create: func(_ database.DB, z *model.Zone) (int64, error) {
				calls++
				wantActive := tc.active == nil || *tc.active
				if z.Name != "VIP-зал" || z.IsActive != wantActive || z.Description.Valid != (tc.description != nil) {
					t.Fatalf("incorrect normalized zone: %+v", z)
				}
				if tc.description != nil && z.Description.String != *tc.description {
					t.Fatalf("description must retain its contents: %+v", z.Description)
				}
				return 17, nil
			}}
			zone, err := NewZoneUseCase(repo).CreateZone(context.Background(), nil, CreateZoneInput{
				Name: " \tVIP-зал\u2003", Description: tc.description, IsActive: tc.active,
			})
			if err != nil || zone == nil || zone.ZoneID != 17 || calls != 1 {
				t.Fatalf("create result: zone=%+v error=%v calls=%d", zone, err, calls)
			}
		})
	}
}

func TestZoneCreateValidatesUnicodeLengthAndTextBeforeRepository(t *testing.T) {
	for _, input := range []CreateZoneInput{
		{}, {Name: "\t \u2003"}, {Name: strings.Repeat("я", 81)},
		{Name: "bad\x00name"}, {Name: string([]byte{0xff})},
		{Name: "Valid", Description: zoneString("bad\x00description")},
		{Name: "Valid", Description: zoneString(string([]byte{0xff}))},
	} {
		if _, err := NewZoneUseCase(&zoneUnitRepo{}).CreateZone(context.Background(), nil, input); !errors.Is(err, ErrInvalidZoneData) {
			t.Fatalf("invalid input %+v: want validation error, got %v", input, err)
		}
	}
	longest := strings.Repeat("я", 80)
	repo := &zoneUnitRepo{create: func(_ database.DB, z *model.Zone) (int64, error) {
		if z.Name != longest {
			t.Fatalf("name changed: %q", z.Name)
		}
		return 1, nil
	}}
	if _, err := NewZoneUseCase(repo).CreateZone(context.Background(), nil, CreateZoneInput{Name: longest}); err != nil {
		t.Fatalf("80 Unicode characters must be accepted: %v", err)
	}
}

func TestZoneGetAndListPassArgumentsAndKeepAnEmptyArray(t *testing.T) {
	zone := &model.Zone{ZoneID: 3, Name: "General", IsActive: true}
	repo := &zoneUnitRepo{
		get: func(_ database.DB, id int64) (*model.Zone, error) {
			if id != 3 {
				t.Fatalf("wrong ID: %d", id)
			}
			return zone, nil
		},
		list: func(_ database.DB, limit, offset int) ([]*model.Zone, error) {
			if limit != 2 || offset != 4 {
				t.Fatalf("wrong page: %d/%d", limit, offset)
			}
			return []*model.Zone{zone}, nil
		},
	}
	svc := NewZoneUseCase(repo)
	got, err := svc.GetZone(context.Background(), nil, 3)
	if err != nil || got != zone {
		t.Fatalf("get result: %+v %v", got, err)
	}
	page, err := svc.ListZones(context.Background(), nil, 2, 4)
	if err != nil || len(page) != 1 || page[0].ZoneID != 3 {
		t.Fatalf("list result: %+v %v", page, err)
	}
	repo.list = func(database.DB, int, int) ([]*model.Zone, error) { return nil, nil }
	page, err = svc.ListZones(context.Background(), nil, 2, 4)
	if err != nil || page == nil || len(page) != 0 {
		t.Fatalf("empty page must be an initialized slice: %#v %v", page, err)
	}
}

func TestZoneRejectsIDsPaginationAndEmptyPatchBeforeStorage(t *testing.T) {
	svc := NewZoneUseCase(&zoneUnitRepo{})
	for _, id := range []int64{0, -1} {
		if _, err := svc.GetZone(context.Background(), nil, id); !errors.Is(err, ErrInvalidZoneID) {
			t.Fatalf("GET ID %d: %v", id, err)
		}
		if _, err := svc.UpdateZone(context.Background(), nil, id, UpdateZoneInput{Name: zoneString("Valid")}); !errors.Is(err, ErrInvalidZoneID) {
			t.Fatalf("PATCH ID %d: %v", id, err)
		}
		if err := svc.DeleteZone(context.Background(), nil, id); !errors.Is(err, ErrInvalidZoneID) {
			t.Fatalf("DELETE ID %d: %v", id, err)
		}
	}
	for _, page := range [][2]int{{0, 0}, {-1, 0}, {101, 0}, {50, -1}} {
		if _, err := svc.ListZones(context.Background(), nil, page[0], page[1]); !errors.Is(err, ErrInvalidPagination) {
			t.Fatalf("page %v: %v", page, err)
		}
	}
	if _, err := svc.UpdateZone(context.Background(), nil, 1, UpdateZoneInput{}); !errors.Is(err, ErrInvalidZoneData) {
		t.Fatalf("empty PATCH: %v", err)
	}
}

func TestZonePatchUsesOneLockedTransactionAndPreservesOmittedFields(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input UpdateZoneInput
		want  model.Zone
	}{
		{"name", UpdateZoneInput{Name: zoneString(" VIP ")}, model.Zone{Name: "VIP", Description: sql.NullString{String: "Original", Valid: true}, IsActive: true}},
		{"inactive", UpdateZoneInput{IsActive: zoneActive(false)}, model.Zone{Name: "General", Description: sql.NullString{String: "Original", Valid: true}, IsActive: false}},
		{"null description", UpdateZoneInput{DescriptionSet: true}, model.Zone{Name: "General", IsActive: true}},
		{"new description", UpdateZoneInput{Description: zoneString("New")}, model.Zone{Name: "General", Description: sql.NullString{String: "New", Valid: true}, IsActive: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := &zoneUnitDB{tx: &zoneUnitTx{}}
			created := time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC)
			updated := created.Add(time.Minute)
			events := []string{}
			repo := &zoneUnitRepo{
				lock: func(gotDB database.DB, id int64) (*model.Zone, error) {
					if gotDB != db.tx || id != 3 {
						t.Fatal("PATCH must lock its zone inside its own transaction")
					}
					events = append(events, "lock")
					return &model.Zone{ZoneID: 3, Name: "General", Description: sql.NullString{String: "Original", Valid: true}, IsActive: true, CreatedAt: created}, nil
				},
				update: func(gotDB database.DB, z *model.Zone) error {
					if gotDB != db.tx || z.ZoneID != 3 || z.Name != tc.want.Name || z.Description.Valid != tc.want.Description.Valid || (z.Description.Valid && z.Description.String != tc.want.Description.String) || z.IsActive != tc.want.IsActive || !z.CreatedAt.Equal(created) {
						t.Fatalf("PATCH lost omitted fields or used another transaction: %+v", z)
					}
					events = append(events, "update")
					z.UpdatedAt = sql.NullTime{Time: updated, Valid: true}
					return nil
				},
			}
			got, err := NewZoneUseCase(repo).UpdateZone(context.Background(), db, 3, tc.input)
			if err != nil || got == nil || !got.UpdatedAt.Valid || !got.UpdatedAt.Time.Equal(updated) || db.begins != 1 || db.tx.commits != 1 || strings.Join(events, ",") != "lock,update" {
				t.Fatalf("PATCH result: zone=%+v err=%v begins=%d commits=%d events=%v", got, err, db.begins, db.tx.commits, events)
			}
		})
	}
}

func TestZonePatchRollsBackErrorsAndInvalidMergedData(t *testing.T) {
	failure := errors.New("database unavailable")
	for _, stage := range []string{"begin", "lock", "update", "commit", "invalid"} {
		t.Run(stage, func(t *testing.T) {
			db := &zoneUnitDB{tx: &zoneUnitTx{}}
			if stage == "begin" {
				db.beginErr = failure
			}
			if stage == "commit" {
				db.tx.commitErr = failure
			}
			wrote := false
			repo := &zoneUnitRepo{
				lock: func(database.DB, int64) (*model.Zone, error) {
					if stage == "lock" {
						return nil, failure
					}
					return &model.Zone{ZoneID: 3, Name: "General", IsActive: true}, nil
				},
				update: func(database.DB, *model.Zone) error {
					wrote = true
					if stage == "update" {
						return failure
					}
					return nil
				},
			}
			name := "Valid"
			want := failure
			if stage == "invalid" {
				name, want = "  ", ErrInvalidZoneData
			}
			_, err := NewZoneUseCase(repo).UpdateZone(context.Background(), db, 3, UpdateZoneInput{Name: &name})
			if !errors.Is(err, want) || (stage != "begin" && db.tx.rollbacks == 0) || (stage != "commit" && db.tx.commits != 0) || (stage == "invalid" && wrote) {
				t.Fatalf("failed PATCH: err=%v commits=%d rollbacks=%d wrote=%v", err, db.tx.commits, db.tx.rollbacks, wrote)
			}
		})
	}
}

func TestZoneDatabaseErrorsHaveExpectedDomainMeaning(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		err  error
		want error
	}{
		{"duplicate", &pgconn.PgError{Code: "23505", ConstraintName: "zones_name_key"}, ErrZoneNameTaken},
		{"wrapped duplicate", fmt.Errorf("insert: %w", &pgconn.PgError{Code: "23505", ConstraintName: "zones_name_key"}), ErrZoneNameTaken},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &zoneUnitRepo{create: func(database.DB, *model.Zone) (int64, error) { return 0, tc.err }}
			if _, err := NewZoneUseCase(repo).CreateZone(ctx, nil, CreateZoneInput{Name: "General"}); !errors.Is(err, tc.want) {
				t.Fatalf("create error: %v", err)
			}
		})
	}
	for _, code := range []string{"23503", "23001"} {
		repo := &zoneUnitRepo{delete: func(_ database.DB, id int64) error {
			if id != 3 {
				t.Fatalf("wrong delete ID: %d", id)
			}
			return &pgconn.PgError{Code: code, ConstraintName: "tariffs_zone_id_fkey"}
		}}
		if err := NewZoneUseCase(repo).DeleteZone(ctx, nil, 3); !errors.Is(err, ErrZoneHasRelations) {
			t.Fatalf("foreign-key code %s: %v", code, err)
		}
	}
	repo := &zoneUnitRepo{
		get:    func(database.DB, int64) (*model.Zone, error) { return nil, pgx.ErrNoRows },
		delete: func(database.DB, int64) error { return pgx.ErrNoRows },
	}
	if _, err := NewZoneUseCase(repo).GetZone(ctx, nil, 3); !errors.Is(err, ErrZoneNotFound) {
		t.Fatalf("missing GET: %v", err)
	}
	if err := NewZoneUseCase(repo).DeleteZone(ctx, nil, 3); !errors.Is(err, ErrZoneNotFound) {
		t.Fatalf("missing DELETE: %v", err)
	}
	storageFailure := errors.New("connection failed")
	repo.delete = func(database.DB, int64) error { return storageFailure }
	if err := NewZoneUseCase(repo).DeleteZone(ctx, nil, 3); !errors.Is(err, storageFailure) {
		t.Fatalf("lost storage error: %v", err)
	}
	repo.delete = func(database.DB, int64) error { return nil }
	if err := NewZoneUseCase(repo).DeleteZone(ctx, nil, 3); err != nil {
		t.Fatalf("free-zone delete: %v", err)
	}
}

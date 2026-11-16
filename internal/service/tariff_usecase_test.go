package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/money"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type pricingUnitTx struct {
	pgx.Tx
	commits, rollbacks int
	commitErr          error
}

func (tx *pricingUnitTx) Commit(context.Context) error   { tx.commits++; return tx.commitErr }
func (tx *pricingUnitTx) Rollback(context.Context) error { tx.rollbacks++; return nil }

type pricingUnitDB struct {
	database.DB
	tx       *pricingUnitTx
	beginErr error
}

func (db *pricingUnitDB) Begin(context.Context) (pgx.Tx, error) { return db.tx, db.beginErr }

type pricingUnitRepo struct {
	repository.TariffRepository
	createTariff   func(database.DB, *model.Tariff) (int64, error)
	getTariff      func(database.DB, int64) (*model.Tariff, error)
	lockTariff     func(database.DB, int64) (*model.Tariff, error)
	listTariffs    func(database.DB, repository.TariffFilter) ([]*model.Tariff, error)
	hasSessions    func(database.DB, int64) (bool, error)
	updateTariff   func(database.DB, *model.Tariff) error
	deleteTariff   func(database.DB, int64) error
	createDiscount func(database.DB, *model.Discount) (int64, error)
	getDiscount    func(database.DB, int64) (*model.Discount, error)
	lockDiscount   func(database.DB, int64) (*model.Discount, error)
	listDiscounts  func(database.DB, repository.DiscountFilter) ([]*model.Discount, error)
	updateDiscount func(database.DB, *model.Discount) error
	deleteDiscount func(database.DB, int64) error
}

func (r *pricingUnitRepo) CreateTariff(_ context.Context, db database.DB, v *model.Tariff) (int64, error) {
	return r.createTariff(db, v)
}
func (r *pricingUnitRepo) GetTariffByID(_ context.Context, db database.DB, id int64) (*model.Tariff, error) {
	return r.getTariff(db, id)
}
func (r *pricingUnitRepo) GetTariffByIDForUpdate(_ context.Context, db database.DB, id int64) (*model.Tariff, error) {
	return r.lockTariff(db, id)
}
func (r *pricingUnitRepo) ListTariffs(_ context.Context, db database.DB, v repository.TariffFilter) ([]*model.Tariff, error) {
	return r.listTariffs(db, v)
}
func (r *pricingUnitRepo) TariffHasSessions(_ context.Context, db database.DB, id int64) (bool, error) {
	return r.hasSessions(db, id)
}
func (r *pricingUnitRepo) UpdateTariff(_ context.Context, db database.DB, v *model.Tariff) error {
	return r.updateTariff(db, v)
}
func (r *pricingUnitRepo) DeleteTariff(_ context.Context, db database.DB, id int64) error {
	return r.deleteTariff(db, id)
}
func (r *pricingUnitRepo) CreateDiscount(_ context.Context, db database.DB, v *model.Discount) (int64, error) {
	return r.createDiscount(db, v)
}
func (r *pricingUnitRepo) GetDiscountByID(_ context.Context, db database.DB, id int64) (*model.Discount, error) {
	return r.getDiscount(db, id)
}
func (r *pricingUnitRepo) GetDiscountByIDForUpdate(_ context.Context, db database.DB, id int64) (*model.Discount, error) {
	return r.lockDiscount(db, id)
}
func (r *pricingUnitRepo) ListDiscounts(_ context.Context, db database.DB, v repository.DiscountFilter) ([]*model.Discount, error) {
	return r.listDiscounts(db, v)
}
func (r *pricingUnitRepo) UpdateDiscount(_ context.Context, db database.DB, v *model.Discount) error {
	return r.updateDiscount(db, v)
}
func (r *pricingUnitRepo) DeleteDiscount(_ context.Context, db database.DB, id int64) error {
	return r.deleteDiscount(db, id)
}

type pricingUnitZones struct {
	repository.ZoneRepository
	get func(database.DB, int64) (*model.Zone, error)
}

func (r *pricingUnitZones) GetZoneByID(_ context.Context, db database.DB, id int64) (*model.Zone, error) {
	return r.get(db, id)
}
func pricingText(v string) *string { return &v }
func pricingID(v int64) *int64     { return &v }
func pricingInt(v int) *int        { return &v }
func pricingActive(v bool) *bool   { return &v }
func pricingZoneRepo() *pricingUnitZones {
	return &pricingUnitZones{get: func(database.DB, int64) (*model.Zone, error) { return &model.Zone{ZoneID: 7}, nil }}
}
func tariffUnitInput() CreateTariffInput {
	return CreateTariffInput{ZoneID: 7, Name: "Hour", DurationMinutes: 60, Price: "150.29"}
}

func TestTariffCreateNormalizesAndKeepsExactPriceAndFalse(t *testing.T) {
	for _, active := range []*bool{nil, pricingActive(false)} {
		input := tariffUnitInput()
		input.Name = " \tСтандарт \u2003"
		input.IsActive = active
		repo := &pricingUnitRepo{createTariff: func(_ database.DB, v *model.Tariff) (int64, error) {
			if v.Name != "Стандарт" || v.DurationMinutes != 60 || money.Format(v.Price) != "150.29" || v.IsActive != (active == nil || *active) {
				t.Fatalf("wrong stored tariff: %+v", v)
			}
			return 19, nil
		}}
		got, err := NewTariffUseCase(repo, pricingZoneRepo()).CreateTariff(context.Background(), nil, input)
		if err != nil || got.TariffID != 19 {
			t.Fatalf("create: %+v %v", got, err)
		}
	}
}

func TestTariffRejectsInvalidNamesDurationsAndExactDecimalInput(t *testing.T) {
	inputs := []CreateTariffInput{}
	for _, name := range []string{"", " \t", strings.Repeat("я", 81), "bad\x00name", string([]byte{0xff})} {
		v := tariffUnitInput()
		v.Name = name
		inputs = append(inputs, v)
	}
	for _, duration := range []int{0, -1, 2147483648} {
		v := tariffUnitInput()
		v.DurationMinutes = duration
		inputs = append(inputs, v)
	}
	for _, price := range []string{"0", "-1", "0.001", "1.00000000000000001", "10000000000", "NaN", "Infinity", "1e2", "", "1.000"} {
		v := tariffUnitInput()
		v.Price = price
		inputs = append(inputs, v)
	}
	v := tariffUnitInput()
	v.ZoneID = 0
	inputs = append(inputs, v)
	for _, input := range inputs {
		if _, err := NewTariffUseCase(&pricingUnitRepo{}, &pricingUnitZones{}).CreateTariff(context.Background(), nil, input); !errors.Is(err, ErrInvalidTariffData) {
			t.Fatalf("input %+v: %v", input, err)
		}
	}
	repo := &pricingUnitRepo{createTariff: func(_ database.DB, v *model.Tariff) (int64, error) {
		if len([]rune(v.Name)) != 80 || money.Format(v.Price) != "0.01" {
			t.Fatalf("boundary: %+v", v)
		}
		return 1, nil
	}}
	input := tariffUnitInput()
	input.Name = strings.Repeat("я", 80)
	input.Price = "0.01"
	if _, err := NewTariffUseCase(repo, pricingZoneRepo()).CreateTariff(context.Background(), nil, input); err != nil {
		t.Fatal(err)
	}
}

func TestTariffGetListFiltersAndPagination(t *testing.T) {
	filter := TariffFilter{Limit: 5, Offset: 2, ZoneID: pricingID(7), IsActive: pricingActive(false)}
	repo := &pricingUnitRepo{
		getTariff: func(_ database.DB, id int64) (*model.Tariff, error) {
			return &model.Tariff{TariffID: id, Name: "Inactive", IsActive: false}, nil
		},
		listTariffs: func(_ database.DB, v repository.TariffFilter) ([]*model.Tariff, error) {
			if v.Limit != 5 || v.Offset != 2 || *v.ZoneID != 7 || *v.IsActive {
				t.Fatalf("filter: %+v", v)
			}
			return []*model.Tariff{{TariffID: 3}}, nil
		},
	}
	svc := NewTariffUseCase(repo, pricingZoneRepo())
	if got, err := svc.GetTariff(context.Background(), nil, 3); err != nil || got.TariffID != 3 || got.IsActive {
		t.Fatalf("get: %+v %v", got, err)
	}
	if got, err := svc.ListTariffs(context.Background(), nil, filter); err != nil || len(got) != 1 || got[0].TariffID != 3 {
		t.Fatalf("list: %+v %v", got, err)
	}
	repo.listTariffs = func(database.DB, repository.TariffFilter) ([]*model.Tariff, error) { return nil, nil }
	if got, err := svc.ListTariffs(context.Background(), nil, filter); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("empty list: %#v %v", got, err)
	}
	for _, filter := range []TariffFilter{{}, {Limit: 101}, {Limit: 50, Offset: -1}} {
		if _, err := svc.ListTariffs(context.Background(), nil, filter); !errors.Is(err, ErrInvalidPagination) {
			t.Fatalf("pagination: %v", err)
		}
	}
	if _, err := svc.ListTariffs(context.Background(), nil, TariffFilter{Limit: 50, ZoneID: pricingID(0)}); !errors.Is(err, ErrInvalidTariffFilter) {
		t.Fatalf("filter: %v", err)
	}
	for _, id := range []int64{0, -1} {
		if _, err := svc.GetTariff(context.Background(), nil, id); !errors.Is(err, ErrInvalidTariffID) {
			t.Fatal(err)
		}
		if _, err := svc.UpdateTariff(context.Background(), nil, id, UpdateTariffInput{Name: pricingText("x")}); !errors.Is(err, ErrInvalidTariffID) {
			t.Fatal(err)
		}
		if err := svc.DeleteTariff(context.Background(), nil, id); !errors.Is(err, ErrInvalidTariffID) {
			t.Fatal(err)
		}
	}
}

func TestTariffPatchLocksAndPreservesHistoricalStructure(t *testing.T) {
	for _, input := range []UpdateTariffInput{{Name: pricingText(" Renamed ")}, {Price: pricingText("199.99"), IsActive: pricingActive(false)}} {
		db := &pricingUnitDB{tx: &pricingUnitTx{}}
		repo := &pricingUnitRepo{
			lockTariff: func(got database.DB, id int64) (*model.Tariff, error) {
				if got != db.tx || id != 9 {
					t.Fatal("PATCH must lock tariff in transaction")
				}
				return &model.Tariff{TariffID: 9, ZoneID: 7, Name: "Hour", DurationMinutes: 60, Price: 150.29, IsActive: true}, nil
			},
			updateTariff: func(got database.DB, v *model.Tariff) error {
				if got != db.tx || v.ZoneID != 7 || v.DurationMinutes != 60 {
					t.Fatalf("lost history: %+v", v)
				}
				if input.Price == nil && (v.Name != "Renamed" || v.Price != 150.29 || !v.IsActive) {
					t.Fatalf("name patch: %+v", v)
				}
				if input.Price != nil && (v.Name != "Hour" || money.Format(v.Price) != "199.99" || v.IsActive) {
					t.Fatalf("price patch: %+v", v)
				}
				return nil
			},
		}
		if _, err := NewTariffUseCase(repo, pricingZoneRepo()).UpdateTariff(context.Background(), db, 9, input); err != nil || db.tx.commits != 1 {
			t.Fatalf("patch: %v commits=%d", err, db.tx.commits)
		}
	}
	for _, input := range []UpdateTariffInput{{ZoneID: pricingID(8)}, {DurationMinutes: pricingInt(120)}} {
		db := &pricingUnitDB{tx: &pricingUnitTx{}}
		repo := &pricingUnitRepo{lockTariff: func(database.DB, int64) (*model.Tariff, error) {
			return &model.Tariff{TariffID: 9, ZoneID: 7, Name: "Hour", DurationMinutes: 60, Price: 150, IsActive: true}, nil
		}, hasSessions: func(got database.DB, id int64) (bool, error) {
			if got != db.tx {
				t.Fatal("history check outside tx")
			}
			return true, nil
		}}
		if _, err := NewTariffUseCase(repo, pricingZoneRepo()).UpdateTariff(context.Background(), db, 9, input); !errors.Is(err, ErrTariffHasRelations) || db.tx.commits != 0 || db.tx.rollbacks == 0 {
			t.Fatalf("history patch: %v", err)
		}
	}
}

func TestTariffPatchRollbackAndMissingZone(t *testing.T) {
	failure := errors.New("storage failed")
	for _, stage := range []string{"begin", "lock", "history", "zone", "update", "commit", "invalid"} {
		t.Run(stage, func(t *testing.T) {
			db := &pricingUnitDB{tx: &pricingUnitTx{}}
			if stage == "begin" {
				db.beginErr = failure
			}
			if stage == "commit" {
				db.tx.commitErr = failure
			}
			repo := &pricingUnitRepo{
				lockTariff: func(database.DB, int64) (*model.Tariff, error) {
					if stage == "lock" {
						return nil, failure
					}
					return &model.Tariff{TariffID: 9, ZoneID: 7, Name: "Hour", DurationMinutes: 60, Price: 150, IsActive: true}, nil
				},
				hasSessions: func(database.DB, int64) (bool, error) {
					if stage == "history" {
						return false, failure
					}
					return false, nil
				},
				updateTariff: func(database.DB, *model.Tariff) error {
					if stage == "update" {
						return failure
					}
					return nil
				},
			}
			zones := pricingZoneRepo()
			zones.get = func(database.DB, int64) (*model.Zone, error) {
				if stage == "zone" {
					return nil, pgx.ErrNoRows
				}
				return &model.Zone{ZoneID: 8}, nil
			}
			input := UpdateTariffInput{ZoneID: pricingID(8)}
			want := failure
			if stage == "zone" {
				want = ErrZoneNotFound
			}
			if stage == "invalid" {
				input = UpdateTariffInput{Name: pricingText("")}
				want = ErrInvalidTariffData
			}
			_, err := NewTariffUseCase(repo, zones).UpdateTariff(context.Background(), db, 9, input)
			if !errors.Is(err, want) || (stage != "begin" && db.tx.rollbacks == 0) || (stage != "commit" && db.tx.commits != 0) {
				t.Fatalf("stage %s: %v want=%v commits=%d rollbacks=%d", stage, err, want, db.tx.commits, db.tx.rollbacks)
			}
		})
	}
}

func TestTariffExpectedErrorsAndRestrictedDeletion(t *testing.T) {
	for _, tc := range []struct{ err, want error }{
		{&pgconn.PgError{Code: "23505", ConstraintName: "uq_tariffs_zone_name_duration"}, ErrTariffTaken},
		{&pgconn.PgError{Code: "23503", ConstraintName: "tariffs_zone_id_fkey"}, ErrZoneNotFound},
		{&pgconn.PgError{Code: "23514"}, ErrInvalidTariffData},
		{&pgconn.PgError{Code: "40001"}, ErrTariffStateConflict},
		{&pgconn.PgError{Code: "40P01"}, ErrTariffStateConflict},
	} {
		repo := &pricingUnitRepo{createTariff: func(database.DB, *model.Tariff) (int64, error) { return 0, tc.err }}
		if _, err := NewTariffUseCase(repo, pricingZoneRepo()).CreateTariff(context.Background(), nil, tariffUnitInput()); !errors.Is(err, tc.want) {
			t.Fatalf("create error: %v want %v", err, tc.want)
		}
	}
	for _, code := range []string{"23503", "23001"} {
		repo := &pricingUnitRepo{deleteTariff: func(database.DB, int64) error {
			return &pgconn.PgError{Code: code, ConstraintName: "sessions_tariff_id_fkey"}
		}}
		if err := NewTariffUseCase(repo, pricingZoneRepo()).DeleteTariff(context.Background(), nil, 9); !errors.Is(err, ErrTariffHasRelations) {
			t.Fatalf("restrict %s: %v", code, err)
		}
	}
	repo := &pricingUnitRepo{getTariff: func(database.DB, int64) (*model.Tariff, error) { return nil, pgx.ErrNoRows }, deleteTariff: func(database.DB, int64) error { return pgx.ErrNoRows }}
	svc := NewTariffUseCase(repo, pricingZoneRepo())
	if _, err := svc.GetTariff(context.Background(), nil, 9); !errors.Is(err, ErrTariffNotFound) {
		t.Fatal(err)
	}
	if err := svc.DeleteTariff(context.Background(), nil, 9); !errors.Is(err, ErrTariffNotFound) {
		t.Fatal(err)
	}
}

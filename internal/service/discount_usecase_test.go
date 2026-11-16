package service

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/money"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func discountUnitInput() CreateDiscountInput {
	return CreateDiscountInput{Name: "VIP", Code: "Vip20", DiscountType: "percent", Value: "20", ValidFrom: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)}
}
func discountUnitModel() *model.Discount {
	return &model.Discount{DiscountID: 9, ZoneID: sql.NullInt64{Int64: 7, Valid: true}, Name: "VIP", Code: "Vip20", DiscountType: "percent", Value: 20, MaxDiscountAmount: sql.NullFloat64{Float64: 50, Valid: true}, MinDurationMinutes: sql.NullInt64{Int64: 60, Valid: true}, ValidFrom: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), ValidTo: sql.NullTime{Time: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), Valid: true}, IsActive: true}
}

func TestDiscountCreateSupportsGlobalNullableValuesAndFalse(t *testing.T) {
	for _, scoped := range []bool{false, true} {
		input := discountUnitInput()
		input.Name = " \tVIP "
		input.Code = " Vip20 "
		input.MaxDiscountAmount = pricingText("0.00")
		input.IsActive = pricingActive(false)
		if scoped {
			input.ZoneID = pricingID(7)
			input.MinDurationMinutes = pricingID(60)
		}
		repo := &pricingUnitRepo{createDiscount: func(_ database.DB, v *model.Discount) (int64, error) {
			if v.Name != "VIP" || v.Code != "Vip20" || v.ZoneID.Valid != scoped || v.IsActive || !v.MaxDiscountAmount.Valid || money.Format(v.MaxDiscountAmount.Float64) != "0.00" || v.ValidTo.Valid {
				t.Fatalf("create: %+v", v)
			}
			return 31, nil
		}}
		got, err := NewDiscountUseCase(repo, pricingZoneRepo()).CreateDiscount(context.Background(), nil, input)
		if err != nil || got.DiscountID != 31 {
			t.Fatalf("create result: %+v %v", got, err)
		}
	}
}

func TestDiscountValidatesWholeRuleAndExactDecimals(t *testing.T) {
	inputs := []CreateDiscountInput{}
	for _, name := range []string{"", "\t", strings.Repeat("я", 101), "x\x00"} {
		v := discountUnitInput()
		v.Name = name
		inputs = append(inputs, v)
	}
	for _, code := range []string{"", " ", strings.Repeat("я", 41), string([]byte{0xff})} {
		v := discountUnitInput()
		v.Code = code
		inputs = append(inputs, v)
	}
	for _, value := range []string{"0", "-1", "100.01", "1.001", "1.00000000000000001", "NaN", "Infinity", "1e2"} {
		v := discountUnitInput()
		v.Value = value
		inputs = append(inputs, v)
	}
	for _, cap := range []string{"-0.01", "0.001", "10000000000", "NaN"} {
		v := discountUnitInput()
		v.MaxDiscountAmount = pricingText(cap)
		inputs = append(inputs, v)
	}
	for _, minimum := range []int64{0, -1, 2147483648} {
		v := discountUnitInput()
		v.MinDurationMinutes = pricingID(minimum)
		inputs = append(inputs, v)
	}
	v := discountUnitInput()
	v.DiscountType = "other"
	inputs = append(inputs, v)
	v = discountUnitInput()
	v.ZoneID = pricingID(0)
	inputs = append(inputs, v)
	v = discountUnitInput()
	v.ValidFrom = time.Time{}
	inputs = append(inputs, v)
	v = discountUnitInput()
	v.ValidTo = &v.ValidFrom
	inputs = append(inputs, v)
	v = discountUnitInput()
	past := v.ValidFrom.Add(-time.Second)
	v.ValidTo = &past
	inputs = append(inputs, v)
	for _, input := range inputs {
		if _, err := NewDiscountUseCase(&pricingUnitRepo{}, &pricingUnitZones{}).CreateDiscount(context.Background(), nil, input); !errors.Is(err, ErrInvalidDiscountData) {
			t.Fatalf("invalid %+v: %v", input, err)
		}
	}
	input := discountUnitInput()
	input.DiscountType = "fixed"
	input.Value = "9999999999.99"
	input.Name = strings.Repeat("я", 100)
	input.Code = strings.Repeat("я", 40)
	repo := &pricingUnitRepo{createDiscount: func(database.DB, *model.Discount) (int64, error) { return 1, nil }}
	if _, err := NewDiscountUseCase(repo, pricingZoneRepo()).CreateDiscount(context.Background(), nil, input); err != nil {
		t.Fatal(err)
	}
}

func TestDiscountGetListFiltersAndEmptyArray(t *testing.T) {
	filter := DiscountFilter{Limit: 7, Offset: 3, ZoneID: pricingID(7), IsActive: pricingActive(false), DiscountType: pricingText("fixed")}
	repo := &pricingUnitRepo{getDiscount: func(database.DB, int64) (*model.Discount, error) { return discountUnitModel(), nil }, listDiscounts: func(_ database.DB, v repository.DiscountFilter) ([]*model.Discount, error) {
		if v.Limit != 7 || v.Offset != 3 || *v.ZoneID != 7 || *v.IsActive || *v.DiscountType != "fixed" {
			t.Fatalf("filter: %+v", v)
		}
		return []*model.Discount{discountUnitModel()}, nil
	}}
	svc := NewDiscountUseCase(repo, pricingZoneRepo())
	if got, err := svc.GetDiscount(context.Background(), nil, 9); err != nil || got.DiscountID != 9 {
		t.Fatalf("get: %+v %v", got, err)
	}
	if got, err := svc.ListDiscounts(context.Background(), nil, filter); err != nil || len(got) != 1 {
		t.Fatalf("list: %+v %v", got, err)
	}
	repo.listDiscounts = func(database.DB, repository.DiscountFilter) ([]*model.Discount, error) { return nil, nil }
	if got, err := svc.ListDiscounts(context.Background(), nil, filter); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("empty: %#v %v", got, err)
	}
	for _, filter := range []DiscountFilter{{}, {Limit: 101}, {Limit: 50, Offset: -1}} {
		if _, err := svc.ListDiscounts(context.Background(), nil, filter); !errors.Is(err, ErrInvalidPagination) {
			t.Fatal(err)
		}
	}
	for _, filter := range []DiscountFilter{{Limit: 50, ZoneID: pricingID(0)}, {Limit: 50, DiscountType: pricingText("")}, {Limit: 50, DiscountType: pricingText("bad")}} {
		if _, err := svc.ListDiscounts(context.Background(), nil, filter); !errors.Is(err, ErrInvalidDiscountFilter) {
			t.Fatal(err)
		}
	}
	for _, id := range []int64{0, -1} {
		if _, err := svc.GetDiscount(context.Background(), nil, id); !errors.Is(err, ErrInvalidDiscountID) {
			t.Fatal(err)
		}
		if _, err := svc.UpdateDiscount(context.Background(), nil, id, UpdateDiscountInput{Name: pricingText("x")}); !errors.Is(err, ErrInvalidDiscountID) {
			t.Fatal(err)
		}
		if err := svc.DeleteDiscount(context.Background(), nil, id); !errors.Is(err, ErrInvalidDiscountID) {
			t.Fatal(err)
		}
	}
}

func TestDiscountPatchPreservesFieldsAndClearsNullableValues(t *testing.T) {
	for _, clear := range []bool{false, true} {
		db := &pricingUnitDB{tx: &pricingUnitTx{}}
		input := UpdateDiscountInput{IsActive: pricingActive(false)}
		if clear {
			input.ZoneIDSet = true
			input.MaxDiscountAmountSet = true
			input.MinDurationMinutesSet = true
			input.ValidToSet = true
		}
		repo := &pricingUnitRepo{lockDiscount: func(got database.DB, id int64) (*model.Discount, error) {
			if got != db.tx || id != 9 {
				t.Fatal("lock outside transaction")
			}
			return discountUnitModel(), nil
		}, updateDiscount: func(got database.DB, v *model.Discount) error {
			if got != db.tx || v.Code != "Vip20" || v.Value != 20 || v.IsActive || v.ValidFrom != discountUnitModel().ValidFrom {
				t.Fatalf("lost fields: %+v", v)
			}
			if clear && (v.ZoneID.Valid || v.MaxDiscountAmount.Valid || v.MinDurationMinutes.Valid || v.ValidTo.Valid) {
				t.Fatalf("not cleared: %+v", v)
			}
			if !clear && (!v.ZoneID.Valid || !v.MaxDiscountAmount.Valid || !v.MinDurationMinutes.Valid || !v.ValidTo.Valid) {
				t.Fatalf("omitted fields cleared: %+v", v)
			}
			return nil
		}}
		if _, err := NewDiscountUseCase(repo, pricingZoneRepo()).UpdateDiscount(context.Background(), db, 9, input); err != nil || db.tx.commits != 1 {
			t.Fatalf("patch: %v commits=%d", err, db.tx.commits)
		}
	}
}

func TestDiscountPatchRevalidatesMergedDatesAndType(t *testing.T) {
	afterEnd := time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)
	for _, input := range []UpdateDiscountInput{{ValidFrom: &afterEnd}, {DiscountType: pricingText("percent"), Value: pricingText("100.01")}, {MinDurationMinutes: pricingID(0)}, {Name: pricingText("")}} {
		db := &pricingUnitDB{tx: &pricingUnitTx{}}
		repo := &pricingUnitRepo{lockDiscount: func(database.DB, int64) (*model.Discount, error) { return discountUnitModel(), nil }}
		if _, err := NewDiscountUseCase(repo, pricingZoneRepo()).UpdateDiscount(context.Background(), db, 9, input); !errors.Is(err, ErrInvalidDiscountData) || db.tx.commits != 0 {
			t.Fatalf("merged invalid rule: %+v %v", input, err)
		}
	}
}

func TestDiscountPatchStorageFailuresRollBack(t *testing.T) {
	failure := errors.New("storage failed")
	for _, stage := range []string{"begin", "lock", "zone", "update", "commit"} {
		t.Run(stage, func(t *testing.T) {
			db := &pricingUnitDB{tx: &pricingUnitTx{}}
			if stage == "begin" {
				db.beginErr = failure
			}
			if stage == "commit" {
				db.tx.commitErr = failure
			}
			repo := &pricingUnitRepo{lockDiscount: func(database.DB, int64) (*model.Discount, error) {
				if stage == "lock" {
					return nil, failure
				}
				return discountUnitModel(), nil
			}, updateDiscount: func(database.DB, *model.Discount) error {
				if stage == "update" {
					return failure
				}
				return nil
			}}
			zones := pricingZoneRepo()
			zones.get = func(database.DB, int64) (*model.Zone, error) {
				if stage == "zone" {
					return nil, pgx.ErrNoRows
				}
				return &model.Zone{ZoneID: 8}, nil
			}
			want := failure
			if stage == "zone" {
				want = ErrZoneNotFound
			}
			_, err := NewDiscountUseCase(repo, zones).UpdateDiscount(context.Background(), db, 9, UpdateDiscountInput{ZoneID: pricingID(8), ZoneIDSet: true})
			if !errors.Is(err, want) || (stage != "begin" && db.tx.rollbacks == 0) || (stage != "commit" && db.tx.commits != 0) {
				t.Fatalf("stage %s: %v want %v commits=%d", stage, err, want, db.tx.commits)
			}
		})
	}
}

func TestDiscountExpectedErrorsAndRestrictedDeletion(t *testing.T) {
	for _, tc := range []struct{ err, want error }{
		{&pgconn.PgError{Code: "23505", ConstraintName: "uq_discounts_code_ci"}, ErrDiscountCodeTaken},
		{&pgconn.PgError{Code: "23503", ConstraintName: "discounts_zone_id_fkey"}, ErrZoneNotFound},
		{&pgconn.PgError{Code: "23514"}, ErrInvalidDiscountData},
		{&pgconn.PgError{Code: "40001"}, ErrDiscountStateConflict},
		{&pgconn.PgError{Code: "40P01"}, ErrDiscountStateConflict},
	} {
		repo := &pricingUnitRepo{createDiscount: func(database.DB, *model.Discount) (int64, error) { return 0, tc.err }}
		if _, err := NewDiscountUseCase(repo, pricingZoneRepo()).CreateDiscount(context.Background(), nil, discountUnitInput()); !errors.Is(err, tc.want) {
			t.Fatalf("error: %v want %v", err, tc.want)
		}
	}
	for _, code := range []string{"23503", "23001"} {
		repo := &pricingUnitRepo{deleteDiscount: func(database.DB, int64) error {
			return &pgconn.PgError{Code: code, ConstraintName: "sessions_discount_id_fkey"}
		}}
		if err := NewDiscountUseCase(repo, pricingZoneRepo()).DeleteDiscount(context.Background(), nil, 9); !errors.Is(err, ErrDiscountHasRelations) {
			t.Fatalf("restrict %s: %v", code, err)
		}
	}
	repo := &pricingUnitRepo{getDiscount: func(database.DB, int64) (*model.Discount, error) { return nil, pgx.ErrNoRows }, deleteDiscount: func(database.DB, int64) error { return pgx.ErrNoRows }}
	svc := NewDiscountUseCase(repo, pricingZoneRepo())
	if _, err := svc.GetDiscount(context.Background(), nil, 9); !errors.Is(err, ErrDiscountNotFound) {
		t.Fatal(err)
	}
	if err := svc.DeleteDiscount(context.Background(), nil, 9); !errors.Is(err, ErrDiscountNotFound) {
		t.Fatal(err)
	}
}

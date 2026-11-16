//go:build integration

package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5"
)

func newPricingPGFixture(t *testing.T, price string) (*sessionPGFixture, TariffUseCase, DiscountUseCase) {
	t.Helper()
	f := newSessionPGFixture(t, price, "0")
	repo := repository.NewTariffRepository()
	zones := repository.NewZoneRepository()
	return f, NewTariffUseCase(repo, zones), NewDiscountUseCase(repo, zones)
}
func createPricingPGDiscount(t *testing.T, f *sessionPGFixture, svc DiscountUseCase, code, kind, value string) *model.Discount {
	t.Helper()
	v, err := svc.CreateDiscount(f.ctx, f.db, CreateDiscountInput{Name: code, Code: code, DiscountType: kind, Value: value, ValidFrom: time.Now().UTC().Add(-time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	return v
}
func assertPricingPGSnapshot(t *testing.T, f *sessionPGFixture, id int64, base, discount, total, method string) {
	t.Helper()
	var gotBase, gotDiscount, gotTotal, paid, gotMethod string
	err := f.pool.QueryRow(f.ctx, `SELECT s.base_price::text,s.discount_amount::text,s.total_price::text,p.amount::text,p.method FROM sessions s JOIN payments p ON p.session_id=s.session_id WHERE s.session_id=$1`, id).Scan(&gotBase, &gotDiscount, &gotTotal, &paid, &gotMethod)
	if err != nil || gotBase != base || gotDiscount != discount || gotTotal != total || paid != total || gotMethod != method {
		t.Fatalf("snapshot %d: %s/%s/%s payment=%s method=%s err=%v", id, gotBase, gotDiscount, gotTotal, paid, gotMethod, err)
	}
}

func TestPricingPGTariffCRUDUniqueFiltersAndHistory(t *testing.T) {
	f, svc, _ := newPricingPGFixture(t, "150")
	zone := f.insertID("INSERT INTO zones(name) VALUES ('A05 zone') RETURNING zone_id")
	create := func(zone int64, active *bool) *model.Tariff {
		t.Helper()
		v, err := svc.CreateTariff(f.ctx, f.db, CreateTariffInput{ZoneID: zone, Name: " Hour ", DurationMinutes: 60, Price: "0.29", IsActive: active})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	first := create(zone, nil)
	second := create(f.zoneID, pricingActive(false))
	if first.Name != "Hour" || !first.IsActive || first.CreatedAt.IsZero() || !first.UpdatedAt.Valid || second.IsActive {
		t.Fatalf("create: %+v %+v", first, second)
	}
	if _, err := svc.CreateTariff(f.ctx, f.db, CreateTariffInput{ZoneID: zone, Name: "Hour", DurationMinutes: 60, Price: "5"}); !errors.Is(err, ErrTariffTaken) {
		t.Fatalf("duplicate tariff: %v", err)
	}
	if _, err := svc.CreateTariff(f.ctx, f.db, CreateTariffInput{ZoneID: 999999, Name: "Missing", DurationMinutes: 60, Price: "5"}); !errors.Is(err, ErrZoneNotFound) {
		t.Fatalf("missing zone: %v", err)
	}
	page, err := svc.ListTariffs(f.ctx, f.db, TariffFilter{Limit: 1, ZoneID: &zone})
	if err != nil || len(page) != 1 || page[0].TariffID != first.TariffID {
		t.Fatalf("zone page: %+v %v", page, err)
	}
	page, err = svc.ListTariffs(f.ctx, f.db, TariffFilter{Limit: 50, IsActive: pricingActive(false)})
	if err != nil || len(page) != 1 || page[0].TariffID != second.TariffID {
		t.Fatalf("inactive filter: %+v %v", page, err)
	}
	page, err = svc.ListTariffs(f.ctx, f.db, TariffFilter{Limit: 50, Offset: 100})
	if err != nil || page == nil || len(page) != 0 {
		t.Fatalf("empty page: %#v %v", page, err)
	}
	var price string
	if err := f.pool.QueryRow(f.ctx, "SELECT price::text FROM tariffs WHERE tariff_id=$1", first.TariffID).Scan(&price); err != nil || price != "0.29" {
		t.Fatalf("stored exact price: %s %v", price, err)
	}
	if _, err := svc.CreateTariff(f.ctx, f.db, CreateTariffInput{ZoneID: zone, Name: "Never stored", DurationMinutes: 60, Price: "1.00000000000000001"}); !errors.Is(err, ErrInvalidTariffData) {
		t.Fatalf("hidden fractional cents: %v", err)
	}
	session, err := f.start("cash", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.CompleteSession(f.ctx, f.db, session.SessionID); err != nil {
		t.Fatal(err)
	}
	changed, err := svc.UpdateTariff(f.ctx, f.db, f.tariff, UpdateTariffInput{Price: pricingText("199.99"), IsActive: pricingActive(false)})
	if err != nil || changed.IsActive || changed.Price != 199.99 {
		t.Fatalf("price/deactivate: %+v %v", changed, err)
	}
	assertPricingPGSnapshot(t, f, session.SessionID, "150.00", "0.00", "150.00", "cash")
	if _, err := f.start("cash", "", 1); !errors.Is(err, ErrTariffNotApplicable) {
		t.Fatalf("inactive tariff applied: %v", err)
	}
	for _, input := range []UpdateTariffInput{{ZoneID: &zone}, {DurationMinutes: pricingInt(120)}} {
		if _, err := svc.UpdateTariff(f.ctx, f.db, f.tariff, input); !errors.Is(err, ErrTariffHasRelations) {
			t.Fatalf("history structure changed: %v", err)
		}
	}
	if err := svc.DeleteTariff(f.ctx, f.db, f.tariff); !errors.Is(err, ErrTariffHasRelations) {
		t.Fatalf("used tariff deleted: %v", err)
	}
	if _, err := svc.UpdateTariff(f.ctx, f.db, f.tariff, UpdateTariffInput{IsActive: pricingActive(true)}); err != nil {
		t.Fatal(err)
	}
	fresh, err := f.start("cash", "", 1)
	if err != nil {
		t.Fatal(err)
	}
	assertPricingPGSnapshot(t, f, fresh.SessionID, "199.99", "0.00", "199.99", "cash")
	if err := svc.DeleteTariff(f.ctx, f.db, first.TariffID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GetTariff(f.ctx, f.db, first.TariffID); !errors.Is(err, ErrTariffNotFound) {
		t.Fatalf("deleted tariff GET: %v", err)
	}
}

func TestPricingPGDiscountCRUDGlobalFiltersNullsAndRollback(t *testing.T) {
	f, _, svc := newPricingPGFixture(t, "150")
	global := createPricingPGDiscount(t, f, svc, "Global20", "percent", "20")
	otherZone := f.insertID("INSERT INTO zones(name) VALUES ('A05 other') RETURNING zone_id")
	from := time.Now().UTC().Add(-time.Hour)
	to := time.Now().UTC().Add(time.Hour)
	scoped, err := svc.CreateDiscount(f.ctx, f.db, CreateDiscountInput{ZoneID: &f.zoneID, Name: "Scoped", Code: "Scoped10", DiscountType: "fixed", Value: "10.29", MaxDiscountAmount: pricingText("20"), MinDurationMinutes: pricingID(60), ValidFrom: from, ValidTo: &to})
	if err != nil {
		t.Fatal(err)
	}
	other, err := svc.CreateDiscount(f.ctx, f.db, CreateDiscountInput{ZoneID: &otherZone, Name: "Other", Code: "Other", DiscountType: "percent", Value: "10", ValidFrom: from, IsActive: pricingActive(false)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateDiscount(f.ctx, f.db, CreateDiscountInput{Name: "Duplicate", Code: "gLoBaL20", DiscountType: "fixed", Value: "5", ValidFrom: from}); !errors.Is(err, ErrDiscountCodeTaken) {
		t.Fatalf("case insensitive create: %v", err)
	}
	filtered, err := svc.ListDiscounts(f.ctx, f.db, DiscountFilter{Limit: 50, ZoneID: &f.zoneID})
	if err != nil || len(filtered) != 2 || filtered[0].DiscountID != global.DiscountID || filtered[1].DiscountID != scoped.DiscountID {
		t.Fatalf("zone filter must include global: %+v %v", filtered, err)
	}
	filtered, err = svc.ListDiscounts(f.ctx, f.db, DiscountFilter{Limit: 1, Offset: 1, ZoneID: &f.zoneID})
	if err != nil || len(filtered) != 1 || filtered[0].DiscountID != scoped.DiscountID {
		t.Fatalf("discount page: %+v %v", filtered, err)
	}
	filtered, err = svc.ListDiscounts(f.ctx, f.db, DiscountFilter{Limit: 50, IsActive: pricingActive(false)})
	if err != nil || len(filtered) != 1 || filtered[0].DiscountID != other.DiscountID {
		t.Fatalf("active filter: %+v %v", filtered, err)
	}
	filtered, err = svc.ListDiscounts(f.ctx, f.db, DiscountFilter{Limit: 50, DiscountType: pricingText("fixed")})
	if err != nil || len(filtered) != 1 || filtered[0].DiscountID != scoped.DiscountID {
		t.Fatalf("type filter: %+v %v", filtered, err)
	}
	if _, err := svc.UpdateDiscount(f.ctx, f.db, other.DiscountID, UpdateDiscountInput{Name: pricingText("Never saved"), Code: pricingText("GLOBAL20")}); !errors.Is(err, ErrDiscountCodeTaken) {
		t.Fatalf("duplicate patch: %v", err)
	}
	got, err := svc.GetDiscount(f.ctx, f.db, other.DiscountID)
	if err != nil || got.Name != "Other" || got.Code != "Other" {
		t.Fatalf("duplicate patch not rolled back: %+v %v", got, err)
	}
	badFrom := to.Add(time.Hour)
	if _, err := svc.UpdateDiscount(f.ctx, f.db, scoped.DiscountID, UpdateDiscountInput{ValidFrom: &badFrom}); !errors.Is(err, ErrInvalidDiscountData) {
		t.Fatalf("merged invalid date accepted: %v", err)
	}
	got, err = svc.UpdateDiscount(f.ctx, f.db, scoped.DiscountID, UpdateDiscountInput{ZoneIDSet: true, MaxDiscountAmountSet: true, MinDurationMinutesSet: true, ValidToSet: true})
	if err != nil || got.ZoneID.Valid || got.MaxDiscountAmount.Valid || got.MinDurationMinutes.Valid || got.ValidTo.Valid {
		t.Fatalf("NULL patch: %+v %v", got, err)
	}
	var allNull bool
	if err := f.pool.QueryRow(f.ctx, "SELECT zone_id IS NULL AND max_discount_amount IS NULL AND min_duration_minutes IS NULL AND valid_to IS NULL FROM discounts WHERE discount_id=$1", scoped.DiscountID).Scan(&allNull); err != nil || !allNull {
		t.Fatalf("NULL fields not stored: %v %v", allNull, err)
	}
	if err := svc.DeleteDiscount(f.ctx, f.db, other.DiscountID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GetDiscount(f.ctx, f.db, other.DiscountID); !errors.Is(err, ErrDiscountNotFound) {
		t.Fatalf("deleted discount: %v", err)
	}
	filtered, err = svc.ListDiscounts(f.ctx, f.db, DiscountFilter{Limit: 50, Offset: 100})
	if err != nil || filtered == nil || len(filtered) != 0 {
		t.Fatalf("empty page: %#v %v", filtered, err)
	}
}

func TestPricingPGDiscountChangesOnlyAffectFutureSessions(t *testing.T) {
	f, _, svc := newPricingPGFixture(t, "150")
	discount := createPricingPGDiscount(t, f, svc, "History20", "percent", "20")
	first, err := f.start("cash", "history20", 0)
	if err != nil {
		t.Fatal(err)
	}
	assertPricingPGSnapshot(t, f, first.SessionID, "150.00", "30.00", "120.00", "cash")
	if err := f.svc.CompleteSession(f.ctx, f.db, first.SessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateDiscount(f.ctx, f.db, discount.DiscountID, UpdateDiscountInput{Value: pricingText("50"), MaxDiscountAmount: pricingText("10"), MaxDiscountAmountSet: true}); err != nil {
		t.Fatal(err)
	}
	second, err := f.start("cash", "HISTORY20", 1)
	if err != nil {
		t.Fatal(err)
	}
	assertPricingPGSnapshot(t, f, second.SessionID, "150.00", "10.00", "140.00", "cash")
	assertPricingPGSnapshot(t, f, first.SessionID, "150.00", "30.00", "120.00", "cash")
	if err := f.svc.CompleteSession(f.ctx, f.db, second.SessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateDiscount(f.ctx, f.db, discount.DiscountID, UpdateDiscountInput{IsActive: pricingActive(false)}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.start("cash", "HISTORY20", 2); !errors.Is(err, ErrDiscountNotApplicable) {
		t.Fatalf("inactive discount used: %v", err)
	}
	if err := svc.DeleteDiscount(f.ctx, f.db, discount.DiscountID); !errors.Is(err, ErrDiscountHasRelations) {
		t.Fatalf("used discount deleted: %v", err)
	}
}

func TestPricingPGGoAndSQLAgreeOnRoundingCapsAndFreeSessions(t *testing.T) {
	for _, tc := range []struct{ price, kind, value, cap, discount, total, method string }{
		{"0.29", "percent", "50", "", "0.15", "0.14", "cash"},
		{"150", "percent", "100", "", "150.00", "0.00", "free"},
		{"150", "fixed", "200", "", "150.00", "0.00", "free"},
		{"150", "fixed", "20", "10.29", "10.29", "139.71", "cash"},
		{"150", "percent", "100", "0", "0.00", "150.00", "cash"},
	} {
		t.Run(tc.kind+"/"+tc.value+"/"+tc.cap, func(t *testing.T) {
			f, _, svc := newPricingPGFixture(t, tc.price)
			input := CreateDiscountInput{Name: "Math", Code: "MATH", DiscountType: tc.kind, Value: tc.value, ValidFrom: time.Now().UTC().Add(-time.Hour)}
			if tc.cap != "" {
				input.MaxDiscountAmount = &tc.cap
			}
			if _, err := svc.CreateDiscount(f.ctx, f.db, input); err != nil {
				t.Fatal(err)
			}
			session, err := f.start("cash", "math", 0)
			if err != nil {
				t.Fatal(err)
			}
			var price string
			if err := f.pool.QueryRow(f.ctx, "SELECT price::text FROM tariffs WHERE tariff_id=$1", f.tariff).Scan(&price); err != nil {
				t.Fatal(err)
			}
			assertPricingPGSnapshot(t, f, session.SessionID, price, tc.discount, tc.total, tc.method)
		})
	}
}

func TestPricingPGDiscountApplicabilityRejectsInvalidPeriodsZonesAndMinimums(t *testing.T) {
	for _, kind := range []string{"expired", "future", "inactive", "other-zone", "minimum"} {
		t.Run(kind, func(t *testing.T) {
			f, _, svc := newPricingPGFixture(t, "150")
			now := time.Now().UTC()
			input := CreateDiscountInput{Name: "Rules", Code: "RULES", DiscountType: "percent", Value: "20", ValidFrom: now.Add(-2 * time.Hour)}
			switch kind {
			case "expired":
				to := now.Add(-time.Hour)
				input.ValidTo = &to
			case "future":
				input.ValidFrom = now.Add(time.Hour)
			case "inactive":
				input.IsActive = pricingActive(false)
			case "other-zone":
				zone := f.insertID("INSERT INTO zones(name) VALUES ('Different zone') RETURNING zone_id")
				input.ZoneID = &zone
			case "minimum":
				input.MinDurationMinutes = pricingID(120)
			}
			if _, err := svc.CreateDiscount(f.ctx, f.db, input); err != nil {
				t.Fatal(err)
			}
			if _, err := f.start("cash", "rules", 0); !errors.Is(err, ErrDiscountNotApplicable) {
				t.Fatalf("invalid applicability %s: %v", kind, err)
			}
			var count int
			if err := f.pool.QueryRow(f.ctx, "SELECT (SELECT COUNT(*) FROM sessions)+(SELECT COUNT(*) FROM payments)").Scan(&count); err != nil || count != 0 {
				t.Fatalf("failed rule left writes: %d %v", count, err)
			}
		})
	}
}

func TestPricingPGConcurrentCodesHaveExactlyOneWinner(t *testing.T) {
	f, _, svc := newPricingPGFixture(t, "150")
	start := make(chan struct{})
	results := make(chan error, 4)
	var wg sync.WaitGroup
	for _, code := range []string{"Concurrent", "CONCURRENT", "concurrent", "CoNcUrReNt"} {
		wg.Add(1)
		go func(code string) {
			defer wg.Done()
			<-start
			_, err := svc.CreateDiscount(f.ctx, f.db, CreateDiscountInput{Name: code, Code: code, DiscountType: "fixed", Value: "1", ValidFrom: time.Now().UTC().Add(-time.Hour)})
			results <- err
		}(code)
	}
	close(start)
	wg.Wait()
	close(results)
	wins, conflicts := 0, 0
	for err := range results {
		if err == nil {
			wins++
		} else if errors.Is(err, ErrDiscountCodeTaken) {
			conflicts++
		} else {
			t.Fatal(err)
		}
	}
	if wins != 1 || conflicts != 3 {
		t.Fatalf("wins=%d conflicts=%d", wins, conflicts)
	}
	var count int
	if err := f.pool.QueryRow(f.ctx, "SELECT COUNT(*) FROM discounts WHERE UPPER(code)='CONCURRENT'").Scan(&count); err != nil || count != 1 {
		t.Fatalf("duplicate rows: %d %v", count, err)
	}
}

// Gates pause after actual PostgreSQL row locks. The competing request must
// appear in pg_stat_activity's lock wait before the first operation continues.
type pricingPGReadGate struct {
	repository.TariffRepository
	discount      bool
	read, release chan struct{}
}

func (g *pricingPGReadGate) wait(ctx context.Context) error {
	close(g.read)
	select {
	case <-g.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (g *pricingPGReadGate) GetTariffByID(ctx context.Context, db database.DB, id int64) (*model.Tariff, error) {
	v, err := g.TariffRepository.GetTariffByID(ctx, db, id)
	if err == nil && !g.discount {
		err = g.wait(ctx)
	}
	return v, err
}
func (g *pricingPGReadGate) GetDiscountByCode(ctx context.Context, db database.DB, code string) (*model.Discount, error) {
	v, err := g.TariffRepository.GetDiscountByCode(ctx, db, code)
	if err == nil && g.discount {
		err = g.wait(ctx)
	}
	return v, err
}

type pricingPGEditGate struct {
	repository.TariffRepository
	discount        bool
	locked, release chan struct{}
}

func (g *pricingPGEditGate) wait(ctx context.Context) error {
	close(g.locked)
	select {
	case <-g.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (g *pricingPGEditGate) GetTariffByIDForUpdate(ctx context.Context, db database.DB, id int64) (*model.Tariff, error) {
	v, err := g.TariffRepository.GetTariffByIDForUpdate(ctx, db, id)
	if err == nil && !g.discount {
		err = g.wait(ctx)
	}
	return v, err
}
func (g *pricingPGEditGate) GetDiscountByIDForUpdate(ctx context.Context, db database.DB, id int64) (*model.Discount, error) {
	v, err := g.TariffRepository.GetDiscountByIDForUpdate(ctx, db, id)
	if err == nil && g.discount {
		err = g.wait(ctx)
	}
	return v, err
}
func pricingPGSessionService(repo repository.TariffRepository) SessionUseCase {
	return NewSessionUseCase(repository.NewSessionRepository(), repository.NewUserRepository(), repo, repository.NewZoneRepository(), repository.NewMoneyRepository(), repository.NewAuditRepository())
}

func TestPricingPGSessionFirstKeepsOnePriceAndDiscountSnapshot(t *testing.T) {
	for _, withDiscount := range []bool{false, true} {
		t.Run(fmt.Sprintf("discount=%v", withDiscount), func(t *testing.T) {
			f, tariffs, discounts := newPricingPGFixture(t, "150")
			code := ""
			var discount *model.Discount
			if withDiscount {
				discount = createPricingPGDiscount(t, f, discounts, "LOCK20", "percent", "20")
				code = discount.Code
			}
			gate := &pricingPGReadGate{TariffRepository: repository.NewTariffRepository(), discount: withDiscount, read: make(chan struct{}), release: make(chan struct{})}
			var once sync.Once
			release := func() { once.Do(func() { close(gate.release) }) }
			defer release()
			started, edited := make(chan error, 1), make(chan error, 1)
			var saved *model.Session
			go func() {
				session, err := pricingPGSessionService(gate).StartSession(f.ctx, f.db, f.userID, f.places[0], f.tariff, 60, ""+code, "cash")
				saved = session
				started <- err
			}()
			waitPlacePGSignal(t, f.ctx, gate.read)
			go func() {
				var err error
				if withDiscount {
					_, err = discounts.UpdateDiscount(f.ctx, f.db, discount.DiscountID, UpdateDiscountInput{Value: pricingText("50")})
				} else {
					_, err = tariffs.UpdateTariff(f.ctx, f.db, f.tariff, UpdateTariffInput{Price: pricingText("200")})
				}
				edited <- err
			}()
			waitPlacePGBlockedRequest(t, f)
			release()
			if err := waitPlacePGResult(t, f.ctx, started); err != nil {
				t.Fatal(err)
			}
			if err := waitPlacePGResult(t, f.ctx, edited); err != nil {
				t.Fatal(err)
			}
			if withDiscount {
				assertPricingPGSnapshot(t, f, saved.SessionID, "150.00", "30.00", "120.00", "cash")
			} else {
				assertPricingPGSnapshot(t, f, saved.SessionID, "150.00", "0.00", "150.00", "cash")
			}
		})
	}
}

func TestPricingPGEditFirstMakesSessionReadUpdatedRules(t *testing.T) {
	for _, withDiscount := range []bool{false, true} {
		t.Run(fmt.Sprintf("discount=%v", withDiscount), func(t *testing.T) {
			f, _, discounts := newPricingPGFixture(t, "150")
			code := ""
			var discount *model.Discount
			if withDiscount {
				discount = createPricingPGDiscount(t, f, discounts, "LOCK20", "percent", "20")
				code = discount.Code
			}
			gate := &pricingPGEditGate{TariffRepository: repository.NewTariffRepository(), discount: withDiscount, locked: make(chan struct{}), release: make(chan struct{})}
			var once sync.Once
			release := func() { once.Do(func() { close(gate.release) }) }
			defer release()
			edited, started := make(chan error, 1), make(chan error, 1)
			var saved *model.Session
			go func() {
				var err error
				if withDiscount {
					_, err = NewDiscountUseCase(gate, repository.NewZoneRepository()).UpdateDiscount(f.ctx, f.db, discount.DiscountID, UpdateDiscountInput{Value: pricingText("50")})
				} else {
					_, err = NewTariffUseCase(gate, repository.NewZoneRepository()).UpdateTariff(f.ctx, f.db, f.tariff, UpdateTariffInput{Price: pricingText("200")})
				}
				edited <- err
			}()
			waitPlacePGSignal(t, f.ctx, gate.locked)
			go func() { session, err := f.start("cash", code, 0); saved = session; started <- err }()
			waitPlacePGBlockedRequest(t, f)
			release()
			if err := waitPlacePGResult(t, f.ctx, edited); err != nil {
				t.Fatal(err)
			}
			if err := waitPlacePGResult(t, f.ctx, started); err != nil {
				t.Fatal(err)
			}
			if withDiscount {
				assertPricingPGSnapshot(t, f, saved.SessionID, "150.00", "75.00", "75.00", "cash")
			} else {
				assertPricingPGSnapshot(t, f, saved.SessionID, "200.00", "0.00", "200.00", "cash")
			}
		})
	}
}

func TestPricingPGLockingMigrationIsIdempotentAndProtectsRawSQLBeforeValidation(t *testing.T) {
	f, tariffs, discounts := newPricingPGFixture(t, "150")
	discount := createPricingPGDiscount(t, f, discounts, "RAW20", "percent", "20")
	script, err := os.ReadFile(filepath.Join("..", "..", "SQL_Scripts", "a05_pricing_locks.sql"))
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := f.pool.Exec(f.ctx, string(script), pgx.QueryExecModeSimpleProtocol); err != nil {
			t.Fatal(err)
		}
	}
	var enabled bool
	if err := f.pool.QueryRow(f.ctx, `SELECT EXISTS(SELECT 1 FROM pg_trigger WHERE tgrelid='public.sessions'::regclass AND tgname='trg_lock_session_pricing' AND tgenabled IN ('O','A') AND NOT tgisinternal)`).Scan(&enabled); err != nil || !enabled {
		t.Fatalf("pricing lock trigger missing: %v %v", enabled, err)
	}
	// This test-only trigger pauses between the pricing lock trigger and the
	// existing validation trigger, exposing the previous unlocked-read window.
	f.exec(`CREATE FUNCTION a05_test_pricing_gate() RETURNS TRIGGER LANGUAGE plpgsql AS $$ BEGIN PERFORM pg_advisory_xact_lock(hashtext(current_database()),505); RETURN NEW; END $$; CREATE TRIGGER trg_m_a05_test_pricing_gate BEFORE INSERT ON sessions FOR EACH ROW EXECUTE FUNCTION a05_test_pricing_gate();`)
	controller, err := f.pool.Acquire(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer controller.Release()
	if _, err := controller.Exec(f.ctx, "SELECT pg_advisory_lock(hashtext(current_database()),505)"); err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	release := func() {
		once.Do(func() {
			_, _ = controller.Exec(context.Background(), "SELECT pg_advisory_unlock(hashtext(current_database()),505)")
		})
	}
	defer release()
	rawDone, tariffDone, discountDone := make(chan error, 1), make(chan error, 1), make(chan error, 1)
	var rawID int64
	go func() {
		tx, err := f.pool.Begin(f.ctx)
		if err != nil {
			rawDone <- err
			return
		}
		defer tx.Rollback(f.ctx)
		err = tx.QueryRow(f.ctx, `INSERT INTO sessions(user_id,place_id,tariff_id,discount_id,duration_minutes,started_at,planned_end_at,base_price,discount_amount,total_price) VALUES ($1,$2,$3,$4,60,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP+INTERVAL '60 minutes',150,30,120) RETURNING session_id`, f.userID, f.places[0], f.tariff, discount.DiscountID).Scan(&rawID)
		if err == nil {
			_, err = tx.Exec(f.ctx, `INSERT INTO payments(user_id,session_id,amount,purpose,method,status,paid_at) VALUES ($1,$2,120,'session','cash','succeeded',CURRENT_TIMESTAMP)`, f.userID, rawID)
		}
		if err == nil {
			err = tx.Commit(f.ctx)
		}
		rawDone <- err
	}()
	waitPlacePGBlockedRequest(t, f)
	go func() {
		_, err := tariffs.UpdateTariff(f.ctx, f.db, f.tariff, UpdateTariffInput{Price: pricingText("200")})
		tariffDone <- err
	}()
	go func() {
		_, err := discounts.UpdateDiscount(f.ctx, f.db, discount.DiscountID, UpdateDiscountInput{Value: pricingText("50")})
		discountDone <- err
	}()
	ctx, cancel := context.WithTimeout(f.ctx, 5*time.Second)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var count int
		err := f.pool.QueryRow(ctx, `SELECT COUNT(*) FROM pg_stat_activity WHERE datname=current_database() AND wait_event_type='Lock' AND query ILIKE '%FOR UPDATE%' AND (query ILIKE '%FROM tariffs%' OR query ILIKE '%FROM discounts%')`).Scan(&count)
		if err != nil {
			t.Fatal(err)
		}
		if count >= 2 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("raw SQL did not retain both pricing locks before validation")
		case <-ticker.C:
		}
	}
	release()
	for _, result := range []<-chan error{rawDone, tariffDone, discountDone} {
		if err := waitPlacePGResult(t, f.ctx, result); err != nil {
			t.Fatal(err)
		}
	}
	assertPricingPGSnapshot(t, f, rawID, "150.00", "30.00", "120.00", "cash")
	gotTariff, err := tariffs.GetTariff(f.ctx, f.db, f.tariff)
	if err != nil || gotTariff.Price != 200 {
		t.Fatalf("tariff edit failed: %+v %v", gotTariff, err)
	}
	gotDiscount, err := discounts.GetDiscount(f.ctx, f.db, discount.DiscountID)
	if err != nil || gotDiscount.Value != 50 {
		t.Fatalf("discount edit failed: %+v %v", gotDiscount, err)
	}
}

// Keep strings in imports for explicit decimal lexeme regression coverage.
func TestPricingPGRejectsHiddenExtraPrecisionWithoutWriting(t *testing.T) {
	f, tariffs, discounts := newPricingPGFixture(t, "150")
	for _, decimal := range []string{"1.00000000000000001", "0.001", "1e2", strings.Repeat("9", 200)} {
		if _, err := tariffs.CreateTariff(f.ctx, f.db, CreateTariffInput{ZoneID: f.zoneID, Name: "Never saved", DurationMinutes: 60, Price: decimal}); !errors.Is(err, ErrInvalidTariffData) {
			t.Fatalf("tariff %s: %v", decimal, err)
		}
		if _, err := discounts.CreateDiscount(f.ctx, f.db, CreateDiscountInput{Name: "Never saved", Code: "NEVER", DiscountType: "fixed", Value: decimal, ValidFrom: time.Now().UTC()}); !errors.Is(err, ErrInvalidDiscountData) {
			t.Fatalf("discount %s: %v", decimal, err)
		}
	}
	var count int
	if err := f.pool.QueryRow(f.ctx, "SELECT (SELECT COUNT(*) FROM tariffs WHERE name='Never saved')+(SELECT COUNT(*) FROM discounts WHERE code='NEVER')").Scan(&count); err != nil || count != 0 {
		t.Fatalf("invalid prices left rows: %d %v", count, err)
	}
}

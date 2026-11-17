//go:build integration

package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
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
	"myproject/internal/money"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// These tests never load the schema into TEST_POSTGRES_URL's database. Every
// fixture creates and later drops its own randomly named database. The supplied
// role needs CREATEDB and permission to install the trusted btree_gist extension.
type sessionPGFixture struct {
	t       *testing.T
	ctx     context.Context
	pool    *pgxpool.Pool
	db      database.DB
	svc     SessionUseCase
	balance BalanceUseCase
	userID  int64
	zoneID  int64
	places  []int64
	tariff  int64
}

func newSessionPGFixture(t *testing.T, price, initialBalance string) *sessionPGFixture {
	t.Helper()
	url := os.Getenv("TEST_POSTGRES_URL")
	if url == "" {
		t.Skip("set TEST_POSTGRES_URL to a PostgreSQL admin connection with CREATEDB; each test uses a new isolated database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	admin, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close(context.Background()) })
	var random [12]byte
	if _, err := rand.Read(random[:]); err != nil {
		t.Fatal(err)
	}
	name := "pcclub_b04_" + hex.EncodeToString(random[:])
	quoted := pgx.Identifier{name}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+quoted); err != nil {
		t.Fatal(err)
	}
	var pool *pgxpool.Pool
	t.Cleanup(func() {
		if pool != nil {
			pool.Close()
		}
		// Never use a supplied database name in this destructive command.
		if !strings.HasPrefix(name, "pcclub_b04_") || len(name) != len("pcclub_b04_")+24 {
			t.Error("refusing to drop a database without the generated test name")
			return
		}
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cleanupCancel()
		if _, err := admin.Exec(cleanupCtx, "DROP DATABASE "+quoted+" WITH (FORCE)"); err != nil {
			t.Errorf("drop isolated test database: %v", err)
		}
	})
	config, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.Database = name
	config.ConnConfig.RuntimeParams["statement_timeout"] = "15000"
	config.MaxConns = 16
	pool, err = pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	schema, err := os.ReadFile(filepath.Join("..", "..", "SQL_Scripts", "create_comp_club.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, string(schema), pgx.QueryExecModeSimpleProtocol); err != nil {
		t.Fatalf("load schema into isolated database: %v", err)
	}
	for _, name := range []string{"b10_routines.sql", "b10_integrity.sql", "b11_financial_audit.sql", "b12_performance.sql", "a05_pricing_locks.sql", "a06_availability.sql", "a07_reservations.sql", "a08_sessions.sql", "a09_concurrency.sql", "a10_reservation_audit.sql", "a11_performance.sql"} {
		script, err := os.ReadFile(filepath.Join("..", "..", "SQL_Scripts", name))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, string(script), pgx.QueryExecModeSimpleProtocol); err != nil {
			t.Fatalf("install %s into isolated database: %v", name, err)
		}
	}
	users := repository.NewUserRepository()
	payments := repository.NewMoneyRepository()
	audit := repository.NewAuditRepository()
	f := &sessionPGFixture{
		t: t, ctx: ctx, pool: pool, db: database.New(pool),
		svc: NewSessionUseCase(repository.NewSessionRepository(), users,
			repository.NewTariffRepository(), repository.NewZoneRepository(), payments, audit),
		balance: NewBalanceUseCase(users, payments, audit),
	}
	f.userID = f.insertID("INSERT INTO users(username,email,password_hash) VALUES ('b04','b04@example.test','unused') RETURNING user_id")
	f.zoneID = f.insertID("INSERT INTO zones(name) VALUES ('B04 zone') RETURNING zone_id")
	for i := 1; i <= 10; i++ {
		id := f.insertID("INSERT INTO places(zone_id,place_number) VALUES ($1,$2) RETURNING place_id", f.zoneID, i)
		f.places = append(f.places, id)
		f.exec("INSERT INTO devices(place_id,cpu,gpu,ram_gb) VALUES ($1,'test cpu','test gpu',16)", id)
	}
	f.tariff = f.insertID("INSERT INTO tariffs(zone_id,name,duration_minutes,price) VALUES ($1,'B04 hourly',60,$2) RETURNING tariff_id", f.zoneID, price)
	if initialBalance != "0" && initialBalance != "0.00" {
		if _, err := f.balance.TopUp(ctx, f.db, f.userID, initialBalance, "card", "fixture-funding"); err != nil {
			t.Fatalf("initial funding through B03: %v", err)
		}
	}
	return f
}

func (f *sessionPGFixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.pool.Exec(f.ctx, query, args...); err != nil {
		f.t.Fatal(err)
	}
}

func (f *sessionPGFixture) insertID(query string, args ...any) int64 {
	f.t.Helper()
	var id int64
	if err := f.pool.QueryRow(f.ctx, query, args...).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	return id
}

func (f *sessionPGFixture) start(method, discount string, place int) (*model.Session, error) {
	return f.svc.StartSession(f.ctx, f.db, f.userID, f.places[place], f.tariff, 60, discount, method)
}

func (f *sessionPGFixture) discount(kind, value, cap string) {
	f.t.Helper()
	var max any
	if cap != "" {
		max = cap
	}
	f.exec(`INSERT INTO discounts(name,code,discount_type,value,max_discount_amount,valid_from)
		VALUES ('B04 discount','B04',$1,$2,$3,CURRENT_TIMESTAMP - INTERVAL '1 hour')`, kind, value, max)
}

func (f *sessionPGFixture) assertState(balance string, sessions, payments, ledger, audit int) {
	f.t.Helper()
	var gotBalance string
	var gotSessions, gotPayments, gotLedger, gotAudit int
	err := f.pool.QueryRow(f.ctx, `SELECT balance::text,
		(SELECT COUNT(*) FROM sessions WHERE user_id = $1),
		(SELECT COUNT(*) FROM payments WHERE user_id = $1 AND purpose = 'session'),
		(SELECT COUNT(*) FROM balance_transactions WHERE user_id = $1 AND transaction_type = 'session_payment'),
		(SELECT COUNT(*) FROM audit_log WHERE entity_name = 'sessions' AND operation = 'INSERT' AND actor_user_id = $1)
		FROM users WHERE user_id = $1`, f.userID).Scan(&gotBalance, &gotSessions, &gotPayments, &gotLedger, &gotAudit)
	if err != nil {
		f.t.Fatal(err)
	}
	if gotBalance != balance || gotSessions != sessions || gotPayments != payments || gotLedger != ledger || gotAudit != audit {
		f.t.Fatalf("state got balance=%s sessions=%d payments=%d ledger=%d audit=%d; want %s/%d/%d/%d/%d",
			gotBalance, gotSessions, gotPayments, gotLedger, gotAudit, balance, sessions, payments, ledger, audit)
	}
}

func (f *sessionPGFixture) assertWalletPayment(session *model.Session, amount, balanceAfter string) {
	f.t.Helper()
	var paymentUser, ledgerUser, ledgerPayment, paymentID int64
	var paid, purpose, method, status, entryType, debit, after string
	err := f.pool.QueryRow(f.ctx, `SELECT p.payment_id,p.user_id,p.amount::text,p.purpose,p.method,p.status,
		bt.user_id,bt.payment_id,bt.transaction_type,bt.amount::text,bt.balance_after::text
		FROM payments p JOIN balance_transactions bt ON bt.payment_id = p.payment_id
		WHERE p.session_id = $1`, session.SessionID).Scan(&paymentID, &paymentUser, &paid, &purpose,
		&method, &status, &ledgerUser, &ledgerPayment, &entryType, &debit, &after)
	if err != nil {
		f.t.Fatal(err)
	}
	if paymentUser != f.userID || ledgerUser != f.userID || ledgerPayment != paymentID ||
		paid != amount || purpose != "session" || method != "balance" || status != "succeeded" ||
		entryType != "session_payment" || debit != "-"+amount || after != balanceAfter {
		f.t.Fatalf("inconsistent wallet payment: users=%d/%d payment=%d/%d amount=%s purpose=%s method=%s status=%s entry=%s debit=%s after=%s",
			paymentUser, ledgerUser, paymentID, ledgerPayment, paid, purpose, method, status, entryType, debit, after)
	}
}

func TestSessionPGWalletPayment(t *testing.T) {
	f := newSessionPGFixture(t, "75.25", "100")
	session, err := f.start("balance", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	f.assertState("24.75", 1, 1, 1, 1)
	f.assertWalletPayment(session, "75.25", "24.75")
}

func TestSessionPGInsufficientBalanceLeavesNoFinancialRecords(t *testing.T) {
	f := newSessionPGFixture(t, "75", "74.99")
	_, err := f.start("balance", "", 0)
	if !errors.Is(err, ErrInsufficientBalance) {
		t.Fatalf("want insufficient balance, got %v", err)
	}
	f.assertState("74.99", 0, 0, 0, 0)
}

func TestSessionPGDiscountDebitsExactAmount(t *testing.T) {
	for _, test := range []struct {
		name, price, kind, value, cap, discount, total, after string
	}{
		{"percent", "125.50", "percent", "20", "", "25.10", "100.40", "99.60"},
		{"fixed", "125.50", "fixed", "25.25", "", "25.25", "100.25", "99.75"},
		{"capped", "125.50", "percent", "50", "10.01", "10.01", "115.49", "84.51"},
		{"half cent rounds as PostgreSQL", "0.15", "percent", "70", "", "0.11", "0.04", "199.96"},
		{"binary floating point half cent", "0.29", "percent", "50", "", "0.15", "0.14", "199.86"},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newSessionPGFixture(t, test.price, "200")
			f.discount(test.kind, test.value, test.cap)
			session, err := f.start("balance", "B04", 0)
			if err != nil {
				t.Fatal(err)
			}
			if money.Format(session.DiscountAmount) != test.discount || money.Format(session.TotalPrice) != test.total {
				t.Fatalf("discount/total got %s/%s want %s/%s", money.Format(session.DiscountAmount), money.Format(session.TotalPrice), test.discount, test.total)
			}
			f.assertState(test.after, 1, 1, 1, 1)
			f.assertWalletPayment(session, test.total, test.after)
		})
	}
}

func TestSessionPGCanSpendEntireBalance(t *testing.T) {
	f := newSessionPGFixture(t, "75.25", "75.25")
	session, err := f.start("balance", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	f.assertState("0.00", 1, 1, 1, 1)
	f.assertWalletPayment(session, "75.25", "0.00")
}

func TestSessionPGCashAndCardDoNotDebitWallet(t *testing.T) {
	for _, method := range []string{"cash", "card"} {
		t.Run(method, func(t *testing.T) {
			f := newSessionPGFixture(t, "75", "0")
			session, err := f.start(method, "", 0)
			if err != nil {
				t.Fatal(err)
			}
			f.assertState("0.00", 1, 1, 0, 1)
			var storedMethod string
			if err := f.pool.QueryRow(f.ctx, "SELECT method FROM payments WHERE session_id=$1", session.SessionID).Scan(&storedMethod); err != nil || storedMethod != method {
				t.Fatalf("cash/card method changed: %q, error=%v", storedMethod, err)
			}
		})
	}
}

func TestSessionPGZeroTotalUsesFreePaymentWithoutLedger(t *testing.T) {
	f := newSessionPGFixture(t, "75", "0")
	f.discount("percent", "100", "")
	session, err := f.start("balance", "B04", 0)
	if err != nil {
		t.Fatal(err)
	}
	f.assertState("0.00", 1, 1, 0, 1)
	var method, amount string
	if err := f.pool.QueryRow(f.ctx, "SELECT method,amount::text FROM payments WHERE session_id=$1", session.SessionID).Scan(&method, &amount); err != nil {
		t.Fatal(err)
	}
	if method != "free" || amount != "0.00" {
		t.Fatalf("zero total payment got %s/%s", method, amount)
	}
}

func TestSessionPGErrorsRollBackSessionPaymentAndDebit(t *testing.T) {
	for _, stage := range []string{"payment", "ledger", "audit", "commit"} {
		t.Run(stage, func(t *testing.T) {
			f := newSessionPGFixture(t, "75", "100")
			f.exec(`CREATE FUNCTION b04_injected_failure() RETURNS TRIGGER LANGUAGE plpgsql AS $$
				BEGIN RAISE EXCEPTION 'B04 injected failure'; END; $$`)
			switch stage {
			case "payment":
				f.exec(`CREATE TRIGGER b04_fail BEFORE INSERT ON payments FOR EACH ROW
					WHEN (NEW.purpose='session') EXECUTE FUNCTION b04_injected_failure()`)
			case "ledger":
				// AFTER INSERT runs after apply_balance_transaction has changed balance.
				f.exec(`CREATE TRIGGER b04_fail AFTER INSERT ON balance_transactions FOR EACH ROW
					WHEN (NEW.transaction_type='session_payment') EXECUTE FUNCTION b04_injected_failure()`)
			case "audit":
				f.exec(`CREATE TRIGGER b04_fail BEFORE INSERT ON audit_log FOR EACH ROW
					WHEN (NEW.entity_name='sessions') EXECUTE FUNCTION b04_injected_failure()`)
			case "commit":
				f.exec(`CREATE CONSTRAINT TRIGGER b04_fail AFTER INSERT ON payments
					DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.purpose='session')
					EXECUTE FUNCTION b04_injected_failure()`)
			}
			if _, err := f.start("balance", "", 0); err == nil {
				t.Fatal("injected storage error must fail the operation")
			}
			f.assertState("100.00", 0, 0, 0, 0)
		})
	}
}

func TestSessionPGRepeatedActiveSessionDoesNotDebitAgain(t *testing.T) {
	f := newSessionPGFixture(t, "75", "200")
	if _, err := f.start("balance", "", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := f.start("balance", "", 1); !errors.Is(err, ErrAlreadyActiveSession) {
		t.Fatalf("want already active, got %v", err)
	}
	f.assertState("125.00", 1, 1, 1, 1)
}

func TestSessionPGConcurrentStartsCannotOverspendOrCreateTwoActiveSessions(t *testing.T) {
	for _, requests := range []int{2, 10} {
		t.Run(fmt.Sprintf("requests_%d", requests), func(t *testing.T) {
			f := newSessionPGFixture(t, "75", "100")
			start := make(chan struct{})
			results := make(chan error, requests)
			var wg sync.WaitGroup
			for i := 0; i < requests; i++ {
				wg.Add(1)
				go func(place int) {
					defer wg.Done()
					<-start
					_, err := f.start("balance", "", place)
					results <- err
				}(i)
			}
			close(start)
			wg.Wait()
			close(results)
			succeeded := 0
			for err := range results {
				if err == nil {
					succeeded++
				} else if !errors.Is(err, ErrAlreadyActiveSession) && !errors.Is(err, ErrInsufficientBalance) {
					t.Errorf("unexpected concurrent request error: %v", err)
				}
			}
			if succeeded != 1 {
				t.Fatalf("want exactly one paid session, got %d", succeeded)
			}
			// There are enough funds for one request, but not for two. The second
			// may also be rejected because the first session is still active.
			f.assertState("25.00", 1, 1, 1, 1)
		})
	}
}

func TestSessionPGTopUpReplayAfterDebitDoesNotCreditAgain(t *testing.T) {
	f := newSessionPGFixture(t, "75", "100")
	if _, err := f.start("balance", "", 0); err != nil {
		t.Fatal(err)
	}
	result, err := f.balance.TopUp(f.ctx, f.db, f.userID, "100.00", "card", "fixture-funding")
	if err != nil {
		t.Fatal(err)
	}
	if !result.Replayed || money.Format(result.BalanceAfter) != "100.00" {
		t.Fatalf("B03 replay lost original result: %+v", result)
	}
	f.assertState("25.00", 1, 1, 1, 1)
}

func TestSessionPGConcurrentTopUpAndDebitUseCompatibleLockOrder(t *testing.T) {
	f := newSessionPGFixture(t, "75", "100")
	start := make(chan struct{})
	errorsOut := make(chan error, 2)
	go func() {
		<-start
		_, err := f.balance.TopUp(f.ctx, f.db, f.userID, "50", "cash", "parallel-topup")
		errorsOut <- err
	}()
	go func() {
		<-start
		_, err := f.start("balance", "", 0)
		errorsOut <- err
	}()
	close(start)
	for i := 0; i < 2; i++ {
		if err := <-errorsOut; err != nil {
			t.Fatalf("concurrent top-up/debit failed: %v", err)
		}
	}
	f.assertState("75.00", 1, 1, 1, 1)
}

//go:build integration

package service_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"myproject/internal/model"
	"myproject/internal/repository"
	"myproject/internal/service"
)

type orderPGFixture struct {
	*sessionPGFixture
	orders   *service.OrderService
	products *service.ProductService
}

func newOrderPGFixture(t *testing.T) *orderPGFixture {
	f := newSessionPGFixture(t, "75", "100")
	return &orderPGFixture{
		sessionPGFixture: f,
		orders:           service.NewOrderService(repository.NewUserRepository(), repository.NewMoneyRepository()),
		products:         service.NewProductService(repository.NewMoneyRepository()),
	}
}

func (f *orderPGFixture) product(sku string, price float64, stock int) *model.Product {
	f.t.Helper()
	p, err := f.products.CreateProduct(f.ctx, f.db, service.CreateProductInput{
		SKU: sku, Name: sku, Category: "B07", Price: price, StockQuantity: stock,
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return p
}

func (f *orderPGFixture) create(items ...service.OrderLineInput) *model.OrderDetails {
	f.t.Helper()
	order, err := f.orders.CreateOrder(f.ctx, f.db, service.CreateOrderInput{UserID: f.userID, Items: items})
	if err != nil {
		f.t.Fatal(err)
	}
	return order
}

func paymentPGSnapshot(t *testing.T, f *sessionPGFixture) string {
	t.Helper()
	var result string
	err := f.pool.QueryRow(f.ctx, `SELECT jsonb_build_object(
		'users', (SELECT jsonb_agg(to_jsonb(u) ORDER BY u.user_id) FROM users u),
		'products', (SELECT jsonb_agg(to_jsonb(p) ORDER BY p.product_id) FROM products p),
		'orders', (SELECT jsonb_agg(to_jsonb(o) ORDER BY o.order_id) FROM food_orders o),
		'items', (SELECT jsonb_agg(to_jsonb(i) ORDER BY i.order_item_id) FROM order_items i),
		'sessions', (SELECT jsonb_agg(to_jsonb(s) ORDER BY s.session_id) FROM sessions s),
		'payments', (SELECT jsonb_agg(to_jsonb(p) ORDER BY p.payment_id) FROM payments p),
		'ledger', (SELECT jsonb_agg(to_jsonb(b) ORDER BY b.transaction_id) FROM balance_transactions b),
		'audit', (SELECT jsonb_agg(to_jsonb(a) ORDER BY a.audit_id) FROM audit_log a)
	)::text`).Scan(&result)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func orderPaymentPGStock(t *testing.T, f *orderPGFixture, productID int64) int {
	t.Helper()
	var stock int
	if err := f.pool.QueryRow(f.ctx, "SELECT stock_quantity FROM products WHERE product_id=$1", productID).Scan(&stock); err != nil {
		t.Fatal(err)
	}
	return stock
}

func orderPaymentPGBalance(t *testing.T, f *orderPGFixture, userID int64) string {
	t.Helper()
	var balance string
	if err := f.pool.QueryRow(f.ctx, "SELECT balance::text FROM users WHERE user_id=$1", userID).Scan(&balance); err != nil {
		t.Fatal(err)
	}
	return balance
}

func TestOrderPaymentPGErrorsRollBackAllChanges(t *testing.T) {
	f := newOrderPGFixture(t)
	first, second := f.product("ROLLBACK-ONE", 10, 5), f.product("ROLLBACK-TWO", 20, 5)
	order := f.create(service.OrderLineInput{ProductID: first.ProductID, Quantity: 1}, service.OrderLineInput{ProductID: second.ProductID, Quantity: 1})
	assertPaymentRollback(t, f.sessionPGFixture, func() error {
		_, err := f.orders.PayOrder(f.ctx, f.db, order.Order.OrderID, "balance")
		return err
	})
}

func TestOrderPaymentPGDifferentOrdersCannotOverspendOneWallet(t *testing.T) {
	f := newOrderPGFixture(t)
	p := f.product("B08-SAME-WALLET", 75, 10)
	orders := []*model.OrderDetails{f.create(service.OrderLineInput{ProductID: p.ProductID, Quantity: 1}), f.create(service.OrderLineInput{ProductID: p.ProductID, Quantity: 1})}
	start, outcomes := make(chan struct{}), make(chan error, 2)
	for _, order := range orders {
		go func(id int64) {
			<-start
			_, err := f.orders.PayOrder(f.ctx, f.db, id, "balance")
			outcomes <- err
		}(order.Order.OrderID)
	}
	close(start)
	successes, shortages := 0, 0
	for i := 0; i < 2; i++ {
		err := <-outcomes
		if err == nil {
			successes++
		} else if errors.Is(err, service.ErrInsufficientBalance) {
			shortages++
		} else {
			t.Fatal(err)
		}
	}
	if successes != 1 || shortages != 1 || orderPaymentPGBalance(t, f, f.userID) != "25.00" || orderPaymentPGStock(t, f, p.ProductID) != 9 {
		t.Fatalf("wallet race did not preserve atomicity: success=%d shortage=%d", successes, shortages)
	}
}

func TestOrderPaymentPGDifferentUsersCannotOversellLastStock(t *testing.T) {
	f := newOrderPGFixture(t)
	p, q := f.product("B08-LAST-ITEM", 20, 1), f.product("B08-SHARED-ITEM", 30, 2)
	pLine, qLine := service.OrderLineInput{ProductID: p.ProductID, Quantity: 1}, service.OrderLineInput{ProductID: q.ProductID, Quantity: 1}
	first := f.create(pLine, qLine)
	other := f.insertID("INSERT INTO users(username,email,password_hash) VALUES ('b08-other','b08-other@example.test','unused') RETURNING user_id")
	if _, err := f.balance.TopUp(f.ctx, f.db, other, "100", "cash", "other-funding"); err != nil {
		t.Fatal(err)
	}
	second, err := f.orders.CreateOrder(f.ctx, f.db, service.CreateOrderInput{UserID: other, Items: []service.OrderLineInput{qLine, pLine}})
	if err != nil {
		t.Fatal(err)
	}
	// Hold the smallest product ID until both independent payments reach a lock wait.
	ctx, cancel := context.WithTimeout(f.ctx, 10*time.Second)
	var workers sync.WaitGroup
	defer workers.Wait()
	defer cancel()
	gate, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Rollback(ctx)
	if _, err := gate.Exec(ctx, `SELECT product_id FROM products WHERE product_id=$1 FOR UPDATE`, p.ProductID); err != nil {
		t.Fatal(err)
	}
	outcomes := make(chan error, 2)
	var pids []int32
	for _, id := range []int64{first.Order.OrderID, second.Order.OrderID} {
		conn, err := f.pool.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(conn.Release)
		pids = append(pids, int32(conn.Conn().PgConn().PID()))
		workers.Go(func() {
			_, err := f.orders.PayOrder(ctx, conn, id, "balance")
			outcomes <- err
		})
	}
	poll := time.NewTicker(10 * time.Millisecond)
	defer poll.Stop()
	for {
		var waiting int
		if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE pid=ANY($1::integer[]) AND wait_event_type='Lock'`, pids).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting == len(pids) {
			break
		}
		select {
		case <-poll.C:
		case <-ctx.Done():
			t.Fatal("payments did not contend for the product locks")
		}
	}
	if err := gate.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	successes, shortages := 0, 0
	for i := 0; i < 2; i++ {
		err := <-outcomes
		if err == nil {
			successes++
		} else if errors.Is(err, service.ErrOrderInsufficientStock) {
			shortages++
		} else {
			t.Fatal(err)
		}
	}
	var balance, payments, entries string
	if err := f.pool.QueryRow(f.ctx, `SELECT (SELECT SUM(balance)::text FROM users),
		(SELECT COUNT(*)::text FROM payments WHERE purpose='order'),
		(SELECT COUNT(*)::text FROM balance_transactions WHERE transaction_type='order_payment')`).Scan(&balance, &payments, &entries); err != nil {
		t.Fatal(err)
	}
	if successes != 1 || shortages != 1 || orderPaymentPGStock(t, f, p.ProductID) != 0 || orderPaymentPGStock(t, f, q.ProductID) != 1 ||
		balance != "150.00" || payments != "1" || entries != "1" {
		t.Fatalf("last-stock race corrupted payment: success=%d shortage=%d balance=%s payments=%s entries=%s", successes, shortages, balance, payments, entries)
	}
}

func TestSessionPGErrorsRollBackSessionPaymentAndDebit(t *testing.T) {
	f := newSessionPGFixture(t, "75", "100")
	assertPaymentRollback(t, f, func() error {
		_, err := f.start("balance", "", 0)
		return err
	})
}

func assertPaymentRollback(t *testing.T, f *sessionPGFixture, pay func() error) {
	t.Helper()
	// A deferred trigger fails at COMMIT, after the session/order, stock,
	// payment, wallet and audit writes have already run.
	f.exec(`CREATE FUNCTION test_fail_payment_commit() RETURNS TRIGGER LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'injected commit failure'; END; $$;
		CREATE CONSTRAINT TRIGGER test_fail_payment_commit
		AFTER INSERT ON payments DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
		EXECUTE FUNCTION test_fail_payment_commit()`)
	before := paymentPGSnapshot(t, f)
	err := pay()
	var failure *pgconn.PgError
	if !errors.As(err, &failure) || failure.Code != "P0001" || failure.Message != "injected commit failure" {
		t.Fatalf("expected the deferred trigger failure: %v", err)
	}
	if before != paymentPGSnapshot(t, f) {
		t.Fatal("failed payment left partial changes")
	}
}

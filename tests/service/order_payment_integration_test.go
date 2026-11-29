//go:build integration

package service_test

import (
	"errors"
	"fmt"
	"testing"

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

func orderPaymentPGSnapshot(t *testing.T, f *orderPGFixture) string {
	t.Helper()
	var result string
	err := f.pool.QueryRow(f.ctx, `SELECT jsonb_build_object(
		'users', (SELECT jsonb_agg(to_jsonb(u) ORDER BY u.user_id) FROM users u),
		'products', (SELECT jsonb_agg(to_jsonb(p) ORDER BY p.product_id) FROM products p),
		'orders', (SELECT jsonb_agg(to_jsonb(o) ORDER BY o.order_id) FROM food_orders o),
		'items', (SELECT jsonb_agg(to_jsonb(i) ORDER BY i.order_item_id) FROM order_items i),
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
	for _, stage := range []string{"payment", "ledger", "stock", "payment audit", "order audit", "commit"} {
		t.Run(stage, func(t *testing.T) {
			f := newOrderPGFixture(t)
			first, second := f.product("B08-FAIL-ONE", 10, 5), f.product("B08-FAIL-TWO", 20, 5)
			order := f.create(service.OrderLineInput{ProductID: first.ProductID, Quantity: 1}, service.OrderLineInput{ProductID: second.ProductID, Quantity: 1})
			f.exec(`CREATE FUNCTION b08_injected_failure() RETURNS TRIGGER LANGUAGE plpgsql AS $$
				BEGIN RAISE EXCEPTION 'B08 injected storage failure'; END; $$`)
			switch stage {
			case "payment":
				f.exec(`CREATE TRIGGER b08_fail BEFORE INSERT ON payments FOR EACH ROW
					WHEN (NEW.purpose='order') EXECUTE FUNCTION b08_injected_failure()`)
			case "ledger":
				f.exec(`CREATE TRIGGER b08_fail AFTER INSERT ON balance_transactions FOR EACH ROW
					WHEN (NEW.transaction_type='order_payment') EXECUTE FUNCTION b08_injected_failure()`)
			case "stock":
				f.exec(fmt.Sprintf(`CREATE TRIGGER b08_fail AFTER UPDATE ON products FOR EACH ROW
					WHEN (NEW.product_id=%d AND NEW.stock_quantity < OLD.stock_quantity)
					EXECUTE FUNCTION b08_injected_failure()`, second.ProductID))
			case "payment audit":
				f.exec(`CREATE TRIGGER b08_fail BEFORE INSERT ON audit_log FOR EACH ROW
					WHEN (NEW.entity_name='payments') EXECUTE FUNCTION b08_injected_failure()`)
			case "order audit":
				// Fail after the order, stock, payment, ledger, and audit writes all ran.
				f.exec(`CREATE CONSTRAINT TRIGGER b08_fail AFTER INSERT ON audit_log
					DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
					WHEN (NEW.entity_name='food_orders' AND NEW.operation='UPDATE') EXECUTE FUNCTION b08_injected_failure()`)
			case "commit":
				f.exec(`CREATE CONSTRAINT TRIGGER b08_fail AFTER INSERT ON payments
					DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.purpose='order')
					EXECUTE FUNCTION b08_injected_failure()`)
			}
			before := orderPaymentPGSnapshot(t, f)
			if _, err := f.orders.PayOrder(f.ctx, f.db, order.Order.OrderID, "balance"); err == nil {
				t.Fatal("injected payment failure must reject the operation")
			}
			if before != orderPaymentPGSnapshot(t, f) {
				t.Fatal("failed payment left partial balance, stock, payment, ledger, order or audit changes")
			}
		})
	}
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
	p := f.product("B08-LAST-ITEM", 50, 1)
	first := f.create(service.OrderLineInput{ProductID: p.ProductID, Quantity: 1})
	other := f.insertID("INSERT INTO users(username,email,password_hash) VALUES ('b08-other','b08-other@example.test','unused') RETURNING user_id")
	if _, err := f.balance.TopUp(f.ctx, f.db, other, "100", "cash", "other-funding"); err != nil {
		t.Fatal(err)
	}
	second, err := f.orders.CreateOrder(f.ctx, f.db, service.CreateOrderInput{UserID: other, Items: []service.OrderLineInput{{ProductID: p.ProductID, Quantity: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	start, outcomes := make(chan struct{}), make(chan error, 2)
	for _, id := range []int64{first.Order.OrderID, second.Order.OrderID} {
		go func(id int64) {
			<-start
			_, err := f.orders.PayOrder(f.ctx, f.db, id, "balance")
			outcomes <- err
		}(id)
	}
	close(start)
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
	if successes != 1 || shortages != 1 || orderPaymentPGStock(t, f, p.ProductID) != 0 || balance != "150.00" || payments != "1" || entries != "1" {
		t.Fatalf("last-stock race corrupted payment: success=%d shortage=%d balance=%s payments=%s entries=%s", successes, shortages, balance, payments, entries)
	}
}

func (f *sessionPGFixture) assertState(balance string, sessions, payments, ledger, audit int) {
	f.t.Helper()
	var gotBalance string
	var gotSessions, gotPayments, gotLedger, gotAudit int
	err := f.pool.QueryRow(f.ctx, `SELECT balance::text,
		(SELECT COUNT(*) FROM sessions WHERE user_id = $1),
		(SELECT COUNT(*) FROM payments WHERE user_id = $1 AND purpose = 'session'),
		(SELECT COUNT(*) FROM balance_transactions WHERE user_id = $1 AND transaction_type = 'session_payment'),
		(SELECT COUNT(*) FROM audit_log WHERE entity_name = 'sessions' AND operation = 'INSERT' AND (new_data->>'user_id')::bigint = $1)
		FROM users WHERE user_id = $1`, f.userID).Scan(&gotBalance, &gotSessions, &gotPayments, &gotLedger, &gotAudit)
	if err != nil {
		f.t.Fatal(err)
	}
	if gotBalance != balance || gotSessions != sessions || gotPayments != payments || gotLedger != ledger || gotAudit != audit {
		f.t.Fatalf("state got balance=%s sessions=%d payments=%d ledger=%d audit=%d; want %s/%d/%d/%d/%d",
			gotBalance, gotSessions, gotPayments, gotLedger, gotAudit, balance, sessions, payments, ledger, audit)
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

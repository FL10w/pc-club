//go:build integration

package service

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	"myproject/internal/model"
	"myproject/internal/money"
)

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

func orderPaymentPGAssertPayment(t *testing.T, f *orderPGFixture, orderID, userID int64, method, amount, balanceAfter string) {
	t.Helper()
	var paymentID, paymentUser int64
	var paid, purpose, actualMethod, status string
	var paidAt bool
	err := f.pool.QueryRow(f.ctx, `SELECT payment_id,user_id,amount::text,purpose,method,status,paid_at IS NOT NULL
		FROM payments WHERE order_id=$1`, orderID).Scan(&paymentID, &paymentUser, &paid, &purpose, &actualMethod, &status, &paidAt)
	if err != nil {
		t.Fatal(err)
	}
	if paymentUser != userID || paid != amount || purpose != "order" || actualMethod != method || status != "succeeded" || !paidAt {
		t.Fatalf("wrong payment: user=%d amount=%s purpose=%s method=%s status=%s paid_at=%v", paymentUser, paid, purpose, actualMethod, status, paidAt)
	}
	var count int
	if err := f.pool.QueryRow(f.ctx, "SELECT COUNT(*) FROM balance_transactions WHERE payment_id=$1", paymentID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if method != "balance" {
		if count != 0 {
			t.Fatal("cash/card payment created a wallet debit")
		}
		return
	}
	if count != 1 {
		t.Fatalf("wallet payment has %d ledger entries, want one", count)
	}
	var ledgerUser, ledgerPayment int64
	var kind, debit, after string
	err = f.pool.QueryRow(f.ctx, `SELECT user_id,payment_id,transaction_type,amount::text,balance_after::text
		FROM balance_transactions WHERE payment_id=$1`, paymentID).Scan(&ledgerUser, &ledgerPayment, &kind, &debit, &after)
	if err != nil || ledgerUser != userID || ledgerPayment != paymentID || kind != "order_payment" || debit != "-"+amount || after != balanceAfter {
		t.Fatalf("wrong wallet debit: user=%d payment=%d type=%s amount=%s after=%s error=%v", ledgerUser, ledgerPayment, kind, debit, after, err)
	}
}

func TestOrderPaymentPGAllMethodsUseSnapshotsAndDeductStockOnce(t *testing.T) {
	for _, method := range []string{"cash", "card", "balance"} {
		t.Run(method, func(t *testing.T) {
			f := newOrderPGFixture(t)
			first := f.product("B08-ONE", 10.29, 10)
			second := f.product("B08-TWO", 5.11, 20)
			free := f.product("B08-FREE-LINE", 0, 7)
			order := f.create(OrderLineInput{ProductID: first.ProductID, Quantity: 2}, OrderLineInput{ProductID: second.ProductID, Quantity: 3}, OrderLineInput{ProductID: free.ProductID, Quantity: 2})
			// Current catalogue prices are irrelevant after unit_price was saved.
			changed := 999.0
			if _, err := f.products.UpdateProduct(f.ctx, f.db, first.ProductID, UpdateProductInput{Price: &changed}); err != nil {
				t.Fatal(err)
			}
			if method == "card" {
				f.exec("UPDATE food_orders SET status='awaiting_payment' WHERE order_id=$1", order.Order.OrderID)
			}
			paid, err := f.orders.PayOrder(f.ctx, f.db, order.Order.OrderID, method)
			if err != nil {
				t.Fatal(err)
			}
			if paid.Order.Status != "paid" || !paid.Order.PaidAt.Valid || money.Format(paid.TotalAmount) != "35.91" || len(paid.Items) != 3 {
				t.Fatalf("incorrect paid order: %+v", paid)
			}
			if orderPaymentPGStock(t, f, first.ProductID) != 8 || orderPaymentPGStock(t, f, second.ProductID) != 17 || orderPaymentPGStock(t, f, free.ProductID) != 5 {
				t.Fatal("stock was not decremented exactly once per ordered quantity")
			}
			balance := "100.00"
			if method == "balance" {
				balance = "64.09"
			}
			if got := orderPaymentPGBalance(t, f, f.userID); got != balance {
				t.Fatalf("balance=%s, want %s", got, balance)
			}
			orderPaymentPGAssertPayment(t, f, order.Order.OrderID, f.userID, method, "35.91", balance)
			before := orderPaymentPGSnapshot(t, f)
			if _, err := f.orders.PayOrder(f.ctx, f.db, order.Order.OrderID, method); !errors.Is(err, ErrOrderStateConflict) && !errors.Is(err, ErrOrderPaymentConflict) {
				t.Fatalf("second payment must conflict, got %v", err)
			}
			if _, err := f.orders.UpdateOrder(f.ctx, f.db, order.Order.OrderID, UpdateOrderInput{Items: []OrderLineInput{{ProductID: first.ProductID, Quantity: 1}}}); !errors.Is(err, ErrOrderStateConflict) {
				t.Fatalf("paid order remained editable: %v", err)
			}
			if err := f.orders.CancelOrder(f.ctx, f.db, order.Order.OrderID); !errors.Is(err, ErrOrderStateConflict) {
				t.Fatalf("paid order remained cancellable: %v", err)
			}
			if before != orderPaymentPGSnapshot(t, f) {
				t.Fatal("repeated payment or rejected mutation changed records")
			}
		})
	}
}

func TestOrderPaymentPGValidationAndShortagesDoNotChangeRecords(t *testing.T) {
	for _, stage := range []string{"balance", "stock", "inactive", "cancelled", "existing payment", "zero total", "method", "missing"} {
		t.Run(stage, func(t *testing.T) {
			f := newOrderPGFixture(t)
			price := 10.0
			if stage == "balance" {
				price = 150
			} else if stage == "zero total" {
				price = 0
			}
			p := f.product("B08-VALIDATION", price, 5)
			order := f.create(OrderLineInput{ProductID: p.ProductID, Quantity: 2})
			method, orderID, want := "balance", order.Order.OrderID, ErrInsufficientBalance
			switch stage {
			case "stock":
				f.exec("UPDATE products SET stock_quantity=1 WHERE product_id=$1", p.ProductID)
				want = ErrOrderInsufficientStock
			case "inactive":
				flag := false
				if _, err := f.products.UpdateProduct(f.ctx, f.db, p.ProductID, UpdateProductInput{IsActive: &flag}); err != nil {
					t.Fatal(err)
				}
				want = ErrOrderProductInactive
			case "cancelled":
				if err := f.orders.CancelOrder(f.ctx, f.db, orderID); err != nil {
					t.Fatal(err)
				}
				want = ErrOrderStateConflict
			case "existing payment":
				f.exec(`INSERT INTO payments(user_id,order_id,amount,purpose,method,status,paid_at)
					VALUES ($1,$2,20,'order','cash','succeeded',CURRENT_TIMESTAMP)`, f.userID, orderID)
				want = ErrOrderStateConflict
			case "zero total":
				want = ErrOrderZeroTotal
			case "method":
				method, want = "free", ErrInvalidPaymentMethod
			case "missing":
				orderID, want = orderID+1000, ErrOrderNotFound
			}
			before := orderPaymentPGSnapshot(t, f)
			if _, err := f.orders.PayOrder(f.ctx, f.db, orderID, method); !errors.Is(err, want) {
				t.Fatalf("want %v, got %v", want, err)
			}
			if after := orderPaymentPGSnapshot(t, f); before != after {
				t.Fatal("failed payment changed order, balance, stock, payment, ledger or audit")
			}
		})
	}
}

func TestOrderPaymentPGErrorsRollBackAllChanges(t *testing.T) {
	for _, stage := range []string{"payment", "ledger", "stock", "payment audit", "order audit", "commit"} {
		t.Run(stage, func(t *testing.T) {
			f := newOrderPGFixture(t)
			first, second := f.product("B08-FAIL-ONE", 10, 5), f.product("B08-FAIL-TWO", 20, 5)
			order := f.create(OrderLineInput{ProductID: first.ProductID, Quantity: 1}, OrderLineInput{ProductID: second.ProductID, Quantity: 1})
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
				f.exec(`CREATE TRIGGER b08_fail BEFORE INSERT ON audit_log FOR EACH ROW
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

func TestOrderPaymentPGConcurrentSameOrderChargesOnce(t *testing.T) {
	f := newOrderPGFixture(t)
	p := f.product("B08-SAME-ORDER", 75, 10)
	order := f.create(OrderLineInput{ProductID: p.ProductID, Quantity: 1})
	start, outcomes := make(chan struct{}), make(chan error, 10)
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := f.orders.PayOrder(f.ctx, f.db, order.Order.OrderID, "balance")
			outcomes <- err
		}()
	}
	close(start)
	wg.Wait()
	close(outcomes)
	successes := 0
	for err := range outcomes {
		if err == nil {
			successes++
		} else if !errors.Is(err, ErrOrderStateConflict) && !errors.Is(err, ErrOrderPaymentConflict) {
			t.Fatalf("unexpected concurrent result: %v", err)
		}
	}
	if successes != 1 || orderPaymentPGStock(t, f, p.ProductID) != 9 || orderPaymentPGBalance(t, f, f.userID) != "25.00" {
		t.Fatalf("same order was not paid exactly once: successes=%d", successes)
	}
	orderPaymentPGAssertPayment(t, f, order.Order.OrderID, f.userID, "balance", "75.00", "25.00")
}

func TestOrderPaymentPGDifferentOrdersCannotOverspendOneWallet(t *testing.T) {
	f := newOrderPGFixture(t)
	p := f.product("B08-SAME-WALLET", 75, 10)
	orders := []*model.OrderDetails{f.create(OrderLineInput{ProductID: p.ProductID, Quantity: 1}), f.create(OrderLineInput{ProductID: p.ProductID, Quantity: 1})}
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
		} else if errors.Is(err, ErrInsufficientBalance) {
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
	first := f.create(OrderLineInput{ProductID: p.ProductID, Quantity: 1})
	other := f.insertID("INSERT INTO users(username,email,password_hash) VALUES ('b08-other','b08-other@example.test','unused') RETURNING user_id")
	if _, err := f.balance.TopUp(f.ctx, f.db, other, "100", "cash", "other-funding"); err != nil {
		t.Fatal(err)
	}
	second, err := f.orders.CreateOrder(f.ctx, f.db, CreateOrderInput{UserID: other, Items: []OrderLineInput{{ProductID: p.ProductID, Quantity: 1}}})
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
		} else if errors.Is(err, ErrOrderInsufficientStock) {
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

func TestOrderPaymentPGReverseProductSetsUseConsistentLockOrder(t *testing.T) {
	f := newOrderPGFixture(t)
	first, second := f.product("B08-REVERSE-ONE", 10, 10), f.product("B08-REVERSE-TWO", 20, 10)
	one := f.create(OrderLineInput{ProductID: first.ProductID, Quantity: 1}, OrderLineInput{ProductID: second.ProductID, Quantity: 1})
	other := f.insertID("INSERT INTO users(username,email,password_hash) VALUES ('b08-reverse','b08-reverse@example.test','unused') RETURNING user_id")
	two, err := f.orders.CreateOrder(f.ctx, f.db, CreateOrderInput{UserID: other, Items: []OrderLineInput{{ProductID: second.ProductID, Quantity: 1}, {ProductID: first.ProductID, Quantity: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	start, outcomes := make(chan struct{}), make(chan error, 2)
	for _, id := range []int64{one.Order.OrderID, two.Order.OrderID} {
		go func(id int64) {
			<-start
			_, err := f.orders.PayOrder(f.ctx, f.db, id, "cash")
			outcomes <- err
		}(id)
	}
	close(start)
	for i := 0; i < 2; i++ {
		if err := <-outcomes; err != nil {
			t.Fatalf("reverse product sets deadlocked or failed: %v", err)
		}
	}
	if orderPaymentPGStock(t, f, first.ProductID) != 8 || orderPaymentPGStock(t, f, second.ProductID) != 8 {
		t.Fatal("reverse product orders did not both consume one unit")
	}
}

func TestOrderPaymentPGConcurrentEditOrCancelIsSerialized(t *testing.T) {
	for _, action := range []string{"edit", "cancel"} {
		t.Run(action, func(t *testing.T) {
			f := newOrderPGFixture(t)
			p := f.product("B08-EDIT-PAY", 10, 10)
			order := f.create(OrderLineInput{ProductID: p.ProductID, Quantity: 1})
			start, payResult, mutationResult := make(chan struct{}), make(chan error, 1), make(chan error, 1)
			go func() {
				<-start
				_, err := f.orders.PayOrder(f.ctx, f.db, order.Order.OrderID, "balance")
				payResult <- err
			}()
			go func() {
				<-start
				var err error
				if action == "edit" {
					_, err = f.orders.UpdateOrder(f.ctx, f.db, order.Order.OrderID, UpdateOrderInput{Items: []OrderLineInput{{ProductID: p.ProductID, Quantity: 2}}})
				} else {
					err = f.orders.CancelOrder(f.ctx, f.db, order.Order.OrderID)
				}
				mutationResult <- err
			}()
			close(start)
			payErr, mutationErr := <-payResult, <-mutationResult
			stored, err := f.orders.GetOrder(f.ctx, f.db, order.Order.OrderID)
			if err != nil {
				t.Fatal(err)
			}
			if stored.Order.Status == "paid" {
				if payErr != nil || (mutationErr != nil && !errors.Is(mutationErr, ErrOrderStateConflict)) {
					t.Fatalf("unexpected pay/mutation results: %v / %v", payErr, mutationErr)
				}
				quantity := stored.Items[0].Quantity
				wantBalance := "90.00"
				if quantity == 2 {
					wantBalance = "80.00"
				}
				if orderPaymentPGStock(t, f, p.ProductID) != 10-quantity || orderPaymentPGBalance(t, f, f.userID) != wantBalance {
					t.Fatal("payment used a mixed order composition")
				}
			} else if action == "cancel" && stored.Order.Status == "cancelled" {
				if mutationErr != nil || !errors.Is(payErr, ErrOrderStateConflict) || orderPaymentPGStock(t, f, p.ProductID) != 10 || orderPaymentPGBalance(t, f, f.userID) != "100.00" {
					t.Fatalf("cancel/payment race left partial changes: %v/%v", payErr, mutationErr)
				}
			} else {
				t.Fatalf("unexpected order state after race: %s", stored.Order.Status)
			}
		})
	}
}

func TestOrderPaymentPGConcurrentTopUpAndSessionShareUserLockOrder(t *testing.T) {
	for _, competing := range []string{"topup", "session", "draft"} {
		t.Run(competing, func(t *testing.T) {
			f := newOrderPGFixture(t)
			p := f.product("B08-COMPATIBILITY", 75, 10)
			order := f.create(OrderLineInput{ProductID: p.ProductID, Quantity: 1})
			start, outcomes := make(chan struct{}), make(chan error, 2)
			go func() {
				<-start
				_, err := f.orders.PayOrder(f.ctx, f.db, order.Order.OrderID, "balance")
				outcomes <- err
			}()
			go func() {
				<-start
				var err error
				switch competing {
				case "topup":
					_, err = f.balance.TopUp(f.ctx, f.db, f.userID, "50", "cash", "b08-parallel-topup")
				case "session":
					_, err = f.start("balance", "", 0)
				case "draft":
					_, err = f.orders.CreateOrder(f.ctx, f.db, CreateOrderInput{UserID: f.userID, Items: []OrderLineInput{{ProductID: p.ProductID, Quantity: 1}}})
				}
				outcomes <- err
			}()
			close(start)
			successes := 0
			for i := 0; i < 2; i++ {
				err := <-outcomes
				if err == nil {
					successes++
				} else if competing != "session" || !errors.Is(err, ErrInsufficientBalance) {
					t.Fatalf("incompatible lock order: %v", err)
				}
			}
			if competing == "session" {
				if successes != 1 || orderPaymentPGBalance(t, f, f.userID) != "25.00" {
					t.Fatalf("concurrent financial operations overspent wallet: successes=%d", successes)
				}
			} else if competing == "topup" {
				if successes != 2 || orderPaymentPGBalance(t, f, f.userID) != "75.00" {
					t.Fatal("top-up and payment lost a balance change")
				}
			} else if successes != 2 || orderPaymentPGStock(t, f, p.ProductID) != 9 {
				t.Fatal("draft creation and payment did not both finish without extra stock changes")
			}
		})
	}
}

func TestOrderPaymentPGConcurrentLinkedProductDeletionDoesNotDeadlock(t *testing.T) {
	f := newOrderPGFixture(t)
	p := f.product("B08-DELETE-RACE", 10, 10)
	order := f.create(OrderLineInput{ProductID: p.ProductID, Quantity: 1})
	start, paymentResult, deletionResult := make(chan struct{}), make(chan error, 1), make(chan error, 1)
	go func() {
		<-start
		_, err := f.orders.PayOrder(f.ctx, f.db, order.Order.OrderID, "cash")
		paymentResult <- err
	}()
	go func() {
		<-start
		deletionResult <- f.products.DeleteProduct(f.ctx, f.db, p.ProductID)
	}()
	close(start)
	payErr, deleteErr := <-paymentResult, <-deletionResult
	if payErr != nil || !errors.Is(deleteErr, ErrProductHasRelations) {
		t.Fatalf("payment/product-delete lock conflict: payment=%v deletion=%v", payErr, deleteErr)
	}
	if orderPaymentPGStock(t, f, p.ProductID) != 9 {
		t.Fatal("concurrent deletion changed the paid product's stock")
	}
}

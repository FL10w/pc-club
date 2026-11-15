//go:build integration

package service

import (
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"

	"myproject/internal/model"
	"myproject/internal/money"
	"myproject/internal/repository"
)

// The shared fixture creates a fresh, randomly named database for each test.
// No order, product or payment data in TEST_POSTGRES_URL's database is changed.
type orderPGFixture struct {
	*sessionPGFixture
	orders   OrderUseCase
	products ProductUseCase
}

func newOrderPGFixture(t *testing.T) *orderPGFixture {
	f := newSessionPGFixture(t, "75", "100")
	return &orderPGFixture{
		sessionPGFixture: f,
		orders:           NewOrderUseCase(repository.NewUserRepository(), repository.NewMoneyRepository(), repository.NewAuditRepository()),
		products:         NewProductUseCase(repository.NewMoneyRepository()),
	}
}

func (f *orderPGFixture) product(sku string, price float64, stock int) *model.Product {
	f.t.Helper()
	p, err := f.products.CreateProduct(f.ctx, f.db, CreateProductInput{
		SKU: sku, Name: sku, Category: "B07", Price: price, StockQuantity: stock,
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return p
}

func (f *orderPGFixture) create(items ...OrderLineInput) *model.OrderDetails {
	f.t.Helper()
	order, err := f.orders.CreateOrder(f.ctx, f.db, CreateOrderInput{UserID: f.userID, Items: items})
	if err != nil {
		f.t.Fatal(err)
	}
	return order
}

func orderPGLine(order *model.OrderDetails, productID int64) (model.OrderItem, bool) {
	for _, item := range order.Items {
		if item.ProductID == productID {
			return item, true
		}
	}
	return model.OrderItem{}, false
}

// Orders may change, but drafting/editing/cancelling them must never change
// inventory, user balances, payments, or wallet ledger entries.
func (f *orderPGFixture) financialSnapshot() string {
	f.t.Helper()
	var snapshot string
	if err := f.pool.QueryRow(f.ctx, `SELECT jsonb_build_object(
		'users', (SELECT jsonb_agg(to_jsonb(u) ORDER BY u.user_id) FROM users u),
		'products_stock', (SELECT jsonb_agg(jsonb_build_array(p.product_id,p.stock_quantity) ORDER BY p.product_id) FROM products p),
		'payments', (SELECT jsonb_agg(to_jsonb(p) ORDER BY p.payment_id) FROM payments p),
		'ledger', (SELECT jsonb_agg(to_jsonb(b) ORDER BY b.transaction_id) FROM balance_transactions b)
	)::text`).Scan(&snapshot); err != nil {
		f.t.Fatal(err)
	}
	return snapshot
}

func (f *orderPGFixture) orderSnapshot() string {
	f.t.Helper()
	var snapshot string
	if err := f.pool.QueryRow(f.ctx, `SELECT jsonb_build_object(
		'orders', (SELECT jsonb_agg(to_jsonb(o) ORDER BY o.order_id) FROM food_orders o),
		'items', (SELECT jsonb_agg(to_jsonb(i) ORDER BY i.order_item_id) FROM order_items i),
		'audit', (SELECT jsonb_agg(to_jsonb(a) ORDER BY a.audit_id) FROM audit_log a WHERE a.entity_name='food_orders')
	)::text`).Scan(&snapshot); err != nil {
		f.t.Fatal(err)
	}
	return snapshot
}

func TestOrderPGCreatesSeveralItemsWithExactTotalWithoutPaymentOrStockWrite(t *testing.T) {
	f := newOrderPGFixture(t)
	first := f.product("B07-CENTS", 0.29, 20)
	second := f.product("B07-DRINK", 80.50, 20)
	free := f.product("B07-FREE", 0, 20)
	before := f.financialSnapshot()
	note := "Two drinks and small items"
	order, err := f.orders.CreateOrder(f.ctx, f.db, CreateOrderInput{UserID: f.userID, Note: &note, Items: []OrderLineInput{
		{ProductID: first.ProductID, Quantity: 3},
		{ProductID: second.ProductID, Quantity: 2},
		{ProductID: free.ProductID, Quantity: 4},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if order.Order.OrderID <= 0 || order.Order.UserID != f.userID || order.Order.Status != "new" ||
		order.Order.Note.String != note || order.Order.SessionID.Valid || order.Order.PaidAt.Valid ||
		order.Order.CreatedAt.IsZero() || len(order.Items) != 3 || money.Format(order.TotalAmount) != "161.87" {
		t.Fatalf("incorrect created order: %+v", order)
	}
	for _, expected := range []struct {
		product *model.Product
		qty     int
	}{{first, 3}, {second, 2}, {free, 4}} {
		item, ok := orderPGLine(order, expected.product.ProductID)
		if !ok || item.OrderID != order.Order.OrderID || item.OrderItemID <= 0 || item.Quantity != expected.qty || item.UnitPrice != expected.product.Price {
			t.Fatalf("incorrect order line for product %d: %+v", expected.product.ProductID, item)
		}
	}
	got, err := f.orders.GetOrder(f.ctx, f.db, order.Order.OrderID)
	if err != nil || money.Format(got.TotalAmount) != "161.87" || len(got.Items) != 3 {
		t.Fatalf("GET lost order lines or total: %+v, error=%v", got, err)
	}
	if after := f.financialSnapshot(); before != after {
		t.Fatal("creating/reading a draft changed stock, balances, payments, or ledger entries")
	}
	var audits int
	if err := f.pool.QueryRow(f.ctx, "SELECT COUNT(*) FROM audit_log WHERE entity_name='food_orders' AND entity_id=$1 AND operation='INSERT'", order.Order.OrderID).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("expected one atomic order audit, got %d, error=%v", audits, err)
	}
}

func TestOrderPGRejectsMissingInactiveAndUnavailableProductsAtomically(t *testing.T) {
	f := newOrderPGFixture(t)
	active := f.product("B07-ACTIVE", 10, 2)
	inactive := f.product("B07-INACTIVE", 10, 2)
	flag := false
	if _, err := f.products.UpdateProduct(f.ctx, f.db, inactive.ProductID, UpdateProductInput{IsActive: &flag}); err != nil {
		t.Fatal(err)
	}
	beforeMoney, beforeOrders := f.financialSnapshot(), f.orderSnapshot()
	for _, tc := range []struct {
		name  string
		input CreateOrderInput
		want  error
	}{
		{"missing user", CreateOrderInput{UserID: f.userID + 1000, Items: []OrderLineInput{{ProductID: active.ProductID, Quantity: 1}}}, ErrUserNotFound},
		{"missing product", CreateOrderInput{UserID: f.userID, Items: []OrderLineInput{{ProductID: active.ProductID, Quantity: 1}, {ProductID: active.ProductID + 1000, Quantity: 1}}}, ErrProductNotFound},
		{"inactive product", CreateOrderInput{UserID: f.userID, Items: []OrderLineInput{{ProductID: inactive.ProductID, Quantity: 1}}}, ErrOrderProductInactive},
		{"insufficient stock", CreateOrderInput{UserID: f.userID, Items: []OrderLineInput{{ProductID: active.ProductID, Quantity: 3}}}, ErrOrderInsufficientStock},
		{"zero quantity", CreateOrderInput{UserID: f.userID, Items: []OrderLineInput{{ProductID: active.ProductID, Quantity: 0}}}, ErrInvalidOrderInput},
		{"negative quantity", CreateOrderInput{UserID: f.userID, Items: []OrderLineInput{{ProductID: active.ProductID, Quantity: -1}}}, ErrInvalidOrderInput},
		{"duplicate product", CreateOrderInput{UserID: f.userID, Items: []OrderLineInput{{ProductID: active.ProductID, Quantity: 1}, {ProductID: active.ProductID, Quantity: 1}}}, ErrInvalidOrderInput},
		{"empty order", CreateOrderInput{UserID: f.userID, Items: []OrderLineInput{}}, ErrInvalidOrderInput},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := f.orders.CreateOrder(f.ctx, f.db, tc.input); !errors.Is(err, tc.want) {
				t.Fatalf("want %v, got %v", tc.want, err)
			}
		})
	}
	if beforeMoney != f.financialSnapshot() || beforeOrders != f.orderSnapshot() {
		t.Fatal("rejected orders left partial records or financial/inventory changes")
	}
	large := f.product("B07-LARGE", 9999999999.99, 2)
	if _, err := f.orders.CreateOrder(f.ctx, f.db, CreateOrderInput{UserID: f.userID, Items: []OrderLineInput{{ProductID: large.ProductID, Quantity: 2}}}); !errors.Is(err, ErrOrderTotalLimit) {
		t.Fatalf("oversized order total was not rejected: %v", err)
	}
}

func TestOrderPGPatchKeepsExistingPriceSnapshotsAndReplacesComposition(t *testing.T) {
	f := newOrderPGFixture(t)
	first := f.product("B07-KEEP", 10.25, 20)
	removed := f.product("B07-REMOVE", 0.29, 20)
	added := f.product("B07-ADD", 6.50, 20)
	order := f.create(OrderLineInput{ProductID: first.ProductID, Quantity: 2}, OrderLineInput{ProductID: removed.ProductID, Quantity: 3})
	oldLine, _ := orderPGLine(order, first.ProductID)
	newPrice := 99.0
	if _, err := f.products.UpdateProduct(f.ctx, f.db, first.ProductID, UpdateProductInput{Price: &newPrice}); err != nil {
		t.Fatal(err)
	}
	stored, err := f.orders.GetOrder(f.ctx, f.db, order.Order.OrderID)
	if err != nil || money.Format(stored.TotalAmount) != "21.37" {
		t.Fatalf("product price update changed an order snapshot: %+v, error=%v", stored, err)
	}
	before := f.financialSnapshot()
	note := "Changed composition"
	updated, err := f.orders.UpdateOrder(f.ctx, f.db, order.Order.OrderID, UpdateOrderInput{Note: &note, Items: []OrderLineInput{
		{ProductID: first.ProductID, Quantity: 3}, {ProductID: added.ProductID, Quantity: 2},
	}})
	if err != nil {
		t.Fatal(err)
	}
	retained, ok := orderPGLine(updated, first.ProductID)
	if !ok || retained.OrderItemID != oldLine.OrderItemID || retained.UnitPrice != 10.25 || retained.Quantity != 3 {
		t.Fatalf("PATCH replaced the retained price snapshot or line ID: %+v", retained)
	}
	newLine, ok := orderPGLine(updated, added.ProductID)
	if !ok || newLine.UnitPrice != added.Price || newLine.Quantity != 2 || len(updated.Items) != 2 ||
		money.Format(updated.TotalAmount) != "43.75" || updated.Order.Note.String != note {
		t.Fatalf("incorrect new composition: %+v", updated)
	}
	if _, found := orderPGLine(updated, removed.ProductID); found {
		t.Fatal("removed product is still part of the order")
	}
	noteOnly := "Only note changes"
	updated, err = f.orders.UpdateOrder(f.ctx, f.db, order.Order.OrderID, UpdateOrderInput{Note: &noteOnly})
	if err != nil || updated.Order.Note.String != noteOnly || money.Format(updated.TotalAmount) != "43.75" {
		t.Fatalf("note-only PATCH changed prices or composition: %+v, error=%v", updated, err)
	}
	if before != f.financialSnapshot() {
		t.Fatal("editing an unpaid order changed inventory or money")
	}
}

func TestOrderPGCancellationListsAndUserHistory(t *testing.T) {
	f := newOrderPGFixture(t)
	p := f.product("B07-HISTORY", 10, 20)
	first := f.create(OrderLineInput{ProductID: p.ProductID, Quantity: 1})
	second := f.create(OrderLineInput{ProductID: p.ProductID, Quantity: 2})
	otherUser := f.insertID("INSERT INTO users(username,email,password_hash) VALUES ('b07-other','b07-other@example.test','unused') RETURNING user_id")
	other, err := f.orders.CreateOrder(f.ctx, f.db, CreateOrderInput{UserID: otherUser, Items: []OrderLineInput{{ProductID: p.ProductID, Quantity: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	emptyUser := f.insertID("INSERT INTO users(username,email,password_hash) VALUES ('b07-empty','b07-empty@example.test','unused') RETURNING user_id")
	before := f.financialSnapshot()
	if err := f.orders.CancelOrder(f.ctx, f.db, first.Order.OrderID); err != nil {
		t.Fatal(err)
	}
	cancelled, err := f.orders.GetOrder(f.ctx, f.db, first.Order.OrderID)
	if err != nil || cancelled.Order.Status != "cancelled" || len(cancelled.Items) != 1 || cancelled.Items[0].OrderItemID != first.Items[0].OrderItemID {
		t.Fatalf("cancellation must retain order and lines: %+v, error=%v", cancelled, err)
	}
	if err := f.orders.CancelOrder(f.ctx, f.db, first.Order.OrderID); !errors.Is(err, ErrOrderStateConflict) {
		t.Fatalf("cancelled order should not be cancelled again: %v", err)
	}
	if _, err := f.orders.UpdateOrder(f.ctx, f.db, first.Order.OrderID, UpdateOrderInput{Items: []OrderLineInput{{ProductID: p.ProductID, Quantity: 2}}}); !errors.Is(err, ErrOrderStateConflict) {
		t.Fatalf("cancelled order composition was editable: %v", err)
	}
	orders, err := f.orders.ListOrders(f.ctx, f.db, 2, 0)
	if err != nil || len(orders) != 2 || orders[0].Order.OrderID != other.Order.OrderID || orders[1].Order.OrderID != second.Order.OrderID {
		t.Fatalf("global order pagination is incorrect: %+v, error=%v", orders, err)
	}
	page, err := f.orders.ListOrders(f.ctx, f.db, 2, 2)
	if err != nil || len(page) != 1 || page[0].Order.OrderID != first.Order.OrderID {
		t.Fatalf("global second page is incorrect: %+v, error=%v", page, err)
	}
	history, err := f.orders.ListUserOrders(f.ctx, f.db, f.userID, 50, 0)
	if err != nil || len(history) != 2 || history[0].Order.OrderID != second.Order.OrderID || history[1].Order.Status != "cancelled" {
		t.Fatalf("user history is incorrect: %+v, error=%v", history, err)
	}
	for _, value := range history {
		if value.Order.UserID != f.userID || len(value.Items) != 1 {
			t.Fatal("user history leaked another user's order or omitted its items")
		}
	}
	empty, err := f.orders.ListUserOrders(f.ctx, f.db, emptyUser, 50, 0)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty user history should be []: %#v, error=%v", empty, err)
	}
	if _, err := f.orders.ListUserOrders(f.ctx, f.db, emptyUser+1000, 50, 0); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("missing history user: %v", err)
	}
	if before != f.financialSnapshot() {
		t.Fatal("reading/cancelling orders changed inventory or money")
	}
}

func TestOrderPGPaidOrdersAndSuccessfulPaymentsPreventMutation(t *testing.T) {
	f := newOrderPGFixture(t)
	p := f.product("B07-PAID-GUARD", 10, 20)
	order := f.create(OrderLineInput{ProductID: p.ProductID, Quantity: 2})
	// This is fixture SQL for testing existing payment/status triggers, not a
	// B08 payment endpoint. A successful payment alone must already lock edits.
	f.exec(`INSERT INTO payments(user_id,order_id,amount,purpose,method,status,paid_at)
		VALUES ($1,$2,20,'order','cash','succeeded',CURRENT_TIMESTAMP)`, f.userID, order.Order.OrderID)
	for _, status := range []string{"new", "paid"} {
		if status == "paid" {
			f.exec("UPDATE food_orders SET status='paid' WHERE order_id=$1", order.Order.OrderID)
		}
		beforeMoney, beforeOrders := f.financialSnapshot(), f.orderSnapshot()
		if _, err := f.orders.UpdateOrder(f.ctx, f.db, order.Order.OrderID, UpdateOrderInput{Items: []OrderLineInput{{ProductID: p.ProductID, Quantity: 3}}}); !errors.Is(err, ErrOrderStateConflict) {
			t.Fatalf("%s order with successful payment remained editable: %v", status, err)
		}
		if err := f.orders.CancelOrder(f.ctx, f.db, order.Order.OrderID); !errors.Is(err, ErrOrderStateConflict) {
			t.Fatalf("%s order with successful payment remained cancellable: %v", status, err)
		}
		if beforeMoney != f.financialSnapshot() || beforeOrders != f.orderSnapshot() {
			t.Fatal("failed paid-order mutation changed saved records")
		}
	}
}

func TestOrderPGStorageErrorsRollBackCompleteDraftAndEdits(t *testing.T) {
	for _, stage := range []string{"second item", "create audit", "patch item", "patch audit", "cancel audit"} {
		t.Run(stage, func(t *testing.T) {
			f := newOrderPGFixture(t)
			first := f.product("B07-FIRST", 10, 20)
			second := f.product("B07-SECOND", 20, 20)
			third := f.product("B07-THIRD", 30, 20)
			var order *model.OrderDetails
			if stage == "patch item" || stage == "patch audit" || stage == "cancel audit" {
				order = f.create(OrderLineInput{ProductID: first.ProductID, Quantity: 1}, OrderLineInput{ProductID: second.ProductID, Quantity: 1})
			}
			f.exec(`CREATE FUNCTION b07_injected_failure() RETURNS TRIGGER LANGUAGE plpgsql AS $$
				BEGIN RAISE EXCEPTION 'B07 injected storage failure'; END; $$`)
			if stage == "second item" || stage == "patch item" {
				id := second.ProductID
				if stage == "patch item" {
					id = third.ProductID
				}
				f.exec(fmt.Sprintf(`CREATE TRIGGER b07_fail BEFORE INSERT ON order_items
					FOR EACH ROW WHEN (NEW.product_id=%d) EXECUTE FUNCTION b07_injected_failure()`, id))
			} else {
				f.exec(`CREATE TRIGGER b07_fail BEFORE INSERT ON audit_log FOR EACH ROW
					WHEN (NEW.entity_name='food_orders') EXECUTE FUNCTION b07_injected_failure()`)
			}
			beforeMoney, beforeOrders := f.financialSnapshot(), f.orderSnapshot()
			var err error
			switch stage {
			case "second item", "create audit":
				_, err = f.orders.CreateOrder(f.ctx, f.db, CreateOrderInput{UserID: f.userID, Items: []OrderLineInput{{ProductID: first.ProductID, Quantity: 1}, {ProductID: second.ProductID, Quantity: 1}}})
			case "patch item", "patch audit":
				note := "Must roll back"
				_, err = f.orders.UpdateOrder(f.ctx, f.db, order.Order.OrderID, UpdateOrderInput{Note: &note, Items: []OrderLineInput{{ProductID: first.ProductID, Quantity: 3}, {ProductID: third.ProductID, Quantity: 2}}})
			case "cancel audit":
				err = f.orders.CancelOrder(f.ctx, f.db, order.Order.OrderID)
			}
			if err == nil {
				t.Fatal("injected failure must reject the whole operation")
			}
			if beforeMoney != f.financialSnapshot() || beforeOrders != f.orderSnapshot() {
				t.Fatal("failed operation left a partial order, line, audit, or financial change")
			}
		})
	}
}

func TestOrderPGConcurrentDraftsDoNotReserveStockAndPatchesSerialize(t *testing.T) {
	f := newOrderPGFixture(t)
	first := f.product("B07-PARALLEL-ONE", 10, 5)
	second := f.product("B07-PARALLEL-TWO", 0.29, 5)
	before := f.financialSnapshot()
	start := make(chan struct{})
	results := make(chan *model.OrderDetails, 2)
	failures := make(chan error, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(reverse bool) {
			defer wg.Done()
			<-start
			items := []OrderLineInput{{ProductID: first.ProductID, Quantity: 4}, {ProductID: second.ProductID, Quantity: 4}}
			if reverse {
				items[0], items[1] = items[1], items[0]
			}
			order, err := f.orders.CreateOrder(f.ctx, f.db, CreateOrderInput{UserID: f.userID, Items: items})
			results <- order
			failures <- err
		}(i == 1)
	}
	close(start)
	wg.Wait()
	close(results)
	close(failures)
	for err := range failures {
		if err != nil {
			t.Fatalf("parallel draft creation failed: %v", err)
		}
	}
	var order *model.OrderDetails
	for result := range results {
		order = result
	}
	patches := make(chan *model.OrderDetails, 2)
	failures = make(chan error, 2)
	start = make(chan struct{})
	for quantity := 2; quantity <= 3; quantity++ {
		wg.Add(1)
		go func(quantity int) {
			defer wg.Done()
			<-start
			result, err := f.orders.UpdateOrder(f.ctx, f.db, order.Order.OrderID, UpdateOrderInput{Items: []OrderLineInput{{ProductID: first.ProductID, Quantity: quantity}}})
			patches <- result
			failures <- err
		}(quantity)
	}
	close(start)
	wg.Wait()
	close(patches)
	close(failures)
	for err := range failures {
		if err != nil {
			t.Fatalf("parallel draft update failed: %v", err)
		}
	}
	for result := range patches {
		if len(result.Items) != 1 || money.Format(result.TotalAmount) != money.Format(float64(result.Items[0].Quantity)*10) {
			t.Fatalf("concurrent update returned a mixed composition: %+v", result)
		}
	}
	stored, err := f.orders.GetOrder(f.ctx, f.db, order.Order.OrderID)
	if err != nil || len(stored.Items) != 1 || (stored.Items[0].Quantity != 2 && stored.Items[0].Quantity != 3) {
		t.Fatalf("concurrent PATCH left inconsistent items: %+v, error=%v", stored, err)
	}
	if before != f.financialSnapshot() {
		t.Fatal("draft operations reserved stock or changed money")
	}
}

func TestOrderPGMissingOrdersAndEmptyReadResults(t *testing.T) {
	f := newOrderPGFixture(t)
	orders, err := f.orders.ListOrders(f.ctx, f.db, 50, 0)
	if err != nil || !reflect.DeepEqual(orders, []model.OrderDetails{}) {
		t.Fatalf("empty order list should be []: %#v, error=%v", orders, err)
	}
	if _, err := f.orders.GetOrder(f.ctx, f.db, 1000); !errors.Is(err, ErrOrderNotFound) {
		t.Fatalf("missing order GET: %v", err)
	}
	if _, err := f.orders.UpdateOrder(f.ctx, f.db, 1000, UpdateOrderInput{Note: new(string)}); !errors.Is(err, ErrOrderNotFound) {
		t.Fatalf("missing order PATCH: %v", err)
	}
	if err := f.orders.CancelOrder(f.ctx, f.db, 1000); !errors.Is(err, ErrOrderNotFound) {
		t.Fatalf("missing order cancellation: %v", err)
	}
}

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

// These fakes expose only the operations that a payment may perform. Calling
// UpdateBalance or UpdateStock directly would panic: SQL triggers own those writes.
type payUnitTx struct {
	pgx.Tx
	commits, rollbacks int
	commitErr          error
}

func (tx *payUnitTx) Commit(context.Context) error   { tx.commits++; return tx.commitErr }
func (tx *payUnitTx) Rollback(context.Context) error { tx.rollbacks++; return nil }

type payUnitDB struct {
	database.DB
	h *payUnitHarness
}

func (db *payUnitDB) Begin(context.Context) (pgx.Tx, error) {
	db.h.events = append(db.h.events, "begin")
	return db.h.tx, nil
}

type payUnitUsers struct {
	repository.UserRepository
	h *payUnitHarness
}

func (r payUnitUsers) GetByIDForUpdate(_ context.Context, db database.DB, id int64) (*model.User, error) {
	r.h.record(db, "user")
	if id != r.h.order.UserID {
		r.h.t.Fatal("payment locked a different user")
	}
	user := r.h.user
	return &user, nil
}

type payUnitMoney struct {
	repository.MoneyRepository
	h *payUnitHarness
}

func (r payUnitMoney) GetOrderDetails(_ context.Context, db database.DB, id int64) (*model.OrderDetails, error) {
	r.h.record(db, "details")
	if id != r.h.order.OrderID {
		r.h.t.Fatal("payment read a different order")
	}
	return &model.OrderDetails{Order: r.h.order, Items: append([]model.OrderItem(nil), r.h.items...)}, nil
}

func (r payUnitMoney) GetOrderByIDForUpdate(_ context.Context, db database.DB, id int64) (*model.FoodOrder, error) {
	r.h.record(db, "order")
	order := r.h.order
	return &order, nil
}

func (r payUnitMoney) OrderHasSuccessfulPayment(_ context.Context, db database.DB, _ int64) (bool, error) {
	r.h.record(db, "payment guard")
	return r.h.alreadyPaid, nil
}

func (r payUnitMoney) GetProductByIDForUpdate(_ context.Context, db database.DB, id int64) (*model.Product, error) {
	r.h.record(db, "product")
	r.h.lockedProducts = append(r.h.lockedProducts, id)
	product := r.h.products[id]
	return &product, nil
}

func (r payUnitMoney) GetOrderItemsForUpdate(_ context.Context, db database.DB, _ int64) ([]model.OrderItem, error) {
	r.h.record(db, "items")
	items := append([]model.OrderItem(nil), r.h.items...)
	if r.h.changedItems {
		items[0].Quantity++
	}
	return items, nil
}

func (r payUnitMoney) CreatePayment(_ context.Context, db database.DB, payment *model.Payment) (int64, error) {
	r.h.record(db, "create payment")
	r.h.payments = append(r.h.payments, *payment)
	return 71, r.h.paymentErr
}

func (r payUnitMoney) CreateBalanceTransaction(_ context.Context, db database.DB, entry *model.BalanceTransaction) (int64, error) {
	r.h.record(db, "ledger")
	entry.BalanceAfter = 28.63
	r.h.ledger = append(r.h.ledger, *entry)
	return 81, r.h.ledgerErr
}

func (r payUnitMoney) MarkOrderPaid(_ context.Context, db database.DB, order *model.FoodOrder) error {
	r.h.record(db, "mark paid")
	if r.h.markErr != nil {
		return r.h.markErr
	}
	order.Status = "paid"
	order.PaidAt = sql.NullTime{Time: time.Now().UTC(), Valid: true}
	r.h.order = *order
	return nil
}

type payUnitAudit struct {
	repository.AuditRepository
	h *payUnitHarness
}

func (r payUnitAudit) Log(_ context.Context, db database.DB, entry *model.AuditLog) error {
	r.h.record(db, "audit")
	r.h.audits = append(r.h.audits, *entry)
	if r.h.auditErr != nil && len(r.h.audits) == r.h.failAuditAt {
		return r.h.auditErr
	}
	return nil
}

type payUnitHarness struct {
	t              *testing.T
	tx             *payUnitTx
	db             *payUnitDB
	svc            OrderUseCase
	user           model.User
	order          model.FoodOrder
	items          []model.OrderItem
	products       map[int64]model.Product
	events         []string
	lockedProducts []int64
	payments       []model.Payment
	ledger         []model.BalanceTransaction
	audits         []model.AuditLog
	alreadyPaid    bool
	changedItems   bool
	paymentErr     error
	ledgerErr      error
	markErr        error
	auditErr       error
	failAuditAt    int
}

func newPayUnitHarness(t *testing.T) *payUnitHarness {
	h := &payUnitHarness{
		t: t, tx: &payUnitTx{}, user: model.User{UserID: 5, Balance: 50, Status: "active"},
		order: model.FoodOrder{OrderID: 11, UserID: 5, Status: "new"},
		items: []model.OrderItem{
			{OrderItemID: 1, OrderID: 11, ProductID: 9, Quantity: 2, UnitPrice: 10.25},
			{OrderItemID: 2, OrderID: 11, ProductID: 2, Quantity: 3, UnitPrice: 0.29},
		},
		products: map[int64]model.Product{
			2: {ProductID: 2, Price: 999, StockQuantity: 10, IsActive: true},
			9: {ProductID: 9, Price: 999, StockQuantity: 5, IsActive: true},
		},
	}
	h.db = &payUnitDB{h: h}
	h.svc = NewOrderUseCase(payUnitUsers{h: h}, payUnitMoney{h: h}, payUnitAudit{h: h})
	return h
}

func (h *payUnitHarness) record(db database.DB, event string) {
	h.t.Helper()
	if db != h.tx {
		h.t.Fatalf("%s used a database outside the payment transaction", event)
	}
	h.events = append(h.events, event)
}

func TestOrderPaymentUsesOneTransactionAndStoredPrices(t *testing.T) {
	for _, method := range []string{"cash", "card", "balance"} {
		t.Run(method, func(t *testing.T) {
			h := newPayUnitHarness(t)
			result, err := h.svc.PayOrder(context.Background(), h.db, 11, method)
			if err != nil {
				t.Fatal(err)
			}
			if result.Order.Status != "paid" || result.TotalAmount != 21.37 || h.tx.commits != 1 {
				t.Fatalf("incorrect payment result: %+v; commits=%d", result, h.tx.commits)
			}
			if len(h.payments) != 1 {
				t.Fatal("payment must create exactly one payment row")
			}
			payment := h.payments[0]
			if payment.UserID != 5 || !payment.OrderID.Valid || payment.OrderID.Int64 != 11 ||
				payment.Purpose != "order" || payment.Method != method || payment.Status != "succeeded" ||
				payment.Amount != 21.37 || !payment.PaidAt.Valid {
				t.Fatalf("wrong order payment: %+v", payment)
			}
			if method == "balance" {
				if len(h.ledger) != 1 || h.ledger[0].TransactionType != "order_payment" || h.ledger[0].Amount != -21.37 ||
					h.ledger[0].UserID != 5 || !h.ledger[0].PaymentID.Valid || h.ledger[0].PaymentID.Int64 != 71 {
					t.Fatalf("wrong wallet debit: %+v", h.ledger)
				}
			} else if len(h.ledger) != 0 {
				t.Fatal("cash/card must not create a wallet debit")
			}
			if !reflect.DeepEqual(h.lockedProducts, []int64{2, 9}) {
				t.Fatalf("products were not locked in a stable order: %v", h.lockedProducts)
			}
			positions := make(map[string]int)
			for i, event := range h.events {
				positions[event] = i
			}
			if positions["user"] > positions["order"] || positions["order"] > positions["product"] || positions["product"] > positions["items"] {
				t.Fatalf("lock order risks a foreign-key deadlock: %v", h.events)
			}
			if len(h.audits) != 1 {
				t.Fatalf("Go must audit only the order; SQL audits payment/ledger, got %d rows", len(h.audits))
			}
			entities := map[string]string{}
			for _, event := range h.audits {
				entities[event.EntityName] = event.Operation
			}
			if entities["payments"] != "" || entities["food_orders"] != "UPDATE" {
				t.Fatalf("wrong payment audit entities: %v", entities)
			}
		})
	}
}

func TestOrderPaymentRejectsWithoutCreatingFinancialRecords(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*payUnitHarness)
		want   error
	}{
		{"insufficient funds", func(h *payUnitHarness) { h.user.Balance = 21.36 }, ErrInsufficientBalance},
		{"paid state", func(h *payUnitHarness) { h.order.Status = "paid" }, ErrOrderStateConflict},
		{"cancelled state", func(h *payUnitHarness) { h.order.Status = "cancelled" }, ErrOrderStateConflict},
		{"successful payment exists", func(h *payUnitHarness) { h.alreadyPaid = true }, ErrOrderStateConflict},
		{"insufficient stock", func(h *payUnitHarness) { p := h.products[9]; p.StockQuantity = 1; h.products[9] = p }, ErrOrderInsufficientStock},
		{"disabled product", func(h *payUnitHarness) { p := h.products[9]; p.IsActive = false; h.products[9] = p }, ErrOrderProductInactive},
		{"zero total", func(h *payUnitHarness) {
			for i := range h.items {
				h.items[i].UnitPrice = 0
			}
		}, ErrOrderZeroTotal},
		{"composition changed externally", func(h *payUnitHarness) { h.changedItems = true }, ErrOrderPaymentConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newPayUnitHarness(t)
			tc.change(h)
			_, err := h.svc.PayOrder(context.Background(), h.db, 11, "balance")
			if !errors.Is(err, tc.want) {
				t.Fatalf("want %v, got %v", tc.want, err)
			}
			if len(h.payments) != 0 || len(h.ledger) != 0 || len(h.audits) != 0 || h.tx.commits != 0 || h.tx.rollbacks == 0 {
				t.Fatalf("rejected payment wrote or committed data: payments=%d ledger=%d audit=%d", len(h.payments), len(h.ledger), len(h.audits))
			}
		})
	}
}

func TestOrderPaymentRollsBackStorageAndAuditFailures(t *testing.T) {
	for _, stage := range []string{"payment", "ledger", "stock trigger", "first audit", "commit"} {
		t.Run(stage, func(t *testing.T) {
			h := newPayUnitHarness(t)
			failure := errors.New("injected payment storage failure")
			switch stage {
			case "payment":
				h.paymentErr = failure
			case "ledger":
				h.ledgerErr = failure
			case "stock trigger":
				h.markErr = failure
			case "first audit":
				h.auditErr, h.failAuditAt = failure, 1
			case "commit":
				h.tx.commitErr = failure
			}
			_, err := h.svc.PayOrder(context.Background(), h.db, 11, "balance")
			if !errors.Is(err, failure) || h.tx.rollbacks == 0 {
				t.Fatalf("failure must propagate and attempt rollback, got %v", err)
			}
			if stage != "commit" && h.tx.commits != 0 {
				t.Fatal("a failed payment attempted commit")
			}
		})
	}
}

func TestOrderPaymentTranslatesOnlyRecognizedDatabaseFailures(t *testing.T) {
	for _, tc := range []struct {
		name, code, constraint, message, stage string
		want                                   error
	}{
		{"deadlock", "40P01", "", "deadlock detected", "payment", ErrOrderPaymentConflict},
		{"serialization", "40001", "", "serialization failure", "payment", ErrOrderPaymentConflict},
		{"lock timeout", "55P03", "", "lock unavailable", "payment", ErrOrderPaymentConflict},
		{"duplicate order payment", "23505", "uq_payments_successful_order", "", "payment", ErrOrderPaymentConflict},
		{"duplicate debit", "23505", "uq_balance_transaction_once_per_payment_type", "", "ledger", ErrOrderPaymentConflict},
		{"stock guard", "23514", "", "Insufficient stock for product 9", "mark", ErrOrderInsufficientStock},
		{"balance guard", "23514", "", "User 5 does not exist or has insufficient balance", "ledger", ErrInsufficientBalance},
		{"unknown constraint", "23514", "", "unrecognized consistency error", "payment", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newPayUnitHarness(t)
			failure := &pgconn.PgError{Code: tc.code, ConstraintName: tc.constraint, Message: tc.message}
			switch tc.stage {
			case "ledger":
				h.ledgerErr = failure
			case "mark":
				h.markErr = failure
			default:
				h.paymentErr = failure
			}
			want := tc.want
			if want == nil {
				want = failure
			}
			_, err := h.svc.PayOrder(context.Background(), h.db, 11, "balance")
			if !errors.Is(err, want) || h.tx.commits != 0 {
				t.Fatalf("want %v without commit, got %v", want, err)
			}
		})
	}
}

func TestOrderPaymentRejectsInvalidArgumentsBeforeDatabaseUse(t *testing.T) {
	svc := NewOrderUseCase(nil, nil, nil)
	if _, err := svc.PayOrder(context.Background(), nil, 0, "balance"); !errors.Is(err, ErrInvalidOrderID) {
		t.Fatalf("invalid order ID: %v", err)
	}
	if _, err := svc.PayOrder(context.Background(), nil, 11, "unsupported"); !errors.Is(err, ErrInvalidPaymentMethod) {
		t.Fatalf("invalid payment method: %v", err)
	}
}

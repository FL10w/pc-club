package service

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"sort"
	"strings"
	"time"

	"myproject/internal/database"
	"myproject/internal/model"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrOrderPaymentConflict = errors.New("заказ уже оплачен или изменяется конкурентной операцией")
	ErrOrderZeroTotal       = errors.New("нулевая стоимость заказа не допускается существующими правилами платежей")
)

func (s *orderService) PayOrder(ctx context.Context, db database.DB, id int64, method string) (*model.OrderDetails, error) {
	if id <= 0 {
		return nil, ErrInvalidOrderID
	}
	if method != "cash" && method != "card" && method != "balance" {
		return nil, ErrInvalidPaymentMethod
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	// Only use the first read to find the immutable owner. Re-read the state
	// and items after acquiring locks: this snapshot may predate a PATCH/pay.
	owner, err := s.moneyRepo.GetOrderDetails(ctx, tx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrOrderNotFound
	}
	if err != nil {
		return nil, orderPaymentError(err)
	}
	user, err := s.userRepo.GetByIDForUpdate(ctx, tx, owner.Order.UserID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrUserNotFound
	}
	if err != nil {
		return nil, orderPaymentError(err)
	}
	order, err := s.editableOrder(ctx, tx, id)
	if err != nil {
		return nil, orderPaymentError(err)
	}
	if order.UserID != user.UserID {
		return nil, ErrOrderPaymentConflict
	}
	details, err := s.moneyRepo.GetOrderDetails(ctx, tx, id)
	if err != nil {
		return nil, orderPaymentError(err)
	}
	if len(details.Items) == 0 {
		return nil, ErrInvalidOrderInput
	}

	// Product deletion checks its referenced order_items, so product locks
	// must come before item locks. Sort IDs for orders sharing several goods.
	ids := make([]int64, 0, len(details.Items))
	for _, item := range details.Items {
		ids = append(ids, item.ProductID)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	products := make(map[int64]*model.Product, len(ids))
	for _, productID := range ids {
		product, err := s.moneyRepo.GetProductByIDForUpdate(ctx, tx, productID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrProductNotFound
		}
		if err != nil {
			return nil, orderPaymentError(err)
		}
		products[productID] = product
	}
	items, err := s.moneyRepo.GetOrderItemsForUpdate(ctx, tx, id)
	if err != nil {
		return nil, orderPaymentError(err)
	}
	if !samePaymentItems(details.Items, items) {
		return nil, ErrOrderPaymentConflict
	}
	// Preserve the same response ordering as GET /api/orders/{id}; all row
	// locks have already been acquired in the database's product-ID order.
	sort.Slice(items, func(i, j int) bool { return items[i].OrderItemID < items[j].OrderItemID })
	for _, item := range items {
		product := products[item.ProductID]
		if !product.IsActive {
			return nil, ErrOrderProductInactive
		}
		if product.StockQuantity < item.Quantity {
			return nil, ErrOrderInsufficientStock
		}
	}
	total, err := orderTotal(items)
	if err != nil {
		return nil, err
	}
	if total == 0 {
		// ck_payment_free permits zero only for method=free, purpose=session.
		// Reject here instead of weakening existing financial constraints.
		return nil, ErrOrderZeroTotal
	}
	if method == "balance" && int64(math.Round(user.Balance*100)) < int64(math.Round(total*100)) {
		return nil, ErrInsufficientBalance
	}
	details.Order = *order
	details.Items = items
	details.TotalAmount = total
	oldData := orderAuditData(details)
	payment := &model.Payment{
		UserID: order.UserID, OrderID: sql.NullInt64{Int64: id, Valid: true},
		Amount: total, Purpose: "order", Method: method, Status: "succeeded",
		PaidAt: sql.NullTime{Time: time.Now().UTC(), Valid: true},
	}
	paymentID, err := s.moneyRepo.CreatePayment(ctx, tx, payment)
	if err != nil {
		return nil, orderPaymentError(err)
	}
	payment.PaymentID = paymentID
	if method == "balance" {
		ledger := &model.BalanceTransaction{
			UserID: order.UserID, PaymentID: sql.NullInt64{Int64: paymentID, Valid: true},
			TransactionType: "order_payment", Amount: -total,
		}
		transactionID, err := s.moneyRepo.CreateBalanceTransaction(ctx, tx, ledger)
		if err != nil {
			return nil, orderPaymentError(err)
		}
		ledger.TransactionID = transactionID
	}
	// This fires trg_update_stock_on_order_status. Product rows remain locked,
	// and the ledger trigger already handled the wallet; do not debit again.
	if err := s.moneyRepo.MarkOrderPaid(ctx, tx, order); err != nil {
		return nil, orderPaymentError(err)
	}
	details.Order = *order
	if err := s.auditRepo.Log(ctx, tx, &model.AuditLog{
		EntityName: "food_orders", EntityID: id, Operation: "UPDATE", OldData: oldData,
		NewData: orderAuditData(details), ChangedAt: time.Now().UTC(),
	}); err != nil {
		return nil, err
	}
	// Payment and wallet ledger rows are audited by B11 SQL triggers; the Go
	// entry above records the distinct order state change only.
	if err := tx.Commit(ctx); err != nil {
		return nil, orderPaymentError(err)
	}
	return details, nil
}

func samePaymentItems(before, after []model.OrderItem) bool {
	if len(before) != len(after) {
		return false
	}
	byID := make(map[int64]model.OrderItem, len(before))
	for _, item := range before {
		byID[item.OrderItemID] = item
	}
	for _, item := range after {
		previous, exists := byID[item.OrderItemID]
		if !exists || previous.OrderID != item.OrderID || previous.ProductID != item.ProductID ||
			previous.Quantity != item.Quantity || previous.UnitPrice != item.UnitPrice {
			return false
		}
	}
	return true
}

func orderPaymentError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "40P01", "40001", "55P03":
			return ErrOrderPaymentConflict
		case "23505":
			if pgErr.ConstraintName == "uq_payments_successful_order" || pgErr.ConstraintName == "uq_balance_transaction_once_per_payment_type" {
				return ErrOrderPaymentConflict
			}
		case "23514":
			if strings.HasPrefix(pgErr.Message, "Insufficient stock for product ") {
				return ErrOrderInsufficientStock
			}
			if strings.HasPrefix(pgErr.Message, "User ") && strings.HasSuffix(pgErr.Message, " does not exist or has insufficient balance") {
				return ErrInsufficientBalance
			}
		}
	}
	return orderWriteError(err)
}

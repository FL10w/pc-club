package service

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrInvalidOrderID         = errors.New("ID заказа должен быть положительным числом")
	ErrInvalidOrderInput      = errors.New("некорректный заказ: от 1 до 100 разных товаров с положительным целым количеством")
	ErrOrderNotFound          = errors.New("заказ не найден")
	ErrOrderStateConflict     = errors.New("состояние заказа не допускает изменение, отмену или повторную оплату")
	ErrOrderProductInactive   = errors.New("товар недоступен для заказа")
	ErrOrderInsufficientStock = errors.New("недостаточно товара на складе")
	ErrOrderTotalLimit        = errors.New("стоимость заказа превышает 9999999999.99")
)

const maxOrderTotalCents int64 = 999999999999

type OrderLineInput struct {
	ProductID int64 `json:"product_id"`
	Quantity  int   `json:"quantity"`
}

type CreateOrderInput struct {
	UserID int64            `json:"user_id"`
	Items  []OrderLineInput `json:"items"`
	Note   *string          `json:"note"`
}

// Items replaces the desired composition. Existing products retain their
// stored unit prices; only newly added products take a new price snapshot.
type UpdateOrderInput struct {
	Items []OrderLineInput `json:"items"`
	Note  *string          `json:"note"`
}

type OrderUseCase interface {
	CreateOrder(ctx context.Context, db database.DB, input CreateOrderInput) (*model.OrderDetails, error)
	GetOrder(ctx context.Context, db database.DB, id int64) (*model.OrderDetails, error)
	ListOrders(ctx context.Context, db database.DB, limit, offset int) ([]model.OrderDetails, error)
	ListUserOrders(ctx context.Context, db database.DB, userID int64, limit, offset int) ([]model.OrderDetails, error)
	UpdateOrder(ctx context.Context, db database.DB, id int64, input UpdateOrderInput) (*model.OrderDetails, error)
	CancelOrder(ctx context.Context, db database.DB, id int64) error
	PayOrder(ctx context.Context, db database.DB, id int64, method string) (*model.OrderDetails, error)
}

type orderService struct {
	userRepo  repository.UserRepository
	moneyRepo repository.MoneyRepository
	auditRepo repository.AuditRepository
}

func NewOrderUseCase(userRepo repository.UserRepository, moneyRepo repository.MoneyRepository, auditRepo repository.AuditRepository) OrderUseCase {
	return &orderService{userRepo: userRepo, moneyRepo: moneyRepo, auditRepo: auditRepo}
}

func (s *orderService) CreateOrder(ctx context.Context, db database.DB, input CreateOrderInput) (*model.OrderDetails, error) {
	if input.UserID <= 0 {
		return nil, ErrInvalidUserID
	}
	if !validOrderNote(input.Note) || !validOrderLines(input.Items) {
		return nil, ErrInvalidOrderInput
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	// Acquire the user before product locks, just as order/session payments
	// do. Otherwise an order's user FK could invert the payment lock order.
	if _, err := s.userRepo.GetByIDForUpdate(ctx, tx, input.UserID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, err
	}
	items, total, err := s.prepareOrderItems(ctx, tx, input.Items, nil)
	if err != nil {
		return nil, err
	}
	order := &model.FoodOrder{UserID: input.UserID, Status: "new"}
	if input.Note != nil {
		order.Note = sql.NullString{String: *input.Note, Valid: true}
	}
	id, err := s.moneyRepo.CreateOrder(ctx, tx, order)
	if err != nil {
		return nil, orderWriteError(err)
	}
	order.OrderID = id
	for i := range items {
		items[i].OrderID = id
		itemID, err := s.moneyRepo.CreateOrderItem(ctx, tx, &items[i])
		if err != nil {
			return nil, orderWriteError(err)
		}
		items[i].OrderItemID = itemID
	}
	details := &model.OrderDetails{Order: *order, Items: items, TotalAmount: total}
	if err := s.auditRepo.Log(ctx, tx, &model.AuditLog{
		EntityName: "food_orders", EntityID: id, Operation: "INSERT",
		NewData: orderAuditData(details), ChangedAt: time.Now().UTC(),
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, orderWriteError(err)
	}
	return details, nil
}

func (s *orderService) GetOrder(ctx context.Context, db database.DB, id int64) (*model.OrderDetails, error) {
	if id <= 0 {
		return nil, ErrInvalidOrderID
	}
	details, err := s.moneyRepo.GetOrderDetails(ctx, db, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrOrderNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := setOrderTotal(details); err != nil {
		return nil, err
	}
	return details, nil
}

func (s *orderService) ListOrders(ctx context.Context, db database.DB, limit, offset int) ([]model.OrderDetails, error) {
	if limit < 1 || limit > 100 || offset < 0 {
		return nil, ErrInvalidPagination
	}
	return s.listOrders(ctx, db, 0, limit, offset)
}

func (s *orderService) ListUserOrders(ctx context.Context, db database.DB, userID int64, limit, offset int) ([]model.OrderDetails, error) {
	if userID <= 0 {
		return nil, ErrInvalidUserID
	}
	if limit < 1 || limit > 100 || offset < 0 {
		return nil, ErrInvalidPagination
	}
	if err := s.checkUser(ctx, db, userID); err != nil {
		return nil, err
	}
	return s.listOrders(ctx, db, userID, limit, offset)
}

func (s *orderService) listOrders(ctx context.Context, db database.DB, userID int64, limit, offset int) ([]model.OrderDetails, error) {
	orders, err := s.moneyRepo.ListOrderDetails(ctx, db, userID, limit, offset)
	if err != nil {
		return nil, err
	}
	for i := range orders {
		if err := setOrderTotal(&orders[i]); err != nil {
			return nil, err
		}
	}
	return orders, nil
}

func (s *orderService) UpdateOrder(ctx context.Context, db database.DB, id int64, input UpdateOrderInput) (*model.OrderDetails, error) {
	if id <= 0 {
		return nil, ErrInvalidOrderID
	}
	if (input.Items == nil && input.Note == nil) || !validOrderNote(input.Note) ||
		(input.Items != nil && !validOrderLines(input.Items)) {
		return nil, ErrInvalidOrderInput
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	order, err := s.editableOrder(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	previous, err := s.moneyRepo.GetOrderDetails(ctx, tx, id)
	if err != nil {
		return nil, orderWriteError(err)
	}
	if err := setOrderTotal(previous); err != nil {
		return nil, err
	}
	oldData := orderAuditData(previous)
	if input.Items != nil {
		items, _, err := s.prepareOrderItems(ctx, tx, input.Items, previous.Items)
		if err != nil {
			return nil, err
		}
		if err := s.applyOrderItems(ctx, tx, id, previous.Items, items); err != nil {
			return nil, err
		}
	}
	if input.Note != nil {
		order.Note = sql.NullString{String: *input.Note, Valid: true}
	}
	// Touch the header's updated_at even when only the composition changed.
	if err := s.moneyRepo.UpdateOrderNote(ctx, tx, order); err != nil {
		return nil, orderWriteError(err)
	}
	details, err := s.moneyRepo.GetOrderDetails(ctx, tx, id)
	if err != nil {
		return nil, orderWriteError(err)
	}
	if err := setOrderTotal(details); err != nil {
		return nil, err
	}
	if err := s.auditRepo.Log(ctx, tx, &model.AuditLog{
		EntityName: "food_orders", EntityID: id, Operation: "UPDATE", OldData: oldData,
		NewData: orderAuditData(details), ChangedAt: time.Now().UTC(),
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, orderWriteError(err)
	}
	return details, nil
}

func (s *orderService) CancelOrder(ctx context.Context, db database.DB, id int64) error {
	if id <= 0 {
		return ErrInvalidOrderID
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	order, err := s.editableOrder(ctx, tx, id)
	if err != nil {
		return err
	}
	if err := s.moneyRepo.CancelOrder(ctx, tx, id); err != nil {
		return orderWriteError(err)
	}
	if err := s.auditRepo.Log(ctx, tx, &model.AuditLog{
		EntityName: "food_orders", EntityID: id, Operation: "UPDATE",
		OldData:   marshalAuditData(map[string]any{"status": order.Status}),
		NewData:   marshalAuditData(map[string]any{"status": "cancelled"}),
		ChangedAt: time.Now().UTC(),
	}); err != nil {
		return err
	}
	return orderWriteError(tx.Commit(ctx))
}

func (s *orderService) checkUser(ctx context.Context, db database.DB, userID int64) error {
	_, err := s.userRepo.GetByID(ctx, db, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrUserNotFound
	}
	return err
}

func (s *orderService) editableOrder(ctx context.Context, db database.DB, id int64) (*model.FoodOrder, error) {
	order, err := s.moneyRepo.GetOrderByIDForUpdate(ctx, db, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrOrderNotFound
	}
	if err != nil {
		return nil, err
	}
	if order.Status != "new" && order.Status != "awaiting_payment" {
		return nil, ErrOrderStateConflict
	}
	paid, err := s.moneyRepo.OrderHasSuccessfulPayment(ctx, db, id)
	if err != nil {
		return nil, err
	}
	if paid {
		return nil, ErrOrderStateConflict
	}
	return order, nil
}

func (s *orderService) prepareOrderItems(ctx context.Context, db database.DB, input []OrderLineInput, previous []model.OrderItem) ([]model.OrderItem, float64, error) {
	oldItems := make(map[int64]model.OrderItem, len(previous))
	for _, item := range previous {
		oldItems[item.ProductID] = item
	}
	// A consistent lock order avoids deadlocks for overlapping product sets.
	ids := make([]int64, 0, len(input))
	for _, item := range input {
		ids = append(ids, item.ProductID)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	products := make(map[int64]*model.Product, len(ids))
	for _, id := range ids {
		product, err := s.moneyRepo.GetProductByIDForShare(ctx, db, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, 0, ErrProductNotFound
		}
		if err != nil {
			return nil, 0, err
		}
		if !product.IsActive || !validProductPrice(product.Price) {
			return nil, 0, ErrOrderProductInactive
		}
		products[id] = product
	}
	items := make([]model.OrderItem, 0, len(input))
	for _, line := range input {
		product := products[line.ProductID]
		if product.StockQuantity < line.Quantity {
			return nil, 0, ErrOrderInsufficientStock
		}
		item, exists := oldItems[line.ProductID]
		if !exists {
			item = model.OrderItem{ProductID: line.ProductID, UnitPrice: product.Price}
		}
		item.Quantity = line.Quantity
		items = append(items, item)
	}
	total, err := orderTotal(items)
	return items, total, err
}

func (s *orderService) applyOrderItems(ctx context.Context, db database.DB, id int64, previous, desired []model.OrderItem) error {
	wanted := make(map[int64]bool, len(desired))
	for _, item := range desired {
		wanted[item.ProductID] = true
	}
	for _, item := range previous {
		if !wanted[item.ProductID] {
			if err := s.moneyRepo.DeleteOrderItem(ctx, db, id, item.ProductID); err != nil {
				return orderWriteError(err)
			}
		}
	}
	for i := range desired {
		item := &desired[i]
		if item.OrderItemID != 0 {
			if err := s.moneyRepo.UpdateOrderItemQuantity(ctx, db, id, item.ProductID, item.Quantity); err != nil {
				return orderWriteError(err)
			}
		} else {
			item.OrderID = id
			if _, err := s.moneyRepo.CreateOrderItem(ctx, db, item); err != nil {
				return orderWriteError(err)
			}
		}
	}
	return nil
}

func validOrderLines(items []OrderLineInput) bool {
	if len(items) == 0 || len(items) > 100 {
		return false
	}
	seen := make(map[int64]bool, len(items))
	for _, item := range items {
		if item.ProductID <= 0 || item.Quantity <= 0 || item.Quantity > maxProductStock || seen[item.ProductID] {
			return false
		}
		seen[item.ProductID] = true
	}
	return true
}

func validOrderNote(note *string) bool {
	return note == nil || (utf8.ValidString(*note) && !strings.ContainsRune(*note, '\x00'))
}

func orderTotal(items []model.OrderItem) (float64, error) {
	var total int64
	for _, item := range items {
		if item.Quantity <= 0 || !validProductPrice(item.UnitPrice) {
			return 0, ErrInvalidOrderInput
		}
		cents := int64(math.Round(item.UnitPrice * 100))
		quantity := int64(item.Quantity)
		if cents > (maxOrderTotalCents-total)/quantity {
			return 0, ErrOrderTotalLimit
		}
		total += cents * quantity
	}
	return float64(total) / 100, nil
}

func setOrderTotal(details *model.OrderDetails) error {
	total, err := orderTotal(details.Items)
	details.TotalAmount = total
	return err
}

func orderAuditData(details *model.OrderDetails) string {
	var note any
	if details.Order.Note.Valid {
		note = details.Order.Note.String
	}
	return marshalAuditData(map[string]any{
		"order_id": details.Order.OrderID, "user_id": details.Order.UserID,
		"status": details.Order.Status, "note": note, "items": details.Items,
		"total_amount": details.TotalAmount,
	})
}

func orderWriteError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrOrderStateConflict
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return err
	}
	if pgErr.Code == "23503" || pgErr.Code == "23001" {
		switch pgErr.ConstraintName {
		case "food_orders_user_id_fkey":
			return ErrUserNotFound
		case "order_items_product_id_fkey":
			return ErrProductNotFound
		}
	}
	if pgErr.Code == "23505" && pgErr.ConstraintName == "uq_order_items_order_product" {
		return ErrOrderStateConflict
	}
	if pgErr.Code == "23514" {
		switch {
		case pgErr.Message == "Items of a paid/closed order cannot be changed",
			pgErr.Message == "Items can only be added to an unpaid order",
			pgErr.Message == "Product and price snapshot cannot be changed; recreate an unpaid line",
			strings.HasPrefix(pgErr.Message, "Invalid food order status transition:"):
			return ErrOrderStateConflict
		case pgErr.Message == "Order item must use current price of an active product":
			return ErrOrderProductInactive
		}
	}
	return err
}

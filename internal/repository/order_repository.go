package repository

import (
	"context"
	"database/sql"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/money"

	"github.com/jackc/pgx/v5"
)

const (
	orderColumns       = `order_id, user_id, session_id, status, note, created_at, updated_at, paid_at, completed_at`
	joinedOrderColumns = `o.order_id, o.user_id, o.session_id, o.status, o.note,
		o.created_at, o.updated_at, o.paid_at, o.completed_at,
		i.order_item_id, i.product_id, i.quantity, i.unit_price, i.created_at, i.updated_at`
	ordersInsert = `INSERT INTO food_orders (user_id, note, status)
		VALUES ($1, $2, 'new') RETURNING ` + orderColumns
	ordersSelectForUpdate = `SELECT ` + orderColumns + ` FROM food_orders WHERE order_id = $1 FOR UPDATE`
	ordersSelectDetails   = `SELECT ` + joinedOrderColumns + `
		FROM food_orders o LEFT JOIN order_items i ON i.order_id = o.order_id
		WHERE o.order_id = $1 ORDER BY i.order_item_id`
	ordersListDetails = `WITH selected_orders AS (
		SELECT ` + orderColumns + ` FROM food_orders
		WHERE ($1::bigint = 0 OR user_id = $1)
		ORDER BY created_at DESC, order_id DESC LIMIT $2 OFFSET $3
	)
		SELECT ` + joinedOrderColumns + `
		FROM selected_orders o LEFT JOIN order_items i ON i.order_id = o.order_id
		ORDER BY o.created_at DESC, o.order_id DESC, i.order_item_id`
	ordersUpdateNote = `UPDATE food_orders SET note = $1 WHERE order_id = $2 RETURNING ` + orderColumns
	ordersMarkPaid   = `UPDATE food_orders SET status = 'paid'
		WHERE order_id = $1 AND status IN ('new', 'awaiting_payment') RETURNING ` + orderColumns
	ordersCancel = `UPDATE food_orders SET status = 'cancelled'
		WHERE order_id = $1 AND status IN ('new', 'awaiting_payment')`
	ordersHasSuccessfulPayment = `SELECT EXISTS (
		SELECT 1 FROM payments WHERE order_id = $1 AND status IN ('succeeded', 'refunded')
	)`
	orderItemsInsert = `INSERT INTO order_items (order_id, product_id, quantity, unit_price)
		VALUES ($1, $2, $3, $4)
		RETURNING order_item_id, order_id, product_id, quantity, unit_price, created_at, updated_at`
	orderItemsUpdateQuantity = `UPDATE order_items SET quantity = $3 WHERE order_id = $1 AND product_id = $2`
	orderItemsDelete         = `DELETE FROM order_items WHERE order_id = $1 AND product_id = $2`
	orderItemsForUpdate      = `SELECT order_item_id, order_id, product_id, quantity, unit_price, created_at, updated_at
		FROM order_items WHERE order_id = $1 ORDER BY product_id FOR UPDATE`
)

func (r *pgMoneyRepository) GetProductsForShare(ctx context.Context, db database.DB, ids []int64) (map[int64]model.Product, error) {
	return lockOrderProducts(ctx, db, ids, " FOR SHARE")
}

func (r *pgMoneyRepository) GetProductsForUpdate(ctx context.Context, db database.DB, ids []int64) (map[int64]model.Product, error) {
	return lockOrderProducts(ctx, db, ids, " FOR UPDATE")
}

func lockOrderProducts(ctx context.Context, db database.DB, ids []int64, lock string) (map[int64]model.Product, error) {
	// Lock in product-ID order regardless of the request's item order.
	rows, err := db.Query(ctx, `SELECT `+productColumns+` FROM products
		WHERE product_id = ANY($1::bigint[]) ORDER BY product_id`+lock, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	products := make(map[int64]model.Product, len(ids))
	for rows.Next() {
		var product model.Product
		if err := scanProduct(rows, &product); err != nil {
			return nil, err
		}
		products[product.ProductID] = product
	}
	return products, rows.Err()
}

func (r *pgMoneyRepository) CreateOrder(ctx context.Context, db database.DB, order *model.FoodOrder) (int64, error) {
	if err := scanOrder(db.QueryRow(ctx, ordersInsert, order.UserID, order.Note), order); err != nil {
		return 0, err
	}
	return order.OrderID, nil
}

func (r *pgMoneyRepository) GetOrderOwnerID(ctx context.Context, db database.DB, id int64) (int64, error) {
	var userID int64
	err := db.QueryRow(ctx, `SELECT user_id FROM food_orders WHERE order_id = $1`, id).Scan(&userID)
	return userID, err
}

func (r *pgMoneyRepository) GetOrderByIDForUpdate(ctx context.Context, db database.DB, id int64) (*model.FoodOrder, error) {
	order := &model.FoodOrder{}
	if err := scanOrder(db.QueryRow(ctx, ordersSelectForUpdate, id), order); err != nil {
		return nil, err
	}
	return order, nil
}

// Call after locking the order's products to preserve the same lock order as
// product deletion and its order_items foreign-key checks.
func (r *pgMoneyRepository) GetOrderItemsForUpdate(ctx context.Context, db database.DB, id int64) ([]model.OrderItem, error) {
	rows, err := db.Query(ctx, orderItemsForUpdate, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]model.OrderItem, 0)
	for rows.Next() {
		var item model.OrderItem
		if err := rows.Scan(&item.OrderItemID, &item.OrderID, &item.ProductID, &item.Quantity,
			&item.UnitPrice, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// The existing status trigger performs all stock deductions. This statement
// never updates products directly and cannot pay a closed order a second time.
func (r *pgMoneyRepository) MarkOrderPaid(ctx context.Context, db database.DB, order *model.FoodOrder) error {
	return scanOrder(db.QueryRow(ctx, ordersMarkPaid, order.OrderID), order)
}

func scanOrder(row pgx.Row, order *model.FoodOrder) error {
	return row.Scan(&order.OrderID, &order.UserID, &order.SessionID, &order.Status,
		&order.Note, &order.CreatedAt, &order.UpdatedAt, &order.PaidAt, &order.CompletedAt)
}

func (r *pgMoneyRepository) GetOrderDetails(ctx context.Context, db database.DB, id int64) (*model.OrderDetails, error) {
	rows, err := db.Query(ctx, ordersSelectDetails, id)
	if err != nil {
		return nil, err
	}
	orders, err := readOrderDetails(rows)
	if err != nil {
		return nil, err
	}
	if len(orders) == 0 {
		return nil, pgx.ErrNoRows
	}
	return &orders[0], nil
}

// Pagination selects order headers before joining their items, so a page never
// truncates a multi-item order. One SQL snapshot supplies headers and all items.
func (r *pgMoneyRepository) ListOrderDetails(ctx context.Context, db database.DB, userID int64, limit, offset int) ([]model.OrderDetails, error) {
	rows, err := db.Query(ctx, ordersListDetails, userID, limit, offset)
	if err != nil {
		return nil, err
	}
	return readOrderDetails(rows)
}

func readOrderDetails(rows pgx.Rows) ([]model.OrderDetails, error) {
	defer rows.Close()
	orders := make([]model.OrderDetails, 0)
	indices := make(map[int64]int)
	for rows.Next() {
		var order model.FoodOrder
		var itemID, productID, quantity sql.NullInt64
		var unitPrice sql.NullFloat64
		var createdAt, updatedAt sql.NullTime
		if err := rows.Scan(&order.OrderID, &order.UserID, &order.SessionID,
			&order.Status, &order.Note, &order.CreatedAt, &order.UpdatedAt,
			&order.PaidAt, &order.CompletedAt, &itemID, &productID, &quantity,
			&unitPrice, &createdAt, &updatedAt); err != nil {
			return nil, err
		}
		index, exists := indices[order.OrderID]
		if !exists {
			index = len(orders)
			indices[order.OrderID] = index
			orders = append(orders, model.OrderDetails{Order: order, Items: make([]model.OrderItem, 0)})
		}
		if itemID.Valid {
			orders[index].Items = append(orders[index].Items, model.OrderItem{
				OrderItemID: itemID.Int64,
				OrderID:     order.OrderID,
				ProductID:   productID.Int64,
				Quantity:    int(quantity.Int64),
				UnitPrice:   unitPrice.Float64,
				CreatedAt:   createdAt.Time,
				UpdatedAt:   updatedAt,
			})
		}
	}
	return orders, rows.Err()
}

func (r *pgMoneyRepository) UpdateOrderNote(ctx context.Context, db database.DB, order *model.FoodOrder) error {
	return scanOrder(db.QueryRow(ctx, ordersUpdateNote, order.Note, order.OrderID), order)
}

func (r *pgMoneyRepository) CancelOrder(ctx context.Context, db database.DB, id int64) error {
	result, err := db.Exec(ctx, ordersCancel, id)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return nil
}

func (r *pgMoneyRepository) OrderHasSuccessfulPayment(ctx context.Context, db database.DB, id int64) (bool, error) {
	var exists bool
	err := db.QueryRow(ctx, ordersHasSuccessfulPayment, id).Scan(&exists)
	return exists, err
}

func (r *pgMoneyRepository) CreateOrderItem(ctx context.Context, db database.DB, item *model.OrderItem) (int64, error) {
	err := db.QueryRow(ctx, orderItemsInsert,
		item.OrderID, item.ProductID, item.Quantity, money.Format(item.UnitPrice)).Scan(
		&item.OrderItemID, &item.OrderID, &item.ProductID, &item.Quantity,
		&item.UnitPrice, &item.CreatedAt, &item.UpdatedAt,
	)
	if err != nil {
		return 0, err
	}
	return item.OrderItemID, nil
}

func (r *pgMoneyRepository) UpdateOrderItemQuantity(ctx context.Context, db database.DB, orderID, productID int64, quantity int) error {
	result, err := db.Exec(ctx, orderItemsUpdateQuantity, orderID, productID, quantity)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return nil
}

func (r *pgMoneyRepository) DeleteOrderItem(ctx context.Context, db database.DB, orderID, productID int64) error {
	result, err := db.Exec(ctx, orderItemsDelete, orderID, productID)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return nil
}

package repository

import (
	"context"
	"errors"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/money"

	"github.com/jackc/pgx/v5"
)

// MoneyRepository abstracts payments, balance transactions, products and orders.
type MoneyRepository interface {
	CreatePayment(ctx context.Context, db database.DB, p *model.Payment) (int64, error)
	CreatePaymentOnce(ctx context.Context, db database.DB, p *model.Payment) (bool, error)
	GetPaymentByReference(ctx context.Context, db database.DB, reference string) (*model.Payment, error)
	GetBalanceTransactionByPayment(ctx context.Context, db database.DB, paymentID int64, transactionType string) (*model.BalanceTransaction, error)
	ListBalanceTransactionsByUser(ctx context.Context, db database.DB, userID int64, limit, offset int) ([]model.BalanceTransaction, error)
	CreateBalanceTransaction(ctx context.Context, db database.DB, t *model.BalanceTransaction) (int64, error)
	GetProductByID(ctx context.Context, db database.DB, id int64) (*model.Product, error)
	GetProductByIDForUpdate(ctx context.Context, db database.DB, id int64) (*model.Product, error)
	ListProducts(ctx context.Context, db database.DB, limit, offset int) ([]model.Product, error)
	CreateProduct(ctx context.Context, db database.DB, p *model.Product) (int64, error)
	UpdateProduct(ctx context.Context, db database.DB, p *model.Product) error
	DeleteProduct(ctx context.Context, db database.DB, id int64) error
	RestockProduct(ctx context.Context, db database.DB, id int64, quantity int) (*model.Product, error)
	UpdateStock(ctx context.Context, db database.DB, id int64, qty int) error
	GetProductByIDForShare(ctx context.Context, db database.DB, id int64) (*model.Product, error)
	CreateOrder(ctx context.Context, db database.DB, order *model.FoodOrder) (int64, error)
	GetOrderByIDForUpdate(ctx context.Context, db database.DB, id int64) (*model.FoodOrder, error)
	GetOrderItemsForUpdate(ctx context.Context, db database.DB, id int64) ([]model.OrderItem, error)
	MarkOrderPaid(ctx context.Context, db database.DB, order *model.FoodOrder) error
	GetOrderDetails(ctx context.Context, db database.DB, id int64) (*model.OrderDetails, error)
	ListOrderDetails(ctx context.Context, db database.DB, userID int64, limit, offset int) ([]model.OrderDetails, error)
	UpdateOrderNote(ctx context.Context, db database.DB, order *model.FoodOrder) error
	CancelOrder(ctx context.Context, db database.DB, id int64) error
	OrderHasSuccessfulPayment(ctx context.Context, db database.DB, id int64) (bool, error)
	CreateOrderItem(ctx context.Context, db database.DB, item *model.OrderItem) (int64, error)
	UpdateOrderItemQuantity(ctx context.Context, db database.DB, orderID, productID int64, quantity int) error
	DeleteOrderItem(ctx context.Context, db database.DB, orderID, productID int64) error
}

const (
	paymentsInsert = `
		INSERT INTO payments (user_id, session_id, order_id, amount, purpose, method, status, external_reference, paid_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING payment_id, user_id, session_id, order_id, amount, purpose, method, status, external_reference, created_at, updated_at, paid_at`

	paymentsSelectByID = `SELECT payment_id, user_id, session_id, order_id, amount, purpose, method, status, external_reference, created_at, updated_at, paid_at
		FROM payments WHERE payment_id = $1`

	paymentsInsertOnce = `
		INSERT INTO payments (user_id, session_id, order_id, amount, purpose, method, status, external_reference, paid_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (external_reference) DO NOTHING
		RETURNING payment_id, user_id, session_id, order_id, amount, purpose, method, status, external_reference, created_at, updated_at, paid_at`

	paymentsSelectByReference = `SELECT payment_id, user_id, session_id, order_id, amount, purpose, method, status, external_reference, created_at, updated_at, paid_at
		FROM payments WHERE external_reference = $1`

	balanceTransactionsSelectByPayment = `SELECT transaction_id, user_id, payment_id, transaction_type, amount, balance_after, created_at
		FROM balance_transactions WHERE payment_id = $1 AND transaction_type = $2`

	balanceTransactionsSelectByUser = `SELECT transaction_id, user_id, payment_id, transaction_type, amount, balance_after, created_at
		FROM balance_transactions
		WHERE user_id = $1
		ORDER BY created_at DESC, transaction_id DESC
		LIMIT $2 OFFSET $3`

	balanceTransactionsInsert = `
		INSERT INTO balance_transactions (user_id, payment_id, transaction_type, amount, balance_after)
		VALUES ($1, $2, $3, $4, $5) RETURNING transaction_id, user_id, payment_id, transaction_type, amount, balance_after, created_at`

	productsSelectByID = `SELECT product_id, sku, name, category, description, price, stock_quantity, is_active, created_at, updated_at
		FROM products WHERE product_id = $1`

	productsInsert = `
		INSERT INTO products (sku, name, category, description, price, stock_quantity, is_active)
		VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING product_id, sku, name, category, description, price, stock_quantity, is_active, created_at, updated_at`

	productsList = `SELECT product_id, sku, name, category, description, price, stock_quantity, is_active, created_at, updated_at
		FROM products ORDER BY product_id LIMIT $1 OFFSET $2`

	// Stock is deliberately absent from profile updates, so editing a name or
	// price cannot overwrite an increment made by a concurrent restock.
	productsUpdate = `UPDATE products
		SET sku = $1, name = $2, category = $3, description = $4, price = $5, is_active = $6
		WHERE product_id = $7
		RETURNING product_id, sku, name, category, description, price, stock_quantity, is_active, created_at, updated_at`

	productsRestock = `UPDATE products
		SET stock_quantity = stock_quantity + $1
		WHERE product_id = $2 AND stock_quantity <= 2147483647 - $1
		RETURNING product_id, sku, name, category, description, price, stock_quantity, is_active, created_at, updated_at`

	productsUpdateStock = `UPDATE products SET stock_quantity = stock_quantity - $1 WHERE product_id = $2`
)

type pgMoneyRepository struct{}

func NewMoneyRepository() MoneyRepository {
	return &pgMoneyRepository{}
}

func (r *pgMoneyRepository) CreatePayment(ctx context.Context, db database.DB, p *model.Payment) (int64, error) {
	var id int64
	err := db.QueryRow(ctx, paymentsInsert,
		p.UserID, p.SessionID, p.OrderID, money.Format(p.Amount), p.Purpose, p.Method, p.Status, p.ExternalReference, p.PaidAt).Scan(
		&id, &p.UserID, &p.SessionID, &p.OrderID, &p.Amount, &p.Purpose, &p.Method, &p.Status,
		&p.ExternalReference, &p.CreatedAt, &p.UpdatedAt, &p.PaidAt,
	)
	return id, err
}

// CreatePaymentOnce reserves the unique reference atomically, including when
// requests arrive concurrently. A duplicate does not abort the transaction.
func (r *pgMoneyRepository) CreatePaymentOnce(ctx context.Context, db database.DB, p *model.Payment) (bool, error) {
	err := scanPayment(db.QueryRow(ctx, paymentsInsertOnce,
		p.UserID, p.SessionID, p.OrderID, money.Format(p.Amount), p.Purpose,
		p.Method, p.Status, p.ExternalReference, p.PaidAt), p)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (r *pgMoneyRepository) GetPaymentByReference(ctx context.Context, db database.DB, reference string) (*model.Payment, error) {
	payment := &model.Payment{}
	if err := scanPayment(db.QueryRow(ctx, paymentsSelectByReference, reference), payment); err != nil {
		return nil, err
	}
	return payment, nil
}

func scanPayment(row pgx.Row, p *model.Payment) error {
	return row.Scan(&p.PaymentID, &p.UserID, &p.SessionID, &p.OrderID,
		&p.Amount, &p.Purpose, &p.Method, &p.Status, &p.ExternalReference,
		&p.CreatedAt, &p.UpdatedAt, &p.PaidAt)
}

func (r *pgMoneyRepository) GetBalanceTransactionByPayment(ctx context.Context, db database.DB, paymentID int64, transactionType string) (*model.BalanceTransaction, error) {
	entry := &model.BalanceTransaction{}
	err := db.QueryRow(ctx, balanceTransactionsSelectByPayment, paymentID, transactionType).Scan(
		&entry.TransactionID, &entry.UserID, &entry.PaymentID, &entry.TransactionType,
		&entry.Amount, &entry.BalanceAfter, &entry.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	return entry, nil
}

func (r *pgMoneyRepository) ListBalanceTransactionsByUser(ctx context.Context, db database.DB, userID int64, limit, offset int) ([]model.BalanceTransaction, error) {
	rows, err := db.Query(ctx, balanceTransactionsSelectByUser, userID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	entries := make([]model.BalanceTransaction, 0)
	for rows.Next() {
		var entry model.BalanceTransaction
		if err := rows.Scan(&entry.TransactionID, &entry.UserID, &entry.PaymentID,
			&entry.TransactionType, &entry.Amount, &entry.BalanceAfter, &entry.CreatedAt); err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}

func (r *pgMoneyRepository) CreateBalanceTransaction(ctx context.Context, db database.DB, t *model.BalanceTransaction) (int64, error) {
	var id int64
	err := db.QueryRow(ctx, balanceTransactionsInsert,
		t.UserID, t.PaymentID, t.TransactionType, money.Format(t.Amount), "0.00").Scan(
		&id, &t.UserID, &t.PaymentID, &t.TransactionType, &t.Amount, &t.BalanceAfter, &t.CreatedAt,
	)
	return id, err
}

func (r *pgMoneyRepository) GetProductByID(ctx context.Context, db database.DB, id int64) (*model.Product, error) {
	p := &model.Product{}
	err := db.QueryRow(ctx, productsSelectByID, id).Scan(
		&p.ProductID, &p.SKU, &p.Name, &p.Category, &p.Description, &p.Price, &p.StockQuantity,
		&p.IsActive, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return p, nil
}

func (r *pgMoneyRepository) CreateProduct(ctx context.Context, db database.DB, p *model.Product) (int64, error) {
	var id int64
	err := db.QueryRow(ctx, productsInsert,
		p.SKU, p.Name, p.Category, p.Description, money.Format(p.Price), p.StockQuantity, p.IsActive).Scan(
		&id, &p.SKU, &p.Name, &p.Category, &p.Description, &p.Price, &p.StockQuantity,
		&p.IsActive, &p.CreatedAt, &p.UpdatedAt,
	)
	return id, err
}

func (r *pgMoneyRepository) GetProductByIDForUpdate(ctx context.Context, db database.DB, id int64) (*model.Product, error) {
	product := &model.Product{}
	if err := scanProduct(db.QueryRow(ctx, productsSelectByID+" FOR UPDATE", id), product); err != nil {
		return nil, err
	}
	return product, nil
}

func (r *pgMoneyRepository) ListProducts(ctx context.Context, db database.DB, limit, offset int) ([]model.Product, error) {
	rows, err := db.Query(ctx, productsList, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	products := make([]model.Product, 0)
	for rows.Next() {
		var product model.Product
		if err := scanProduct(rows, &product); err != nil {
			return nil, err
		}
		products = append(products, product)
	}
	return products, rows.Err()
}

func (r *pgMoneyRepository) UpdateProduct(ctx context.Context, db database.DB, p *model.Product) error {
	return scanProduct(db.QueryRow(ctx, productsUpdate,
		p.SKU, p.Name, p.Category, p.Description, money.Format(p.Price), p.IsActive, p.ProductID), p)
}

func (r *pgMoneyRepository) DeleteProduct(ctx context.Context, db database.DB, id int64) error {
	result, err := db.Exec(ctx, "DELETE FROM products WHERE product_id = $1", id)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return nil
}

// One conditional UPDATE serializes concurrent increments and prevents INTEGER
// overflow. pgx.ErrNoRows means that the ID is missing or the stock limit is hit.
func (r *pgMoneyRepository) RestockProduct(ctx context.Context, db database.DB, id int64, quantity int) (*model.Product, error) {
	product := &model.Product{}
	if err := scanProduct(db.QueryRow(ctx, productsRestock, quantity, id), product); err != nil {
		return nil, err
	}
	return product, nil
}

func scanProduct(row pgx.Row, p *model.Product) error {
	return row.Scan(&p.ProductID, &p.SKU, &p.Name, &p.Category, &p.Description,
		&p.Price, &p.StockQuantity, &p.IsActive, &p.CreatedAt, &p.UpdatedAt)
}

func (r *pgMoneyRepository) UpdateStock(ctx context.Context, db database.DB, id int64, qty int) error {
	_, err := db.Exec(ctx, productsUpdateStock, qty, id)
	return err
}

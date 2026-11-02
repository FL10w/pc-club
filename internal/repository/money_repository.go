package repository

import (
	"context"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/money"
)

// MoneyRepository abstracts payments/balance_transactions/products access.
type MoneyRepository interface {
	CreatePayment(ctx context.Context, db database.DB, p *model.Payment) (int64, error)
	CreateBalanceTransaction(ctx context.Context, db database.DB, t *model.BalanceTransaction) (int64, error)
	GetProductByID(ctx context.Context, db database.DB, id int64) (*model.Product, error)
	CreateProduct(ctx context.Context, db database.DB, p *model.Product) (int64, error)
	UpdateStock(ctx context.Context, db database.DB, id int64, qty int) error
}

const (
	paymentsInsert = `
		INSERT INTO payments (user_id, session_id, order_id, amount, purpose, method, status, external_reference, paid_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING payment_id, user_id, session_id, order_id, amount, purpose, method, status, external_reference, created_at, updated_at, paid_at`

	paymentsSelectByID = `SELECT payment_id, user_id, session_id, order_id, amount, purpose, method, status, external_reference, created_at, updated_at, paid_at
		FROM payments WHERE payment_id = $1`

	balanceTransactionsInsert = `
		INSERT INTO balance_transactions (user_id, payment_id, transaction_type, amount, balance_after)
		VALUES ($1, $2, $3, $4, $5) RETURNING transaction_id, user_id, payment_id, transaction_type, amount, balance_after, created_at`

	productsSelectByID = `SELECT product_id, sku, name, category, description, price, stock_quantity, is_active, created_at, updated_at
		FROM products WHERE product_id = $1`

	productsInsert = `
		INSERT INTO products (sku, name, category, description, price, stock_quantity, is_active)
		VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING product_id, sku, name, category, description, price, stock_quantity, is_active, created_at, updated_at`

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

func (r *pgMoneyRepository) UpdateStock(ctx context.Context, db database.DB, id int64, qty int) error {
	_, err := db.Exec(ctx, productsUpdateStock, qty, id)
	return err
}

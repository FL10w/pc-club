package repository

import (
	"context"
	"errors"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/money"

	"github.com/jackc/pgx/v5"
)

// MoneyRepository abstracts payments/balance_transactions/products access.
type MoneyRepository interface {
	CreatePayment(ctx context.Context, db database.DB, p *model.Payment) (int64, error)
	CreatePaymentOnce(ctx context.Context, db database.DB, p *model.Payment) (bool, error)
	GetPaymentByReference(ctx context.Context, db database.DB, reference string) (*model.Payment, error)
	GetBalanceTransactionByPayment(ctx context.Context, db database.DB, paymentID int64, transactionType string) (*model.BalanceTransaction, error)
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

	paymentsInsertOnce = `
		INSERT INTO payments (user_id, session_id, order_id, amount, purpose, method, status, external_reference, paid_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (external_reference) DO NOTHING
		RETURNING payment_id, user_id, session_id, order_id, amount, purpose, method, status, external_reference, created_at, updated_at, paid_at`

	paymentsSelectByReference = `SELECT payment_id, user_id, session_id, order_id, amount, purpose, method, status, external_reference, created_at, updated_at, paid_at
		FROM payments WHERE external_reference = $1`

	balanceTransactionsSelectByPayment = `SELECT transaction_id, user_id, payment_id, transaction_type, amount, balance_after, created_at
		FROM balance_transactions WHERE payment_id = $1 AND transaction_type = $2`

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

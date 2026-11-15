package service

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrInvalidProductID     = errors.New("ID товара должен быть положительным числом")
	ErrInvalidProductData   = errors.New("некорректные данные товара: проверьте поля и неотрицательную цену с точностью до копеек")
	ErrProductNotFound      = errors.New("товар не найден")
	ErrProductSKUTaken      = errors.New("SKU уже используется")
	ErrProductHasRelations  = errors.New("товар связан с заказом; вместо удаления можно установить is_active=false")
	ErrInvalidStockQuantity = errors.New("некорректное количество: остаток неотрицательный, пополнение строго положительное, максимум 2147483647")
	ErrProductStockLimit    = errors.New("остаток товара превысит 2147483647")
)

const maxProductStock = 2147483647

type CreateProductInput struct {
	SKU           string  `json:"sku"`
	Name          string  `json:"name"`
	Category      string  `json:"category"`
	Description   *string `json:"description"`
	Price         float64 `json:"price"`
	StockQuantity int     `json:"stock_quantity"`
	IsActive      *bool   `json:"is_active"`
}

// Stock changes have their own operation and cannot be overwritten by PATCH.
type UpdateProductInput struct {
	SKU         *string  `json:"sku"`
	Name        *string  `json:"name"`
	Category    *string  `json:"category"`
	Description *string  `json:"description"`
	Price       *float64 `json:"price"`
	IsActive    *bool    `json:"is_active"`
}

type ProductUseCase interface {
	CreateProduct(ctx context.Context, db database.DB, input CreateProductInput) (*model.Product, error)
	ListProducts(ctx context.Context, db database.DB, limit, offset int) ([]model.Product, error)
	GetProduct(ctx context.Context, db database.DB, id int64) (*model.Product, error)
	UpdateProduct(ctx context.Context, db database.DB, id int64, input UpdateProductInput) (*model.Product, error)
	DeleteProduct(ctx context.Context, db database.DB, id int64) error
	RestockProduct(ctx context.Context, db database.DB, id int64, quantity int) (*model.Product, error)
}

type productService struct{ moneyRepo repository.MoneyRepository }

func NewProductUseCase(moneyRepo repository.MoneyRepository) ProductUseCase {
	return &productService{moneyRepo: moneyRepo}
}

func (s *productService) CreateProduct(ctx context.Context, db database.DB, input CreateProductInput) (*model.Product, error) {
	product := &model.Product{
		SKU: strings.TrimSpace(input.SKU), Name: strings.TrimSpace(input.Name),
		Category: strings.TrimSpace(input.Category), Price: input.Price,
		StockQuantity: input.StockQuantity, IsActive: true,
	}
	if input.Description != nil {
		product.Description = sql.NullString{String: *input.Description, Valid: true}
	}
	if input.IsActive != nil {
		product.IsActive = *input.IsActive
	}
	if err := validateProduct(product); err != nil {
		return nil, err
	}
	id, err := s.moneyRepo.CreateProduct(ctx, db, product)
	if err != nil {
		return nil, productError(err)
	}
	product.ProductID = id
	return product, nil
}

func (s *productService) ListProducts(ctx context.Context, db database.DB, limit, offset int) ([]model.Product, error) {
	if limit < 1 || limit > 100 || offset < 0 {
		return nil, ErrInvalidPagination
	}
	return s.moneyRepo.ListProducts(ctx, db, limit, offset)
}

func (s *productService) GetProduct(ctx context.Context, db database.DB, id int64) (*model.Product, error) {
	if id <= 0 {
		return nil, ErrInvalidProductID
	}
	product, err := s.moneyRepo.GetProductByID(ctx, db, id)
	return product, productError(err)
}

func (s *productService) UpdateProduct(ctx context.Context, db database.DB, id int64, input UpdateProductInput) (*model.Product, error) {
	if id <= 0 {
		return nil, ErrInvalidProductID
	}
	if input.SKU == nil && input.Name == nil && input.Category == nil && input.Description == nil && input.Price == nil && input.IsActive == nil {
		return nil, ErrInvalidProductData
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	product, err := s.moneyRepo.GetProductByIDForUpdate(ctx, tx, id)
	if err != nil {
		return nil, productError(err)
	}
	if input.SKU != nil {
		product.SKU = strings.TrimSpace(*input.SKU)
	}
	if input.Name != nil {
		product.Name = strings.TrimSpace(*input.Name)
	}
	if input.Category != nil {
		product.Category = strings.TrimSpace(*input.Category)
	}
	if input.Description != nil {
		product.Description = sql.NullString{String: *input.Description, Valid: true}
	}
	if input.Price != nil {
		product.Price = *input.Price
	}
	if input.IsActive != nil {
		product.IsActive = *input.IsActive
	}
	if err := validateProduct(product); err != nil {
		return nil, err
	}
	if err := s.moneyRepo.UpdateProduct(ctx, tx, product); err != nil {
		return nil, productError(err)
	}
	// Existing PostgreSQL triggers update timestamps and write product audit
	// records in this same transaction; no duplicate Go-side audit is needed.
	if err := tx.Commit(ctx); err != nil {
		return nil, productError(err)
	}
	return product, nil
}

func (s *productService) DeleteProduct(ctx context.Context, db database.DB, id int64) error {
	if id <= 0 {
		return ErrInvalidProductID
	}
	return productError(s.moneyRepo.DeleteProduct(ctx, db, id))
}

func (s *productService) RestockProduct(ctx context.Context, db database.DB, id int64, quantity int) (*model.Product, error) {
	if id <= 0 {
		return nil, ErrInvalidProductID
	}
	if quantity <= 0 || quantity > maxProductStock {
		return nil, ErrInvalidStockQuantity
	}
	product, err := s.moneyRepo.RestockProduct(ctx, db, id, quantity)
	if errors.Is(err, pgx.ErrNoRows) {
		// The conditional UPDATE can match no row when the product is absent
		// or when the increment would overflow INTEGER. This read changes nothing.
		if _, lookupErr := s.moneyRepo.GetProductByID(ctx, db, id); lookupErr != nil {
			return nil, productError(lookupErr)
		}
		return nil, ErrProductStockLimit
	}
	return product, productError(err)
}

func validateProduct(product *model.Product) error {
	if !validProductText(product.SKU, 50) || !validProductText(product.Name, 120) ||
		!validProductText(product.Category, 60) || !validProductPrice(product.Price) {
		return ErrInvalidProductData
	}
	if product.Description.Valid && (!utf8.ValidString(product.Description.String) || strings.ContainsRune(product.Description.String, '\x00')) {
		return ErrInvalidProductData
	}
	if product.StockQuantity < 0 || product.StockQuantity > maxProductStock {
		return ErrInvalidStockQuantity
	}
	return nil
}

func validProductText(value string, maximum int) bool {
	return value != "" && utf8.ValidString(value) && utf8.RuneCountInString(value) <= maximum && !strings.ContainsRune(value, '\x00')
}

func validProductPrice(value float64) bool {
	if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 || value > 9999999999.99 {
		return false
	}
	// Render the model's decimal value without adding floating-point arithmetic.
	// Reject fractional kopecks rather than silently rounding them on INSERT.
	_, fraction, _ := strings.Cut(strconv.FormatFloat(value, 'f', -1, 64), ".")
	return len(fraction) <= 2
}

func productError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrProductNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch {
		case pgErr.Code == "23505" && pgErr.ConstraintName == "products_sku_key":
			return ErrProductSKUTaken
		case (pgErr.Code == "23503" || pgErr.Code == "23001") && pgErr.ConstraintName == "order_items_product_id_fkey":
			return ErrProductHasRelations
		}
	}
	return err
}

package service

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type productUnitTx struct {
	pgx.Tx
	commits, rollbacks int
	commitErr          error
}

func (tx *productUnitTx) Commit(context.Context) error {
	tx.commits++
	return tx.commitErr
}

func (tx *productUnitTx) Rollback(context.Context) error {
	tx.rollbacks++
	return nil
}

type productUnitDB struct {
	database.DB
	tx     *productUnitTx
	begins int
}

func (db *productUnitDB) Begin(context.Context) (pgx.Tx, error) {
	db.begins++
	return db.tx, nil
}

// The embedded interface makes any unplanned operation fail, including the old
// stock-decrement helper. SQL-trigger and concurrency behavior has real PG tests.
type productUnitRepo struct {
	repository.MoneyRepository
	create  func(database.DB, *model.Product) (int64, error)
	get     func(database.DB, int64) (*model.Product, error)
	lock    func(database.DB, int64) (*model.Product, error)
	list    func(database.DB, int, int) ([]model.Product, error)
	update  func(database.DB, *model.Product) error
	delete  func(database.DB, int64) error
	restock func(database.DB, int64, int) (*model.Product, error)
}

func (r *productUnitRepo) CreateProduct(_ context.Context, db database.DB, p *model.Product) (int64, error) {
	return r.create(db, p)
}

func (r *productUnitRepo) GetProductByID(_ context.Context, db database.DB, id int64) (*model.Product, error) {
	return r.get(db, id)
}

func (r *productUnitRepo) GetProductByIDForUpdate(_ context.Context, db database.DB, id int64) (*model.Product, error) {
	return r.lock(db, id)
}

func (r *productUnitRepo) ListProducts(_ context.Context, db database.DB, limit, offset int) ([]model.Product, error) {
	return r.list(db, limit, offset)
}

func (r *productUnitRepo) UpdateProduct(_ context.Context, db database.DB, p *model.Product) error {
	return r.update(db, p)
}

func (r *productUnitRepo) DeleteProduct(_ context.Context, db database.DB, id int64) error {
	return r.delete(db, id)
}

func (r *productUnitRepo) RestockProduct(_ context.Context, db database.DB, id int64, quantity int) (*model.Product, error) {
	return r.restock(db, id, quantity)
}

func productString(value string) *string  { return &value }
func productPrice(value float64) *float64 { return &value }
func productActive(value bool) *bool      { return &value }

func validProductInput() CreateProductInput {
	return CreateProductInput{SKU: "DRINK-01", Name: "Water", Category: "Drinks", Price: 25.29, StockQuantity: 7}
}

func TestProductCreateValidatesAndNormalizesWithoutLosingZeroPriceOrFalse(t *testing.T) {
	for _, explicitlyInactive := range []bool{false, true} {
		input := validProductInput()
		input.SKU, input.Name, input.Category = " DRINK-01 ", " Water ", " Drinks "
		input.Price = 0
		if explicitlyInactive {
			input.IsActive = productActive(false)
		}
		wantActive := !explicitlyInactive
		called := false
		repo := &productUnitRepo{create: func(_ database.DB, p *model.Product) (int64, error) {
			called = true
			if p.SKU != "DRINK-01" || p.Name != "Water" || p.Category != "Drinks" || p.Price != 0 || p.StockQuantity != 7 || p.IsActive != wantActive {
				t.Fatalf("incorrect normalized product: %+v", p)
			}
			if p.Description.Valid {
				t.Fatal("omitted description should remain SQL NULL")
			}
			return 11, nil
		}}
		p, err := NewProductUseCase(repo).CreateProduct(context.Background(), nil, input)
		if err != nil || !called || p.ProductID != 11 {
			t.Fatalf("create result: product=%+v error=%v called=%v", p, err, called)
		}
	}
}

func TestProductCreateRejectsInvalidValuesBeforeRepository(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*CreateProductInput)
		want   error
	}{
		{"blank SKU", func(p *CreateProductInput) { p.SKU = "  " }, ErrInvalidProductData},
		{"long SKU", func(p *CreateProductInput) { p.SKU = strings.Repeat("я", 51) }, ErrInvalidProductData},
		{"blank name", func(p *CreateProductInput) { p.Name = "" }, ErrInvalidProductData},
		{"long name", func(p *CreateProductInput) { p.Name = strings.Repeat("a", 121) }, ErrInvalidProductData},
		{"blank category", func(p *CreateProductInput) { p.Category = " " }, ErrInvalidProductData},
		{"long category", func(p *CreateProductInput) { p.Category = strings.Repeat("a", 61) }, ErrInvalidProductData},
		{"negative price", func(p *CreateProductInput) { p.Price = -0.01 }, ErrInvalidProductData},
		{"NaN price", func(p *CreateProductInput) { p.Price = math.NaN() }, ErrInvalidProductData},
		{"infinite price", func(p *CreateProductInput) { p.Price = math.Inf(1) }, ErrInvalidProductData},
		{"price overflow", func(p *CreateProductInput) { p.Price = 10000000000 }, ErrInvalidProductData},
		{"extra fractional digits", func(p *CreateProductInput) { p.Price = 1.001 }, ErrInvalidProductData},
		{"negative initial stock", func(p *CreateProductInput) { p.StockQuantity = -1 }, ErrInvalidStockQuantity},
		{"NUL description", func(p *CreateProductInput) { p.Description = productString("a\x00b") }, ErrInvalidProductData},
		{"invalid UTF8 SKU", func(p *CreateProductInput) { p.SKU = string([]byte{0xff}) }, ErrInvalidProductData},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := validProductInput()
			tc.change(&input)
			_, err := NewProductUseCase(&productUnitRepo{}).CreateProduct(context.Background(), nil, input)
			if !errors.Is(err, tc.want) {
				t.Fatalf("want %v, got %v", tc.want, err)
			}
		})
	}
}

func TestProductPatchLocksRowPreservesStockAndAcceptsInactive(t *testing.T) {
	db := &productUnitDB{tx: &productUnitTx{}}
	created := time.Date(2026, time.November, 15, 11, 0, 0, 0, time.UTC)
	updated := created.Add(time.Minute)
	original := model.Product{ProductID: 7, SKU: "DRINK-01", Name: "Water", Category: "Drinks", Price: 25.29, StockQuantity: 17, IsActive: true, CreatedAt: created}
	wrote := false
	repo := &productUnitRepo{
		lock: func(gotDB database.DB, id int64) (*model.Product, error) {
			if gotDB != db.tx || id != 7 {
				t.Fatal("PATCH must read and lock its own product inside the transaction")
			}
			p := original
			return &p, nil
		},
		update: func(gotDB database.DB, p *model.Product) error {
			wrote = true
			if gotDB != db.tx || p.ProductID != 7 || p.SKU != original.SKU || p.Category != original.Category || p.Price != original.Price || p.StockQuantity != original.StockQuantity || p.IsActive || p.Name != "Still water" {
				t.Fatalf("PATCH overwrote an omitted field or used a different transaction: %+v", p)
			}
			p.UpdatedAt = sql.NullTime{Time: updated, Valid: true}
			return nil
		},
	}
	p, err := NewProductUseCase(repo).UpdateProduct(context.Background(), db, 7, UpdateProductInput{Name: productString(" Still water "), IsActive: productActive(false)})
	if err != nil || !wrote || db.tx.commits != 1 || !p.UpdatedAt.Valid || !p.UpdatedAt.Time.Equal(updated) {
		t.Fatalf("PATCH failed to commit refreshed data: product=%+v err=%v commits=%d", p, err, db.tx.commits)
	}
}

func TestProductPatchRollsBackStorageAndCommitErrors(t *testing.T) {
	for _, stage := range []string{"update", "commit"} {
		t.Run(stage, func(t *testing.T) {
			failure := errors.New("storage failure")
			db := &productUnitDB{tx: &productUnitTx{}}
			if stage == "commit" {
				db.tx.commitErr = failure
			}
			repo := &productUnitRepo{
				lock: func(database.DB, int64) (*model.Product, error) {
					return &model.Product{ProductID: 7, SKU: "SKU", Name: "Name", Category: "Food", Price: 10, StockQuantity: 4, IsActive: true}, nil
				},
				update: func(database.DB, *model.Product) error {
					if stage == "update" {
						return failure
					}
					return nil
				},
			}
			_, err := NewProductUseCase(repo).UpdateProduct(context.Background(), db, 7, UpdateProductInput{Price: productPrice(11)})
			if !errors.Is(err, failure) || db.tx.rollbacks == 0 || (stage == "update" && db.tx.commits != 0) {
				t.Fatalf("failed PATCH did not return/roll back error: %v commits=%d rollbacks=%d", err, db.tx.commits, db.tx.rollbacks)
			}
		})
	}
}

func TestProductPatchRejectsInvalidMergedDataWithoutWriting(t *testing.T) {
	for _, input := range []UpdateProductInput{
		{Price: productPrice(-0.01)},
		{Name: productString("  ")},
	} {
		db := &productUnitDB{tx: &productUnitTx{}}
		wrote := false
		repo := &productUnitRepo{
			lock: func(database.DB, int64) (*model.Product, error) {
				return &model.Product{ProductID: 7, SKU: "SKU", Name: "Name", Category: "Food", Price: 10, StockQuantity: 4, IsActive: true}, nil
			},
			update: func(database.DB, *model.Product) error { wrote = true; return nil },
		}
		_, err := NewProductUseCase(repo).UpdateProduct(context.Background(), db, 7, input)
		if !errors.Is(err, ErrInvalidProductData) || wrote || db.tx.commits != 0 || db.tx.rollbacks == 0 {
			t.Fatalf("invalid PATCH was not rejected and rolled back: err=%v wrote=%v", err, wrote)
		}
	}
	db := &productUnitDB{tx: &productUnitTx{}}
	if _, err := NewProductUseCase(&productUnitRepo{}).UpdateProduct(context.Background(), db, 7, UpdateProductInput{}); !errors.Is(err, ErrInvalidProductData) || db.begins != 0 {
		t.Fatalf("empty PATCH should be rejected before transaction: %v", err)
	}
}

func TestProductRestockDistinguishesFullStockFromMissingProduct(t *testing.T) {
	storageErr := errors.New("lookup unavailable")
	for _, tc := range []struct {
		name      string
		lookupErr error
		want      error
	}{
		{"stock limit", nil, ErrProductStockLimit},
		{"missing product", pgx.ErrNoRows, ErrProductNotFound},
		{"lookup failure", storageErr, storageErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &productUnitRepo{
				restock: func(_ database.DB, id int64, quantity int) (*model.Product, error) {
					if id != 7 || quantity != 3 {
						t.Fatalf("restock used wrong product or quantity: %d/%d", id, quantity)
					}
					return nil, pgx.ErrNoRows
				},
				get: func(_ database.DB, id int64) (*model.Product, error) {
					if id != 7 {
						t.Fatalf("restock fallback looked up a different product: %d", id)
					}
					return &model.Product{ProductID: 7, StockQuantity: maxProductStock}, tc.lookupErr
				},
			}
			if _, err := NewProductUseCase(repo).RestockProduct(context.Background(), nil, 7, 3); !errors.Is(err, tc.want) {
				t.Fatalf("restock failure: want %v, got %v", tc.want, err)
			}
		})
	}
}

func TestProductMethodsValidateIDsPaginationAndStock(t *testing.T) {
	svc := NewProductUseCase(&productUnitRepo{})
	ctx := context.Background()
	for _, id := range []int64{0, -1} {
		_, getErr := svc.GetProduct(ctx, nil, id)
		_, updateErr := svc.UpdateProduct(ctx, nil, id, UpdateProductInput{Name: productString("Name")})
		deleteErr := svc.DeleteProduct(ctx, nil, id)
		_, restockErr := svc.RestockProduct(ctx, nil, id, 1)
		for _, err := range []error{getErr, updateErr, deleteErr, restockErr} {
			if !errors.Is(err, ErrInvalidProductID) {
				t.Fatalf("invalid product ID: %v", err)
			}
		}
	}
	for _, page := range [][2]int{{0, 0}, {-1, 0}, {101, 0}, {50, -1}} {
		if _, err := svc.ListProducts(ctx, nil, page[0], page[1]); !errors.Is(err, ErrInvalidPagination) {
			t.Fatalf("invalid pagination: %v", err)
		}
	}
	for _, quantity := range []int{0, -1} {
		if _, err := svc.RestockProduct(ctx, nil, 7, quantity); !errors.Is(err, ErrInvalidStockQuantity) {
			t.Fatalf("invalid restock quantity: %v", err)
		}
	}
}

func TestProductMethodsMapKnownErrorsAndPreserveUnexpectedFailures(t *testing.T) {
	ctx := context.Background()
	unknown := errors.New("database unavailable")
	t.Run("SKU unique constraint", func(t *testing.T) {
		repo := &productUnitRepo{create: func(database.DB, *model.Product) (int64, error) {
			return 0, &pgconn.PgError{Code: "23505", ConstraintName: "products_sku_key"}
		}}
		if _, err := NewProductUseCase(repo).CreateProduct(ctx, nil, validProductInput()); !errors.Is(err, ErrProductSKUTaken) {
			t.Fatalf("duplicate SKU: %v", err)
		}
	})
	for _, code := range []string{"23503", "23001"} {
		t.Run("referenced product "+code, func(t *testing.T) {
			repo := &productUnitRepo{delete: func(database.DB, int64) error {
				return &pgconn.PgError{Code: code, ConstraintName: "order_items_product_id_fkey"}
			}}
			if err := NewProductUseCase(repo).DeleteProduct(ctx, nil, 7); !errors.Is(err, ErrProductHasRelations) {
				t.Fatalf("referenced product deletion: %v", err)
			}
		})
	}
	for _, tc := range []struct {
		name string
		err  error
		want error
	}{
		{"not found", pgx.ErrNoRows, ErrProductNotFound},
		{"storage error", unknown, unknown},
		{"unrecognized constraint", &pgconn.PgError{Code: "23514", Message: "unexpected check failure"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := tc.want
			if want == nil {
				want = tc.err
			}
			repo := &productUnitRepo{get: func(database.DB, int64) (*model.Product, error) { return nil, tc.err }}
			if _, err := NewProductUseCase(repo).GetProduct(ctx, nil, 7); !errors.Is(err, want) {
				t.Fatalf("get error: want %v, got %v", want, err)
			}
		})
	}
}

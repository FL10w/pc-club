//go:build integration

package service

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"myproject/internal/model"
	"myproject/internal/money"
	"myproject/internal/repository"
)

// Reuse the existing fixture: every test gets its own randomly named database,
// the full schema and real audit/stock triggers. The supplied admin DB is untouched.
func newProductPGFixture(t *testing.T) (*sessionPGFixture, ProductUseCase) {
	t.Helper()
	f := newSessionPGFixture(t, "75", "0")
	return f, NewProductUseCase(repository.NewMoneyRepository())
}

func productPGInput(sku string, stock int) CreateProductInput {
	return CreateProductInput{SKU: sku, Name: "B06 product", Category: "Drinks", Price: 100.25, StockQuantity: stock}
}

func createProductPG(t *testing.T, f *sessionPGFixture, svc ProductUseCase, sku string, stock int) *model.Product {
	t.Helper()
	product, err := svc.CreateProduct(f.ctx, f.db, productPGInput(sku, stock))
	if err != nil {
		t.Fatal(err)
	}
	return product
}

func productPGAuditCount(t *testing.T, f *sessionPGFixture, id int64) int {
	t.Helper()
	var count int
	if err := f.pool.QueryRow(f.ctx, "SELECT COUNT(*) FROM audit_log WHERE entity_name='products' AND entity_id=$1", id).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestProductPGCRUDPaginationAndDeactivation(t *testing.T) {
	f, svc := newProductPGFixture(t)
	empty, err := svc.ListProducts(f.ctx, f.db, 50, 0)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty catalogue: %#v, error=%v", empty, err)
	}
	description := "Original description"
	input := productPGInput("B06-ONE", 4)
	input.Description = &description
	first, err := svc.CreateProduct(f.ctx, f.db, input)
	if err != nil {
		t.Fatal(err)
	}
	second := createProductPG(t, f, svc, "B06-TWO", 0)
	if first.ProductID <= 0 || !first.IsActive || first.StockQuantity != 4 ||
		!first.Description.Valid || first.Description.String != description ||
		first.CreatedAt.IsZero() || !first.UpdatedAt.Valid {
		t.Fatalf("incorrect stored product: %+v", first)
	}
	for _, page := range []struct {
		limit, offset int
		want          int64
	}{
		{1, 0, first.ProductID},
		{1, 1, second.ProductID},
	} {
		products, err := svc.ListProducts(f.ctx, f.db, page.limit, page.offset)
		if err != nil || len(products) != 1 || products[0].ProductID != page.want {
			t.Fatalf("wrong product page: %+v, error=%v", products, err)
		}
	}
	name, newDescription, zero, inactive := "Changed product", "Changed description", 0.0, false
	updated, err := svc.UpdateProduct(f.ctx, f.db, first.ProductID, UpdateProductInput{
		Name: &name, Description: &newDescription, Price: &zero, IsActive: &inactive,
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Name != name || updated.Description.String != newDescription ||
		updated.Price != 0 || updated.IsActive || updated.StockQuantity != 4 || updated.SKU != first.SKU {
		t.Fatalf("PATCH lost fields or stock: %+v", updated)
	}
	stored, err := svc.GetProduct(f.ctx, f.db, first.ProductID)
	if err != nil || stored.StockQuantity != 4 || stored.IsActive || stored.Name != name || stored.Price != 0 {
		t.Fatalf("GET did not return the updated product: %+v, error=%v", stored, err)
	}
	if err := svc.DeleteProduct(f.ctx, f.db, first.ProductID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GetProduct(f.ctx, f.db, first.ProductID); !errors.Is(err, ErrProductNotFound) {
		t.Fatalf("deleted product: expected not found, got %v", err)
	}
	if count := productPGAuditCount(t, f, first.ProductID); count != 3 {
		t.Fatalf("create/update/delete should create exactly three trigger audit rows, got %d", count)
	}
	outside, err := svc.ListProducts(f.ctx, f.db, 50, 100)
	if err != nil || outside == nil || len(outside) != 0 {
		t.Fatalf("page beyond catalogue: %#v, error=%v", outside, err)
	}
}

func TestProductPGSKUIsUniqueOnCreateAndUpdate(t *testing.T) {
	f, svc := newProductPGFixture(t)
	first := createProductPG(t, f, svc, "B06-UNIQUE", 1)
	second := createProductPG(t, f, svc, "B06-SECOND", 2)
	if _, err := svc.CreateProduct(f.ctx, f.db, productPGInput(first.SKU, 0)); !errors.Is(err, ErrProductSKUTaken) {
		t.Fatalf("duplicate create: want SKU conflict, got %v", err)
	}
	name := "Should be rolled back"
	if _, err := svc.UpdateProduct(f.ctx, f.db, second.ProductID, UpdateProductInput{SKU: &first.SKU, Name: &name}); !errors.Is(err, ErrProductSKUTaken) {
		t.Fatalf("duplicate PATCH: want SKU conflict, got %v", err)
	}
	stored, err := svc.GetProduct(f.ctx, f.db, second.ProductID)
	if err != nil || stored.SKU != second.SKU || stored.Name != second.Name || stored.StockQuantity != 2 {
		t.Fatalf("failed unique update changed product: %+v, error=%v", stored, err)
	}
	if productPGAuditCount(t, f, first.ProductID) != 1 || productPGAuditCount(t, f, second.ProductID) != 1 {
		t.Fatal("rejected SKU changes must not create audit events")
	}
}

func TestProductPGRejectsInvalidPricesAndStocks(t *testing.T) {
	f, svc := newProductPGFixture(t)
	for _, price := range []float64{-0.01, math.NaN(), math.Inf(1), math.Inf(-1)} {
		input := productPGInput("B06-INVALID", 0)
		input.Price = price
		if _, err := svc.CreateProduct(f.ctx, f.db, input); !errors.Is(err, ErrInvalidProductData) {
			t.Errorf("invalid price %v: expected invalid product, got %v", price, err)
		}
	}
	input := productPGInput("B06-NEGATIVE-STOCK", -1)
	if _, err := svc.CreateProduct(f.ctx, f.db, input); !errors.Is(err, ErrInvalidStockQuantity) {
		t.Fatalf("negative initial stock: expected stock validation error, got %v", err)
	}
	input = productPGInput("B06-ZERO-PRICE", 0)
	input.Price = 0
	product, err := svc.CreateProduct(f.ctx, f.db, input)
	if err != nil || product.Price != 0 {
		t.Fatalf("zero price must satisfy the non-negative-price requirement: %+v, error=%v", product, err)
	}
	if product.Description.Valid {
		t.Fatal("omitted description should be SQL NULL")
	}
	for _, quantity := range []int{0, -1} {
		if _, err := svc.RestockProduct(f.ctx, f.db, product.ProductID, quantity); !errors.Is(err, ErrInvalidStockQuantity) {
			t.Errorf("restock %d: expected invalid stock quantity, got %v", quantity, err)
		}
	}
	if _, err := f.pool.Exec(f.ctx, "UPDATE products SET stock_quantity=-1 WHERE product_id=$1", product.ProductID); err == nil {
		t.Fatal("the PostgreSQL constraint allowed negative stock")
	}
	stored, err := svc.GetProduct(f.ctx, f.db, product.ProductID)
	if err != nil || stored.StockQuantity != 0 {
		t.Fatalf("invalid operations changed stock: %+v, error=%v", stored, err)
	}
}

func TestProductPGRestockIsAtomicAndBounded(t *testing.T) {
	f, svc := newProductPGFixture(t)
	product := createProductPG(t, f, svc, "B06-RESTOCK", 5)
	restocked, err := svc.RestockProduct(f.ctx, f.db, product.ProductID, 7)
	if err != nil || restocked.StockQuantity != 12 {
		t.Fatalf("restock should add seven: %+v, error=%v", restocked, err)
	}
	if count := productPGAuditCount(t, f, product.ProductID); count != 2 {
		t.Fatalf("create and restock should each be audited once, got %d rows", count)
	}
	large := createProductPG(t, f, svc, "B06-MAX-STOCK", 2147483646)
	if got, err := svc.RestockProduct(f.ctx, f.db, large.ProductID, 1); err != nil || got.StockQuantity != 2147483647 {
		t.Fatalf("maximum INTEGER stock should be allowed: %+v, error=%v", got, err)
	}
	if _, err := svc.RestockProduct(f.ctx, f.db, large.ProductID, 1); !errors.Is(err, ErrProductStockLimit) {
		t.Fatalf("stock overflow should be a domain conflict, got %v", err)
	}
	stored, err := svc.GetProduct(f.ctx, f.db, large.ProductID)
	if err != nil || stored.StockQuantity != 2147483647 || productPGAuditCount(t, f, large.ProductID) != 2 {
		t.Fatalf("overflow changed stock/audit: %+v, error=%v", stored, err)
	}
	if _, err := svc.RestockProduct(f.ctx, f.db, large.ProductID+1000, 1); !errors.Is(err, ErrProductNotFound) {
		t.Fatalf("missing product restock: %v", err)
	}
}

func TestProductPGConcurrentRestocksDoNotLoseChanges(t *testing.T) {
	f, svc := newProductPGFixture(t)
	product := createProductPG(t, f, svc, "B06-PARALLEL", 0)
	start := make(chan struct{})
	results := make(chan *model.Product, 10)
	failures := make(chan error, 10)
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			result, err := svc.RestockProduct(f.ctx, f.db, product.ProductID, 3)
			results <- result
			failures <- err
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	close(failures)
	for err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	stocks := make([]int, 0, 10)
	for result := range results {
		stocks = append(stocks, result.StockQuantity)
	}
	sort.Ints(stocks)
	for i, stock := range stocks {
		if stock != (i+1)*3 {
			t.Fatalf("concurrent restock returned a lost/duplicate stock increment: %v", stocks)
		}
	}
	stored, err := svc.GetProduct(f.ctx, f.db, product.ProductID)
	if err != nil || stored.StockQuantity != 30 || productPGAuditCount(t, f, product.ProductID) != 11 {
		t.Fatalf("parallel restocks lost stock/audit: %+v, error=%v", stored, err)
	}
}

func TestProductPGConcurrentMetadataUpdatesPreserveRestocks(t *testing.T) {
	f, svc := newProductPGFixture(t)
	product := createProductPG(t, f, svc, "B06-PATCH-RESTOCK", 0)
	start := make(chan struct{})
	failures := make(chan error, 20)
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			<-start
			name := fmt.Sprintf("Changed product %d", i)
			_, err := svc.UpdateProduct(f.ctx, f.db, product.ProductID, UpdateProductInput{Name: &name})
			failures <- err
		}(i)
		go func() {
			defer wg.Done()
			<-start
			_, err := svc.RestockProduct(f.ctx, f.db, product.ProductID, 1)
			failures <- err
		}()
	}
	close(start)
	wg.Wait()
	close(failures)
	for err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	stored, err := svc.GetProduct(f.ctx, f.db, product.ProductID)
	if err != nil || stored.StockQuantity != 10 || !strings.HasPrefix(stored.Name, "Changed product ") {
		t.Fatalf("metadata update overwrote a concurrent stock change: %+v, error=%v", stored, err)
	}
	if count := productPGAuditCount(t, f, product.ProductID); count != 21 {
		t.Fatalf("expected create + ten restocks + ten metadata updates, got %d audit rows", count)
	}
}

func TestProductPGLinkedProductCannotBeDeletedButCanBeDisabled(t *testing.T) {
	f, svc := newProductPGFixture(t)
	product := createProductPG(t, f, svc, "B06-LINKED", 5)
	// Only fixture SQL creates an unpaid line to exercise the existing FK;
	// this test does not implement order creation or payment APIs.
	orderID := f.insertID("INSERT INTO food_orders(user_id) VALUES ($1) RETURNING order_id", f.userID)
	f.exec("INSERT INTO order_items(order_id,product_id,quantity,unit_price) VALUES ($1,$2,1,$3)", orderID, product.ProductID, money.Format(product.Price))
	if err := svc.DeleteProduct(f.ctx, f.db, product.ProductID); !errors.Is(err, ErrProductHasRelations) {
		t.Fatalf("linked product deletion should conflict, got %v", err)
	}
	inactive := false
	updated, err := svc.UpdateProduct(f.ctx, f.db, product.ProductID, UpdateProductInput{IsActive: &inactive})
	if err != nil || updated.IsActive || updated.StockQuantity != 5 {
		t.Fatalf("linked product should remain disableable: %+v, error=%v", updated, err)
	}
	if err := svc.DeleteProduct(f.ctx, f.db, product.ProductID); !errors.Is(err, ErrProductHasRelations) {
		t.Fatalf("disabling a product must not bypass its order FK: %v", err)
	}
	var lines int
	if err := f.pool.QueryRow(f.ctx, "SELECT COUNT(*) FROM order_items WHERE product_id=$1", product.ProductID).Scan(&lines); err != nil || lines != 1 {
		t.Fatalf("linked order line was modified: count=%d, error=%v", lines, err)
	}
}

func TestProductPGAuditFailureRollsBackProductAndStockChanges(t *testing.T) {
	f, svc := newProductPGFixture(t)
	product := createProductPG(t, f, svc, "B06-AUDIT", 5)
	f.exec(`CREATE FUNCTION b06_audit_failure() RETURNS TRIGGER LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'B06 injected audit failure'; END; $$`)
	f.exec(`CREATE TRIGGER b06_fail_audit BEFORE INSERT ON audit_log FOR EACH ROW
		WHEN (NEW.entity_name='products') EXECUTE FUNCTION b06_audit_failure()`)
	if _, err := svc.RestockProduct(f.ctx, f.db, product.ProductID, 10); err == nil {
		t.Fatal("stock change should fail when its audit cannot be written")
	}
	name := "Must not persist"
	if _, err := svc.UpdateProduct(f.ctx, f.db, product.ProductID, UpdateProductInput{Name: &name}); err == nil {
		t.Fatal("metadata change should fail when its audit cannot be written")
	}
	if err := svc.DeleteProduct(f.ctx, f.db, product.ProductID); err == nil {
		t.Fatal("deletion should fail when its audit cannot be written")
	}
	if _, err := svc.CreateProduct(f.ctx, f.db, productPGInput("B06-FAIL-CREATE", 1)); err == nil {
		t.Fatal("creation should fail when its audit cannot be written")
	}
	stored, err := svc.GetProduct(f.ctx, f.db, product.ProductID)
	if err != nil || stored.StockQuantity != 5 || stored.Name != product.Name || productPGAuditCount(t, f, product.ProductID) != 1 {
		t.Fatalf("audit error did not roll back product mutations: %+v, error=%v", stored, err)
	}
	var count int
	if err := f.pool.QueryRow(f.ctx, "SELECT COUNT(*) FROM products").Scan(&count); err != nil || count != 1 {
		t.Fatalf("failed creation left a product: count=%d, error=%v", count, err)
	}
}

func TestProductPGZeroPriceMigrationWorksOnExistingSchema(t *testing.T) {
	f, svc := newProductPGFixture(t)
	// Simulate the previous schema inside this test's new, isolated database.
	f.exec(`ALTER TABLE products DROP CONSTRAINT products_price_check,
		ADD CONSTRAINT products_price_check CHECK (price > 0)`)
	input := productPGInput("B06-MIGRATED-ZERO", 0)
	input.Price = 0
	if _, err := svc.CreateProduct(f.ctx, f.db, input); err == nil {
		t.Fatal("legacy schema unexpectedly accepted a zero price")
	}
	migration, err := os.ReadFile(filepath.Join("..", "..", "SQL_Scripts", "b06_allow_zero_product_price.sql"))
	if err != nil {
		t.Fatal(err)
	}
	// Reapplying the migration should also be safe for an existing deployment.
	for i := 0; i < 2; i++ {
		f.exec(string(migration))
	}
	product, err := svc.CreateProduct(f.ctx, f.db, input)
	if err != nil || product.Price != 0 {
		t.Fatalf("migration did not permit a non-negative price: %+v, error=%v", product, err)
	}
}

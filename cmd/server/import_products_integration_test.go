//go:build integration

package main

import (
	"strings"
	"testing"

	"myproject/internal/importer"
)

func TestProductCSVImportIsAtomicAndAudited(t *testing.T) {
	c, _ := financialHTTPFixture(t)
	header := "sku,name,category,price,stock_quantity\n"
	ids, err := importer.Products(t.Context(), c.DB, c.ProductUseCase, strings.NewReader(header+"BATCH-A,A,Food,1.29,10\nBATCH-B,B,Food,2.00,20\n"))
	if err != nil || len(ids) != 2 {
		t.Fatalf("import: %v %v", ids, err)
	}
	var products, audits int
	count := func() {
		t.Helper()
		if err := c.DB.QueryRow(t.Context(), "SELECT (SELECT count(*) FROM products),(SELECT count(*) FROM audit_log WHERE entity_name='products')").Scan(&products, &audits); err != nil {
			t.Fatal(err)
		}
	}
	count()
	if products != 2 || audits != 2 {
		t.Fatalf("products/audit=%d/%d", products, audits)
	}
	_, err = importer.Products(t.Context(), c.DB, c.ProductUseCase, strings.NewReader(header+"BATCH-C,C,Food,3.00,1\nBATCH-A,Conflict,Food,4.00,1\n"))
	if err == nil {
		t.Fatal("duplicate SKU must reject the whole batch")
	}
	count()
	if products != 2 || audits != 2 {
		t.Fatalf("failed batch left partial rows or audit: %d/%d", products, audits)
	}
	if _, err := c.DB.Exec(t.Context(), `CREATE FUNCTION fail_import_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'required audit failed'; END $$;
	CREATE TRIGGER fail_import_audit BEFORE INSERT ON audit_log FOR EACH ROW WHEN(NEW.entity_name='products') EXECUTE FUNCTION fail_import_audit()`); err != nil {
		t.Fatal(err)
	}
	if _, err := importer.Products(t.Context(), c.DB, c.ProductUseCase, strings.NewReader(header+"BATCH-D,D,Food,3.00,1\n")); err == nil {
		t.Fatal("mandatory audit failure must reject import")
	}
	count()
	if products != 2 || audits != 2 {
		t.Fatal("audit failure left partial batch")
	}
}

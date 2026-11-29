package importer_test

import (
	"strings"
	"testing"

	"myproject/internal/importer"
)

func TestProductsCSVValidatesBeforeDatabaseWrites(t *testing.T) {
	for _, body := range []string{
		"sku,name,category,price,stock_quantity\na,A,C,1.001,2\n",
		"sku,name,category,price,stock_quantity\na,A,C,1.00,-1\n",
		"sku,name,category,price,stock_quantity\na,A,C,1.00,1\na,B,C,2.00,1\n",
		"sku,name,price,stock_quantity\na,A,1.00,1\n",
		"sku,name,category,price,stock_quantity\n",
		"sku,name,category,price,stock_quantity\na,A,C,NaN,1\n",
	} {
		if _, err := importer.Products(t.Context(), nil, nil, strings.NewReader(body)); err == nil {
			t.Fatalf("invalid CSV accepted: %q", body)
		}
	}
}

func TestProductsCSVPreservesMoneyAndOptionalFields(t *testing.T) {
	rows, err := importer.ReadProducts(strings.NewReader("\ufeffsku,name,category,price,stock_quantity,description,is_active\na,A,C,120.50,0,\"line, one\",false\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Price != 120.5 || rows[0].StockQuantity != 0 || *rows[0].Description != "line, one" || *rows[0].IsActive {
		t.Fatalf("incorrect parsed products: %+v", rows)
	}
}

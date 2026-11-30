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
		"name,sku,category,price,stock_quantity\nA,a,C,1.00,1\n",
		"sku,name,category,price,stock_quantity,description\na,A,C,1.00,1,ignored\n",
		"sku,name,category,price,stock_quantity\na,A,C,1.00,1,ignored\n",
		"sku,name,category,price,stock_quantity\n",
		"sku,name,category,price,stock_quantity\na,A,C,NaN,1\n",
	} {
		if _, err := importer.Products(t.Context(), nil, strings.NewReader(body)); err == nil {
			t.Fatalf("invalid CSV accepted: %q", body)
		}
	}
}

func TestProductsCSVPreservesMoneyAndQuotedFields(t *testing.T) {
	rows, err := importer.ReadProducts(strings.NewReader("\ufeffsku,name,category,price,stock_quantity\r\n a ,\"A, B\",C,120.50,0\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := importer.Product{SKU: "a", Name: "A, B", Category: "C", Price: "120.50", StockQuantity: 0}
	if len(rows) != 1 || rows[0] != want {
		t.Fatalf("incorrect parsed products: %+v", rows)
	}
}

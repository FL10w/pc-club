package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"myproject/internal/config"
	"myproject/internal/di"
	"myproject/internal/importer"
)

func main() {
	fileName := flag.String("file", "", "UTF-8 CSV with sku,name,category,price,stock_quantity; at most 1000 rows")
	flag.Parse()
	if *fileName == "" {
		fmt.Fprintln(os.Stderr, "usage: go run ./cmd/import-products -file data/products.csv")
		os.Exit(2)
	}
	file, err := os.Open(*fileName)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer file.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	container, err := di.NewContainer(ctx, config.MustLoad())
	if err != nil {
		fmt.Fprintln(os.Stderr, "database initialization failed:", err)
		os.Exit(1)
	}
	defer container.Pool.Close()
	ids, err := importer.Products(ctx, container.DB, container.ProductUseCase, file)
	if err != nil {
		fmt.Fprintln(os.Stderr, "import failed; no product from this file was committed:", err)
		os.Exit(1)
	}
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"imported": len(ids), "product_ids": ids})
}

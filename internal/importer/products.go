// Package importer loads external files through existing use cases. It does
// not maintain a second implementation of product SQL or business validation.
package importer

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"myproject/internal/database"
	"myproject/internal/money"
	"myproject/internal/service"
)

const MaxProductRows = 1000

// Products validates the CSV, then imports the complete file in one transaction.
// A SKU conflict, invalid product or mandatory audit error rolls back every row.
func Products(ctx context.Context, db database.DB, products *service.ProductService, source io.Reader) ([]int64, error) {
	inputs, err := readProducts(source)
	if err != nil {
		return nil, err
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	ids := make([]int64, 0, len(inputs))
	for i, input := range inputs {
		product, err := products.CreateProduct(ctx, tx, input)
		if err != nil {
			return nil, fmt.Errorf("CSV row %d: %w", i+2, err)
		}
		ids = append(ids, product.ProductID)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return ids, nil
}

func readProducts(source io.Reader) ([]service.CreateProductInput, error) {
	limited := &io.LimitedReader{R: source, N: (4 << 20) + 1}
	reader := csv.NewReader(limited)
	header, err := reader.Read()
	if err != nil {
		return nil, fmt.Errorf("CSV header: %w", err)
	}
	columns := map[string]int{}
	for i, key := range header {
		key = strings.TrimSpace(strings.TrimPrefix(key, "\ufeff"))
		switch key {
		case "sku", "name", "category", "price", "stock_quantity", "description", "is_active":
		default:
			return nil, fmt.Errorf("unknown CSV column %q", key)
		}
		if _, ok := columns[key]; ok {
			return nil, fmt.Errorf("duplicate CSV column %q", key)
		}
		columns[key] = i
	}
	for _, key := range []string{"sku", "name", "category", "price", "stock_quantity"} {
		if _, ok := columns[key]; !ok {
			return nil, fmt.Errorf("missing CSV column %q", key)
		}
	}
	result := make([]service.CreateProductInput, 0)
	seen := map[string]bool{}
	for {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		row := len(result) + 2
		if err != nil {
			return nil, fmt.Errorf("CSV row %d: %w", row, err)
		}
		if len(result) >= MaxProductRows {
			return nil, fmt.Errorf("CSV must contain at most %d products", MaxProductRows)
		}
		get := func(key string) string { return strings.TrimSpace(record[columns[key]]) }
		input := service.CreateProductInput{SKU: get("sku"), Name: get("name"), Category: get("category")}
		if input.SKU == "" || input.Name == "" || input.Category == "" || seen[input.SKU] {
			return nil, fmt.Errorf("CSV row %d: missing required text or duplicate SKU", row)
		}
		seen[input.SKU] = true
		cents, err := money.ParseCents(get("price"))
		if err != nil {
			return nil, fmt.Errorf("CSV row %d: invalid decimal price", row)
		}
		input.Price = float64(cents) / 100
		quantity, err := strconv.ParseInt(get("stock_quantity"), 10, 32)
		if err != nil || quantity < 0 {
			return nil, fmt.Errorf("CSV row %d: invalid stock quantity", row)
		}
		input.StockQuantity = int(quantity)
		if index, ok := columns["description"]; ok && record[index] != "" {
			value := record[index]
			input.Description = &value
		}
		if index, ok := columns["is_active"]; ok && record[index] != "" {
			value, err := strconv.ParseBool(strings.TrimSpace(record[index]))
			if err != nil {
				return nil, fmt.Errorf("CSV row %d: invalid is_active", row)
			}
			input.IsActive = &value
		}
		result = append(result, input)
	}
	if len(result) == 0 {
		return nil, errors.New("CSV must contain at least one product")
	}
	if limited.N == 0 {
		return nil, errors.New("CSV must not exceed 4 MiB")
	}
	return result, nil
}

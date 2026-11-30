// Package importer loads external files in one transaction after validating the complete batch.
package importer

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"myproject/internal/money"
)

const MaxProductRows = 1000

type Product struct {
	SKU, Name, Category, Price string
	StockQuantity              int
	Description                *string
	IsActive                   *bool
}

// Products validates the CSV, then imports the complete file in one transaction.
// A SKU conflict or database validation failure rolls back every row.
func Products(ctx context.Context, db *pgxpool.Pool, source io.Reader) ([]int64, error) {
	inputs, err := ReadProducts(source)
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
		var productID int64
		err := tx.QueryRow(ctx, `INSERT INTO products(sku,name,category,price,stock_quantity,description,is_active)
            VALUES($1,$2,$3,$4::text::numeric,$5,coalesce($6,''),coalesce($7,true))
            RETURNING product_id`, input.SKU, input.Name, input.Category, input.Price, input.StockQuantity,
			input.Description, input.IsActive).Scan(&productID)
		if err != nil {
			return nil, fmt.Errorf("CSV row %d: %w", i+2, err)
		}
		ids = append(ids, productID)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return ids, nil
}

func ReadProducts(source io.Reader) ([]Product, error) {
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
	result := make([]Product, 0)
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
		input := Product{SKU: get("sku"), Name: get("name"), Category: get("category")}
		if input.SKU == "" || input.Name == "" || input.Category == "" || seen[input.SKU] {
			return nil, fmt.Errorf("CSV row %d: missing required text or duplicate SKU", row)
		}
		seen[input.SKU] = true
		_, err = money.ParseCents(get("price"))
		if err != nil {
			return nil, fmt.Errorf("CSV row %d: invalid decimal price", row)
		}
		input.Price = get("price")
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

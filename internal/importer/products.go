// Package importer loads external files in one transaction after validating the complete batch.
package importer

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"myproject/internal/money"
)

const MaxProductRows = 1000

type Product struct {
	SKU, Name, Category, Price string
	StockQuantity              int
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
		err := tx.QueryRow(ctx, `INSERT INTO products(sku,name,category,price,stock_quantity)
            VALUES($1,$2,$3,$4::text::numeric,$5)
            RETURNING product_id`, input.SKU, input.Name, input.Category, input.Price, input.StockQuantity).Scan(&productID)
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
	header[0] = strings.TrimPrefix(header[0], "\ufeff")
	if !slices.Equal(header, []string{"sku", "name", "category", "price", "stock_quantity"}) {
		return nil, errors.New("CSV header must be sku,name,category,price,stock_quantity")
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
		for i, field := range record {
			record[i] = strings.TrimSpace(field)
		}
		input := Product{SKU: record[0], Name: record[1], Category: record[2], Price: record[3]}
		if input.SKU == "" || input.Name == "" || input.Category == "" || seen[input.SKU] {
			return nil, fmt.Errorf("CSV row %d: missing required text or duplicate SKU", row)
		}
		seen[input.SKU] = true
		if _, err := money.ParseCents(input.Price); err != nil {
			return nil, fmt.Errorf("CSV row %d: invalid decimal price", row)
		}
		quantity, err := strconv.ParseInt(record[4], 10, 32)
		if err != nil || quantity < 0 {
			return nil, fmt.Errorf("CSV row %d: invalid stock quantity", row)
		}
		input.StockQuantity = int(quantity)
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

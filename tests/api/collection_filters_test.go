//go:build integration

package api_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
)

func TestCollectionListsFilterBeforePaginationWithPostgreSQL(t *testing.T) {
	c, server := setupAPI(t)
	for _, seed := range []string{
		`INSERT INTO users (user_id, username, email, password_hash, status) VALUES
			(30, 'find%_other', 'other@example.test', 'unused', 'active'),
			(10, 'gamma', 'gamma@example.test', 'unused', 'active'),
			(40, 'A-find%_last', 'last@example.test', 'unused', 'blocked'),
			(20, 'Z-FIND%_first', 'first@example.test', 'unused', 'blocked'),
			(50, 'findXX', 'find%_email@example.test', 'unused', 'blocked')`,
		`INSERT INTO zones (zone_id, name, is_active) VALUES
			(30, 'Active 2', true), (10, 'Active 1', true), (40, 'Inactive 2', false), (20, 'Inactive 1', false)`,
		`INSERT INTO products (product_id, sku, name, category, price, is_active) VALUES
			(30, 'TEA', 'Tea', 'Drinks', 1, true), (10, 'CHIPS', 'Chips', 'Snacks', 1, false),
			(40, 'COLA', 'Cola', 'Drinks', 1, false), (20, 'WATER', 'Water', 'Drinks', 1, false),
			(50, 'JUICE', 'Juice', 'drinks', 1, false)`,
	} {
		if _, err := c.DB.Exec(t.Context(), seed); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		path, idField string
		want          []int64
	}{
		{"/api/users", "user_id", []int64{10, 20, 30, 40, 50}},
		{"/api/users?status=blocked", "user_id", []int64{20, 40, 50}},
		{"/api/users?search=FiNd%25_", "user_id", []int64{20, 30, 40}},
		{"/api/users?status=blocked&search=+FiNd%25_+&limit=1&offset=1", "user_id", []int64{40}},
		{"/api/zones", "zone_id", []int64{10, 20, 30, 40}},
		{"/api/zones?is_active=true", "zone_id", []int64{10, 30}},
		{"/api/zones?is_active=false&limit=1&offset=1", "zone_id", []int64{40}},
		{"/api/products", "product_id", []int64{10, 20, 30, 40, 50}},
		{"/api/products?category=Drinks", "product_id", []int64{20, 30, 40}},
		{"/api/products?is_active=false", "product_id", []int64{10, 20, 40, 50}},
		{"/api/products?category=+Drinks+&is_active=false&limit=1&offset=1", "product_id", []int64{40}},
		{"/api/products?category=missing", "product_id", nil},
	} {
		t.Run(tc.path, func(t *testing.T) {
			var rows []map[string]json.RawMessage
			requestJSON(t, server, http.MethodGet, tc.path, "", nil, http.StatusOK, &rows)
			ids := make([]int64, 0, len(rows))
			for _, row := range rows {
				var id int64
				if err := json.Unmarshal(row[tc.idField], &id); err != nil {
					t.Fatalf("decode %s: %v", tc.idField, err)
				}
				ids = append(ids, id)
			}
			if rows == nil || !slices.Equal(ids, tc.want) {
				t.Fatalf("expected JSON array with IDs %v, got %v (nil: %t)", tc.want, ids, rows == nil)
			}
		})
	}
}

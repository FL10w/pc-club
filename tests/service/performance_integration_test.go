//go:build integration

package service_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

type performancePlanNode struct {
	NodeType         string                `json:"Node Type"`
	IndexName        string                `json:"Index Name"`
	ActualRows       float64               `json:"Actual Rows"`
	SharedHitBlocks  int64                 `json:"Shared Hit Blocks"`
	SharedReadBlocks int64                 `json:"Shared Read Blocks"`
	Plans            []performancePlanNode `json:"Plans"`
}

type performancePlan struct {
	Plan          performancePlanNode `json:"Plan"`
	ExecutionTime float64             `json:"Execution Time"`
}

type performanceQuery struct {
	name, sql string
	args      []any
}

func performanceExplain(t *testing.T, f *sessionPGFixture, query performanceQuery) (performancePlan, json.RawMessage) {
	t.Helper()
	var raw []byte
	if err := f.pool.QueryRow(f.ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+query.sql, query.args...).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var plans []performancePlan
	if err := json.Unmarshal(raw, &plans); err != nil || len(plans) != 1 {
		t.Fatalf("decode plan: %v", err)
	}
	return plans[0], json.RawMessage(raw)
}

func performancePlanUses(node performancePlanNode, index string) bool {
	if node.IndexName == index {
		return true
	}
	for _, child := range node.Plans {
		if performancePlanUses(child, index) {
			return true
		}
	}
	return false
}

func performancePlanSummary(node performancePlanNode) string {
	result := node.NodeType
	if node.IndexName != "" {
		result += "[" + node.IndexName + "]"
	}
	for _, child := range node.Plans {
		result += " -> " + performancePlanSummary(child)
	}
	return result
}

// Timing is recorded as evidence, not asserted: CI hardware/cache load vary.
// This test instead checks the usable index and identical, stable page contents.
func TestB12FinancialAuditIndexPreservesPagesAndRemovesFullSort(t *testing.T) {
	f := newSessionPGFixture(t, "100", "0")
	f.exec(`DROP INDEX IF EXISTS public.idx_audit_financial_changed`)
	f.exec(`INSERT INTO users(username,email,password_hash)
		SELECT 'b12-user-'||g,'b12-'||g||'@example.test','unused' FROM generate_series(1,1000) g`)
	f.exec(`INSERT INTO products(sku,name,category,price,stock_quantity)
		SELECT 'B12-'||g,'B12 product '||g,'B12',1,1000 FROM generate_series(1,1000) g`)
	f.exec(`INSERT INTO payments(user_id,amount,purpose,method,status,external_reference)
		SELECT $1,1,'topup','card','pending','B12-ref-'||g FROM generate_series(1,500) g`, f.userID)
	f.exec(`INSERT INTO balance_transactions(user_id,transaction_type,amount,balance_after,created_at)
		SELECT $1,'adjustment',0.01,0,'2026-01-01Z'::timestamptz+g*interval '1 second'
		FROM generate_series(1,300) g`, f.userID)
	f.exec(`INSERT INTO food_orders(user_id,note)
		SELECT $1,'B12 draft' FROM generate_series(1,2000)`, f.userID)
	f.exec(`INSERT INTO order_items(order_id,product_id,quantity,unit_price)
		SELECT o.order_id,p.product_id,1,1 FROM food_orders o
		CROSS JOIN (SELECT product_id FROM products ORDER BY product_id LIMIT 2) p`)
	// Historical rows are synthetic audit events, not live payments. Real B11
	// insertion sanitizers stay enabled; business tables and triggers are intact.
	f.exec(`INSERT INTO audit_log(entity_name,entity_id,operation,new_data,changed_at)
		SELECT CASE WHEN g%3=0 THEN 'products' WHEN g%3=1 THEN 'payments' ELSE 'balance_transactions' END,
		g,'INSERT',CASE WHEN g%3=1 THEN jsonb_build_object('payment_id',g,'amount',1,'status','succeeded')
		WHEN g%3=2 THEN jsonb_build_object('transaction_id',g,'amount',1,'balance_after',g)
		ELSE jsonb_build_object('product_id',g) END,
		'2026-02-01Z'::timestamptz+(g/10)*interval '1 second'
		FROM generate_series(1,60000) g`)
	for _, table := range []string{"users", "payments", "balance_transactions", "products", "food_orders", "order_items", "audit_log"} {
		f.exec("ANALYZE public." + table)
	}

	auditSQL := `SELECT audit_id,entity_name,entity_id,operation,
		financial_audit_data(entity_name,old_data),financial_audit_data(entity_name,new_data),actor_user_id,changed_at
		FROM audit_log WHERE entity_name IN ('payments','balance_transactions')
		AND ($1='' OR entity_name=$1) ORDER BY changed_at DESC,audit_id DESC LIMIT $2 OFFSET $3`
	queries := []performanceQuery{
		{"audit_all", auditSQL, []any{"", 50, 0}},
		{"audit_payments", auditSQL, []any{"payments", 50, 0}},
		{"audit_ledger", auditSQL, []any{"balance_transactions", 50, 0}},
		{"user_by_id", `SELECT user_id,username,email,balance,status,created_at,updated_at FROM users WHERE user_id=$1`, []any{f.userID}},
		{"payment_by_reference", `SELECT payment_id,user_id,amount,status FROM payments WHERE external_reference=$1`, []any{"B12-ref-250"}},
		{"balance_history", `SELECT transaction_id,user_id,payment_id,transaction_type,amount,balance_after,created_at
		FROM balance_transactions WHERE user_id=$1 ORDER BY created_at DESC,transaction_id DESC LIMIT 50`, []any{f.userID}},
		{"product_by_id", `SELECT product_id,sku,price,stock_quantity FROM products WHERE product_id=$1`, []any{int64(1)}},
		{"order_by_id", `SELECT order_id,user_id,status FROM food_orders WHERE order_id=$1`, []any{int64(1)}},
		{"order_items", `SELECT product_id,quantity,unit_price FROM order_items WHERE order_id=$1 ORDER BY product_id`, []any{int64(1)}},
	}
	var beforeIDs []int64
	rows, err := f.pool.Query(f.ctx, `SELECT audit_id FROM audit_log WHERE entity_name IN ('payments','balance_transactions')
		ORDER BY changed_at DESC,audit_id DESC LIMIT 50`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		beforeIDs = append(beforeIDs, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	report := map[string]any{}
	var version string
	if err := f.pool.QueryRow(f.ctx, `SELECT version()`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	report["server"] = version
	counts := map[string]int64{}
	for _, table := range []string{"users", "payments", "balance_transactions", "products", "food_orders", "order_items", "audit_log"} {
		var count int64
		if err := f.pool.QueryRow(f.ctx, "SELECT COUNT(*) FROM public."+table).Scan(&count); err != nil {
			t.Fatal(err)
		}
		counts[table] = count
	}
	report["row_counts"] = counts
	for _, phase := range []string{"before", "after"} {
		if phase == "after" {
			script, err := os.ReadFile(filepath.Join("..", "..", "SQL_Scripts", "b12_performance.sql"))
			if err != nil {
				t.Fatal(err)
			}
			for pass := 0; pass < 2; pass++ {
				if _, err := f.pool.Exec(f.ctx, string(script), pgx.QueryExecModeSimpleProtocol); err != nil {
					t.Fatal(err)
				}
			}
			f.exec("ANALYZE public.audit_log")
		}
		phaseReport := map[string]any{}
		for _, query := range queries {
			performanceExplain(t, f, query) // Warm up buffers before the five samples.
			var times []float64
			var plan performancePlan
			var raw json.RawMessage
			for repeat := 0; repeat < 5; repeat++ {
				plan, raw = performanceExplain(t, f, query)
				times = append(times, plan.ExecutionTime)
			}
			sort.Float64s(times)
			if phase == "after" && strings.HasPrefix(query.name, "audit_") && !performancePlanUses(plan.Plan, "idx_audit_financial_changed") {
				t.Fatalf("audit page cannot use B12 index: %s", performancePlanSummary(plan.Plan))
			}
			t.Logf("%s/%s median_ms=%.3f hits=%d reads=%d plan=%s", phase, query.name, times[2], plan.Plan.SharedHitBlocks, plan.Plan.SharedReadBlocks, performancePlanSummary(plan.Plan))
			phaseReport[query.name] = map[string]any{"median_ms": times[2], "samples_ms": times, "last_plan": raw}
		}
		report[phase] = phaseReport
	}
	var afterIDs []int64
	rows, err = f.pool.Query(f.ctx, `SELECT audit_id FROM audit_log WHERE entity_name IN ('payments','balance_transactions') ORDER BY changed_at DESC,audit_id DESC LIMIT 50`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		afterIDs = append(afterIDs, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(beforeIDs) != 50 || len(afterIDs) != len(beforeIDs) {
		t.Fatal("index changed page size")
	}
	for i, id := range beforeIDs {
		if afterIDs[i] != id {
			t.Fatal("index changed stable audit ordering")
		}
	}
	diagnostics, err := os.ReadFile(filepath.Join("..", "..", "SQL_Scripts", "explain_queries.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, string(diagnostics), pgx.QueryExecModeSimpleProtocol); err != nil {
		t.Fatalf("read-only EXPLAIN diagnostic script: %v", err)
	}
	if output := os.Getenv("B12_EXPLAIN_OUTPUT"); output != "" {
		data, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(output, append(data, '\n'), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

//go:build integration

package service_test

import (
	"math/big"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Historical fixtures are inserted with explicit paid_at timestamps because
// processed payment timestamps are deliberately immutable in the application.
// All writes still pass the real constraints/triggers in a newly created DB.
type reportsPGFixture struct {
	*sessionPGFixture
	productA, productB int64
	freeDiscount       int64
	refundedOrder      int64
}

func newReportsPGFixture(t *testing.T) *reportsPGFixture {
	f := &reportsPGFixture{sessionPGFixture: newSessionPGFixture(t, "100", "1000")}
	f.productA = f.insertID(`INSERT INTO products(sku,name,category,price,stock_quantity)
		VALUES ('REPORT-A','Report A','Reports',10,100) RETURNING product_id`)
	f.productB = f.insertID(`INSERT INTO products(sku,name,category,price,stock_quantity)
		VALUES ('REPORT-B','Report B','Reports',25,100) RETURNING product_id`)
	f.freeDiscount = f.insertID(`INSERT INTO discounts(name,code,discount_type,value,valid_from)
		VALUES ('Report free session','REPORT-FREE','percent',100,'2000-01-01Z') RETURNING discount_id`)
	return f
}

func reportsPGTime(value string) time.Time {
	result, err := time.Parse(time.RFC3339, value)
	if err != nil {
		panic(err)
	}
	return result
}

func (f *reportsPGFixture) txID(tx pgx.Tx, query string, args ...any) int64 {
	f.t.Helper()
	var id int64
	if err := tx.QueryRow(f.ctx, query, args...).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	return id
}

func (f *reportsPGFixture) txExec(tx pgx.Tx, query string, args ...any) {
	f.t.Helper()
	if _, err := tx.Exec(f.ctx, query, args...); err != nil {
		f.t.Fatal(err)
	}
}

func (f *reportsPGFixture) session(when time.Time, method, paymentStatus string) int64 {
	f.t.Helper()
	tx, err := f.pool.Begin(f.ctx)
	if err != nil {
		f.t.Fatal(err)
	}
	defer tx.Rollback(f.ctx)
	sessionStatus := "completed"
	if paymentStatus != "succeeded" {
		sessionStatus = "cancelled"
	}
	amount, discount := "100.00", "0.00"
	var discountID any
	if method == "free" {
		amount, discount, discountID = "0.00", "100.00", f.freeDiscount
	}
	sessionID := f.txID(tx, `INSERT INTO sessions(user_id,place_id,tariff_id,discount_id,duration_minutes,
		started_at,planned_end_at,ended_at,base_price,discount_amount,total_price,status)
		VALUES ($1,$2,$3,$4,60,$5,$6,$6,100,$7,$8,$9) RETURNING session_id`,
		f.userID, f.places[0], f.tariff, discountID, when.Add(-2*time.Hour), when.Add(-time.Hour), discount, amount, sessionStatus)
	initialStatus := paymentStatus
	if initialStatus == "refunded" {
		initialStatus = "succeeded"
	}
	paymentID := f.txID(tx, `INSERT INTO payments(user_id,session_id,amount,purpose,method,status,paid_at)
		VALUES ($1,$2,$3,'session',$4,$5,$6) RETURNING payment_id`, f.userID, sessionID, amount, method, initialStatus, when)
	if method == "balance" && initialStatus == "succeeded" {
		f.txExec(tx, `INSERT INTO balance_transactions(user_id,payment_id,transaction_type,amount,balance_after)
			VALUES ($1,$2,'session_payment',-$3::numeric,0)`, f.userID, paymentID, amount)
	}
	if paymentStatus == "refunded" {
		f.txExec(tx, "UPDATE payments SET status='refunded' WHERE payment_id=$1", paymentID)
		if method == "balance" {
			f.txExec(tx, `INSERT INTO balance_transactions(user_id,payment_id,transaction_type,amount,balance_after)
				VALUES ($1,$2,'refund',$3,0)`, f.userID, paymentID, amount)
		}
	}
	if err := tx.Commit(f.ctx); err != nil {
		f.t.Fatal(err)
	}
	return sessionID
}

func (f *reportsPGFixture) order(when time.Time, method, paymentStatus string, a, b int) int64 {
	f.t.Helper()
	tx, err := f.pool.Begin(f.ctx)
	if err != nil {
		f.t.Fatal(err)
	}
	defer tx.Rollback(f.ctx)
	orderID := f.txID(tx, `INSERT INTO food_orders(user_id,created_at)
		VALUES ($1,$2) RETURNING order_id`, f.userID, when.Add(-time.Hour))
	for _, item := range []struct {
		id       int64
		quantity int
		price    string
	}{{f.productA, a, "10.00"}, {f.productB, b, "25.00"}} {
		if item.quantity > 0 {
			f.txExec(tx, `INSERT INTO order_items(order_id,product_id,quantity,unit_price)
				VALUES ($1,$2,$3,$4)`, orderID, item.id, item.quantity, item.price)
		}
	}
	amount := strconv.Itoa(10*a + 25*b)
	initialStatus := paymentStatus
	if initialStatus == "refunded" {
		initialStatus = "succeeded"
	}
	paymentID := f.txID(tx, `INSERT INTO payments(user_id,order_id,amount,purpose,method,status,paid_at)
		VALUES ($1,$2,$3,'order',$4,$5,$6) RETURNING payment_id`, f.userID, orderID, amount, method, initialStatus, when)
	if initialStatus == "succeeded" {
		if method == "balance" {
			f.txExec(tx, `INSERT INTO balance_transactions(user_id,payment_id,transaction_type,amount,balance_after)
				VALUES ($1,$2,'order_payment',-$3::numeric,0)`, f.userID, paymentID, amount)
		}
		f.txExec(tx, "UPDATE food_orders SET status='paid' WHERE order_id=$1", orderID)
	}
	if paymentStatus == "refunded" {
		f.txExec(tx, "UPDATE payments SET status='refunded' WHERE payment_id=$1", paymentID)
		if method == "balance" {
			f.txExec(tx, `INSERT INTO balance_transactions(user_id,payment_id,transaction_type,amount,balance_after)
				VALUES ($1,$2,'refund',$3,0)`, f.userID, paymentID, amount)
		}
		f.txExec(tx, "UPDATE food_orders SET status='refunded' WHERE order_id=$1", orderID)
	}
	if err := tx.Commit(f.ctx); err != nil {
		f.t.Fatal(err)
	}
	return orderID
}

func (f *reportsPGFixture) seedAccountingCases() {
	jan := reportsPGTime("2026-01-31T20:59:59Z") // Last Moscow second of January.
	feb := reportsPGTime("2026-01-31T21:00:00Z") // First Moscow second of February.
	feb2 := reportsPGTime("2026-02-01T21:15:00Z")
	f.session(jan, "cash", "succeeded")
	f.session(feb, "balance", "succeeded")
	f.session(feb.Add(time.Hour), "card", "refunded")
	f.session(feb, "free", "succeeded")
	for _, status := range []string{"pending", "failed", "cancelled"} {
		f.session(feb, "card", status)
	}
	f.order(jan, "card", "succeeded", 2, 1) // 45, not 45 repeated for each item.
	f.order(feb, "balance", "succeeded", 1, 2)
	f.refundedOrder = f.order(feb2, "cash", "refunded", 3, 1)
	f.order(feb, "balance", "refunded", 1, 1)
	for _, status := range []string{"pending", "failed", "cancelled"} {
		f.order(feb, "card", status, 1, 1)
	}
	if _, err := f.balance.TopUp(f.ctx, f.db, f.userID, "1000000", "card", "reports-not-revenue"); err != nil {
		f.t.Fatal(err)
	}
	// Historical product sales must survive price changes and deactivation.
	f.exec("UPDATE products SET price=999,is_active=false WHERE product_id=$1", f.productA)
}

func reportsPGSQL(t *testing.T, file string) string {
	t.Helper()
	value, err := os.ReadFile(filepath.Join("..", "..", "SQL_Scripts", file))
	if err != nil {
		t.Fatal(err)
	}
	return string(value)
}

func reportsPGNumber(t *testing.T, got, want string) {
	t.Helper()
	actual, ok := new(big.Rat).SetString(got)
	expected, expectedOK := new(big.Rat).SetString(want)
	if !ok || !expectedOK || actual.Cmp(expected) != 0 {
		t.Fatalf("number = %q, want %q", got, want)
	}
}

func reportsPGRows(t *testing.T, result *pgconn.Result) []map[string]string {
	t.Helper()
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	rows := make([]map[string]string, 0, len(result.Rows))
	for _, values := range result.Rows {
		row := make(map[string]string, len(values))
		for i, value := range values {
			if value == nil {
				row[result.FieldDescriptions[i].Name] = "NULL"
			} else {
				row[result.FieldDescriptions[i].Name] = string(value)
			}
		}
		rows = append(rows, row)
	}
	return rows
}

func reportsPGSnapshot(t *testing.T, f *reportsPGFixture) string {
	t.Helper()
	var value string
	err := f.pool.QueryRow(f.ctx, `SELECT jsonb_build_object(
		'users',(SELECT jsonb_agg(to_jsonb(x) ORDER BY user_id) FROM users x),
		'sessions',(SELECT jsonb_agg(to_jsonb(x) ORDER BY session_id) FROM sessions x),
		'products',(SELECT jsonb_agg(to_jsonb(x) ORDER BY product_id) FROM products x),
		'orders',(SELECT jsonb_agg(to_jsonb(x) ORDER BY order_id) FROM food_orders x),
		'items',(SELECT jsonb_agg(to_jsonb(x) ORDER BY order_item_id) FROM order_items x),
		'payments',(SELECT jsonb_agg(to_jsonb(x) ORDER BY payment_id) FROM payments x),
		'ledger',(SELECT jsonb_agg(to_jsonb(x) ORDER BY transaction_id) FROM balance_transactions x),
		'audit',(SELECT jsonb_agg(to_jsonb(x) ORDER BY audit_id) FROM audit_log x)
	)::text`).Scan(&value)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func TestReportsPGRevenueRefundsTimeZoneAndNoDoubleCounting(t *testing.T) {
	f := newReportsPGFixture(t)
	f.seedAccountingCases()
	f.exec("REFRESH MATERIALIZED VIEW public.mv_daily_revenue")
	before := reportsPGSnapshot(t, f)
	conn, err := f.pool.Acquire(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	tx, err := conn.BeginTx(f.ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(f.ctx)
	results, err := tx.Conn().PgConn().Exec(f.ctx, reportsPGSQL(t, "reports.sql")).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 5 {
		t.Fatalf("reports.sql must execute five SELECT reports, got %d results", len(results))
	}
	daily := reportsPGRows(t, results[0])
	if len(daily) != 3 {
		t.Fatalf("want three Moscow revenue dates (top-ups/failed attempts excluded), got %+v", daily)
	}
	byDate := make(map[string]map[string]string)
	for _, row := range daily {
		byDate[row["revenue_date"]] = row
	}
	for _, expected := range []struct {
		date, gross, refunds, net, count, refundedCount string
	}{
		{"2026-01-31", "145", "0", "145", "2", "0"},
		{"2026-02-01", "295", "135", "160", "3", "2"},
		{"2026-02-02", "55", "55", "0", "0", "1"},
	} {
		row := byDate[expected.date]
		if row == nil || row["payment_count"] != expected.count || row["refunded_payment_count"] != expected.refundedCount {
			t.Fatalf("incorrect daily counts for %s: %+v", expected.date, row)
		}
		reportsPGNumber(t, row["gross_revenue_amount"], expected.gross)
		reportsPGNumber(t, row["refunded_revenue_amount"], expected.refunds)
		reportsPGNumber(t, row["revenue_amount"], expected.net)
	}
	if byDate["2026-02-02"]["average_payment_amount"] != "NULL" {
		t.Fatal("fully refunded day must not have a successful-payment average")
	}
	monthly := reportsPGRows(t, results[1])
	if len(monthly) != 2 {
		t.Fatalf("want January and February only, got %+v", monthly)
	}
	for _, row := range monthly {
		if row["revenue_month"] == "2026-01-01" {
			reportsPGNumber(t, row["revenue_amount"], "145")
		} else if row["revenue_month"] == "2026-02-01" {
			reportsPGNumber(t, row["gross_revenue_amount"], "350")
			reportsPGNumber(t, row["refunded_revenue_amount"], "190")
			reportsPGNumber(t, row["revenue_amount"], "160")
		} else {
			t.Fatalf("unexpected revenue month (likely a top-up counted as sales): %+v", row)
		}
	}
	sessions := reportsPGRows(t, results[2])
	methods := make(map[string]map[string]string)
	for _, row := range sessions {
		methods[row["method"]] = row
	}
	if len(methods) != 4 || methods["free"]["payment_count"] != "1" || methods["card"]["payment_count"] != "0" {
		t.Fatalf("session methods/free/refunded counts incorrect: %+v", methods)
	}
	for _, method := range []string{"cash", "balance"} {
		reportsPGNumber(t, methods[method]["revenue_amount"], "100")
		reportsPGNumber(t, methods[method]["average_payment_amount"], "100")
	}
	reportsPGNumber(t, methods["free"]["revenue_amount"], "0")
	goods := reportsPGRows(t, results[3])
	if len(goods) != 3 {
		t.Fatalf("wrong paid/refunded order groups: %+v", goods)
	}
	goodsNet := new(big.Rat)
	for _, row := range goods {
		value, ok := new(big.Rat).SetString(row["revenue_amount"])
		if !ok {
			t.Fatalf("bad revenue: %+v", row)
		}
		goodsNet.Add(goodsNet, value)
	}
	reportsPGNumber(t, goodsNet.RatString(), "105")
	popular := reportsPGRows(t, results[4])
	if len(popular) != 2 {
		t.Fatalf("both sold products, including disabled A, must remain in history: %+v", popular)
	}
	for _, row := range popular {
		if row["sold_quantity"] != "3" || row["order_count"] != "2" || row["sales_rank"] != "1" {
			t.Fatalf("incorrect product quantities, distinct orders or rank: %+v", row)
		}
		reportsPGNumber(t, row["quantity_share_percent"], "50")
		switch row["product_id"] {
		case strconv.FormatInt(f.productA, 10):
			reportsPGNumber(t, row["revenue_amount"], "30")
			reportsPGNumber(t, row["average_unit_price"], "10")
			if row["gross_quantity"] != "7" || row["refunded_quantity"] != "4" {
				t.Fatalf("product A refund units incorrect: %+v", row)
			}
		case strconv.FormatInt(f.productB, 10):
			reportsPGNumber(t, row["revenue_amount"], "75")
		default:
			t.Fatalf("unknown product in ranking: %+v", row)
		}
	}
	if err := tx.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	if before != reportsPGSnapshot(t, f) {
		t.Fatal("read-only reports changed business records")
	}
}

func TestReportsPGMaterializedViewRefreshIsExplicitAndTimeZoneStable(t *testing.T) {
	f := newReportsPGFixture(t)
	f.session(reportsPGTime("2026-01-31T21:00:00Z"), "cash", "succeeded")
	var count int
	if err := f.pool.QueryRow(f.ctx, "SELECT COUNT(*) FROM mv_daily_revenue").Scan(&count); err != nil || count != 0 {
		t.Fatalf("MV should remain stale until refresh: count=%d, error=%v", count, err)
	}
	conn, err := f.pool.Acquire(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	for _, statement := range []string{
		"SET TIME ZONE 'UTC'",
		"REFRESH MATERIALIZED VIEW public.mv_daily_revenue",
		"SET TIME ZONE 'America/New_York'",
		"REFRESH MATERIALIZED VIEW CONCURRENTLY public.mv_daily_revenue",
	} {
		if _, err := conn.Exec(f.ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	var date, amount string
	if err := conn.QueryRow(f.ctx, "SELECT revenue_date::text,revenue_amount::text FROM mv_daily_revenue").Scan(&date, &amount); err != nil {
		t.Fatal(err)
	}
	if date != "2026-02-01" {
		t.Fatalf("MV date depends on database-session time zone: %s", date)
	}
	reportsPGNumber(t, amount, "100")
	f.session(reportsPGTime("2026-02-01T22:00:00Z"), "card", "succeeded")
	if err := conn.QueryRow(f.ctx, "SELECT SUM(revenue_amount)::text FROM mv_daily_revenue").Scan(&amount); err != nil {
		t.Fatal(err)
	}
	reportsPGNumber(t, amount, "100")
	if _, err := conn.Exec(f.ctx, "REFRESH MATERIALIZED VIEW CONCURRENTLY public.mv_daily_revenue"); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(f.ctx, "SELECT SUM(revenue_amount)::text FROM mv_daily_revenue").Scan(&amount); err != nil {
		t.Fatal(err)
	}
	reportsPGNumber(t, amount, "200")
}

func TestReportsPGExistingViewsKeepSnapshotsAndEmptyOrders(t *testing.T) {
	f := newReportsPGFixture(t)
	order := f.order(reportsPGTime("2026-02-01T10:00:00Z"), "card", "pending", 2, 1)
	emptyOrder := f.insertID("INSERT INTO food_orders(user_id) VALUES ($1) RETURNING order_id", f.userID)
	f.exec("UPDATE products SET price=999 WHERE product_id=$1", f.productA)
	for _, tc := range []struct {
		id     int64
		amount string
		items  int64
	}{{order, "45", 3}, {emptyOrder, "0", 0}} {
		var amount string
		var quantity int64
		if err := f.pool.QueryRow(f.ctx, "SELECT total_amount::text,total_items FROM v_order_totals WHERE order_id=$1", tc.id).Scan(&amount, &quantity); err != nil {
			t.Fatal(err)
		}
		reportsPGNumber(t, amount, tc.amount)
		if quantity != tc.items {
			t.Fatalf("view item count=%d, want %d", quantity, tc.items)
		}
	}
	active, err := f.svc.StartSession(f.ctx, f.db, f.userID, f.places[0], f.tariff, 60, "", "cash")
	if err != nil {
		t.Fatal(err)
	}
	f.exec("UPDATE tariffs SET price=999 WHERE tariff_id=$1", f.tariff)
	var amount string
	if err := f.pool.QueryRow(f.ctx, "SELECT total_price::text FROM v_active_sessions WHERE session_id=$1", active.SessionID).Scan(&amount); err != nil {
		t.Fatal(err)
	}
	reportsPGNumber(t, amount, "100")
	if err := f.svc.CompleteSession(f.ctx, f.db, active.SessionID); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := f.pool.QueryRow(f.ctx, "SELECT COUNT(*) FROM v_active_sessions").Scan(&count); err != nil || count != 0 {
		t.Fatalf("completed session remained active: count=%d, error=%v", count, err)
	}
}

func TestReportsPGUpgradeMatchesFreshSchemaAndCanBeReapplied(t *testing.T) {
	f := newReportsPGFixture(t)
	f.seedAccountingCases()
	var freshDefinition string
	if err := f.pool.QueryRow(f.ctx, "SELECT pg_get_viewdef('public.mv_daily_revenue'::regclass,true)").Scan(&freshDefinition); err != nil {
		t.Fatal(err)
	}
	before := reportsPGSnapshot(t, f)
	f.exec(`DROP MATERIALIZED VIEW public.mv_daily_revenue;
		CREATE MATERIALIZED VIEW public.mv_daily_revenue AS
		SELECT DATE_TRUNC('day',paid_at)::DATE AS revenue_date,purpose,method,
			COUNT(*) AS payment_count,SUM(amount)::NUMERIC(14,2) AS revenue_amount
		FROM payments WHERE status='succeeded' AND purpose IN ('session','order')
		GROUP BY DATE_TRUNC('day',paid_at)::DATE,purpose,method;
		CREATE UNIQUE INDEX uq_mv_daily_revenue_key ON public.mv_daily_revenue(revenue_date,purpose,method)`)
	for i := 0; i < 2; i++ {
		f.exec(reportsPGSQL(t, "b09_update_revenue_view.sql"))
	}
	var definition string
	if err := f.pool.QueryRow(f.ctx, "SELECT pg_get_viewdef('public.mv_daily_revenue'::regclass,true)").Scan(&definition); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(definition) != strings.TrimSpace(freshDefinition) {
		t.Fatal("upgraded MV definition differs from the fresh schema")
	}
	var amount string
	if err := f.pool.QueryRow(f.ctx, "SELECT SUM(revenue_amount)::text FROM mv_daily_revenue").Scan(&amount); err != nil {
		t.Fatal(err)
	}
	reportsPGNumber(t, amount, "305")
	var unique, populated bool
	if err := f.pool.QueryRow(f.ctx, `SELECT i.indisunique AND i.indpred IS NULL AND i.indexprs IS NULL,
		m.ispopulated FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid
		JOIN pg_matviews m ON m.matviewname='mv_daily_revenue' AND m.schemaname='public'
		WHERE c.relname='uq_mv_daily_revenue_key'`).Scan(&unique, &populated); err != nil || !unique || !populated {
		t.Fatalf("concurrent-refresh prerequisites missing: unique=%v populated=%v error=%v", unique, populated, err)
	}
	f.exec("REFRESH MATERIALIZED VIEW CONCURRENTLY public.mv_daily_revenue")
	if before != reportsPGSnapshot(t, f) {
		t.Fatal("analytics upgrade or refresh changed business records")
	}
}

func TestReportsPGExistingDemoDataRemainsCompatible(t *testing.T) {
	f := newSessionPGFixture(t, "100", "0")
	f.exec(reportsPGSQL(t, "demo_data.sql"))
	var sessionRevenue, orderRevenue, total, gross, refunded string
	if err := f.pool.QueryRow(f.ctx, `SELECT
		COALESCE(SUM(revenue_amount) FILTER (WHERE purpose='session'),0)::text,
		COALESCE(SUM(revenue_amount) FILTER (WHERE purpose='order'),0)::text,
		SUM(revenue_amount)::text,SUM(gross_revenue_amount)::text,SUM(refunded_revenue_amount)::text
		FROM mv_daily_revenue`).Scan(&sessionRevenue, &orderRevenue, &total, &gross, &refunded); err != nil {
		t.Fatal(err)
	}
	reportsPGNumber(t, sessionRevenue, "390")
	reportsPGNumber(t, orderRevenue, "100")
	reportsPGNumber(t, total, "490")
	reportsPGNumber(t, gross, "490")
	reportsPGNumber(t, refunded, "0")
	var active int
	if err := f.pool.QueryRow(f.ctx, "SELECT COUNT(*) FROM v_active_sessions").Scan(&active); err != nil || active != 1 {
		t.Fatalf("demo active sessions=%d, want1; error=%v", active, err)
	}
	var amount string
	var units int64
	if err := f.pool.QueryRow(f.ctx, "SELECT total_amount::text,total_items FROM v_order_totals").Scan(&amount, &units); err != nil {
		t.Fatal(err)
	}
	reportsPGNumber(t, amount, "100")
	if units != 1 {
		t.Fatalf("demo order units=%d, want1", units)
	}
	conn, err := f.pool.Acquire(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	results, err := conn.Conn().PgConn().Exec(f.ctx, reportsPGSQL(t, "reports.sql")).ReadAll()
	if err != nil || len(results) != 5 {
		t.Fatalf("demo reports: count=%d error=%v", len(results), err)
	}
	popular := reportsPGRows(t, results[4])
	if len(popular) != 1 || popular[0]["sku"] != "DRINK-001" || popular[0]["sold_quantity"] != "1" {
		t.Fatalf("demo best-selling products incorrect: %+v", popular)
	}
	reportsPGNumber(t, popular[0]["revenue_amount"], "100")
}

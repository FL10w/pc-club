//go:build integration

package service

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"myproject/internal/model"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func financialAuditCount(t *testing.T, f *sessionPGFixture, entity string, id int64) int {
	t.Helper()
	var count int
	if err := f.pool.QueryRow(f.ctx, `SELECT COUNT(*) FROM audit_log WHERE entity_name=$1 AND entity_id=$2`, entity, id).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func financialAuditPayment(t *testing.T, f *sessionPGFixture, clause string, id int64) int64 {
	t.Helper()
	var paymentID int64
	if err := f.pool.QueryRow(f.ctx, `SELECT payment_id FROM payments WHERE `+clause+`=$1`, id).Scan(&paymentID); err != nil {
		t.Fatal(err)
	}
	return paymentID
}

func TestAuditPGTopUpSessionAndOrdersHaveOneRowPerEvent(t *testing.T) {
	f := newOrderPGFixture(t)
	topup, err := f.balance.TopUp(f.ctx, f.db, f.userID, "10.29", "card", "b11-secret-payment-reference")
	if err != nil {
		t.Fatal(err)
	}
	if financialAuditCount(t, f.sessionPGFixture, "payments", topup.PaymentID) != 1 || financialAuditCount(t, f.sessionPGFixture, "balance_transactions", topup.TransactionID) != 1 {
		t.Fatal("top-up must audit exactly one payment and one ledger insert")
	}
	before := orderPaymentPGSnapshot(t, f)
	if result, err := f.balance.TopUp(f.ctx, f.db, f.userID, "10.29", "card", "b11-secret-payment-reference"); err != nil || !result.Replayed {
		t.Fatalf("replay: %+v %v", result, err)
	}
	if orderPaymentPGSnapshot(t, f) != before {
		t.Fatal("replay wrote extra audit rows")
	}
	session, err := f.start("balance", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	paymentID := financialAuditPayment(t, f.sessionPGFixture, "session_id", session.SessionID)
	if financialAuditCount(t, f.sessionPGFixture, "payments", paymentID) != 1 {
		t.Fatal("session payment audit missing or duplicated")
	}
	var ledgerID int64
	if err := f.pool.QueryRow(f.ctx, `SELECT transaction_id FROM balance_transactions WHERE payment_id=$1`, paymentID).Scan(&ledgerID); err != nil {
		t.Fatal(err)
	}
	if financialAuditCount(t, f.sessionPGFixture, "balance_transactions", ledgerID) != 1 {
		t.Fatal("session debit audit missing or duplicated")
	}
	for _, method := range []string{"cash", "card", "balance"} {
		product := f.product("B11-"+method, 1.29, 5)
		order := f.create(OrderLineInput{ProductID: product.ProductID, Quantity: 2})
		if _, err := f.orders.PayOrder(f.ctx, f.db, order.Order.OrderID, method); err != nil {
			t.Fatal(err)
		}
		paymentID := financialAuditPayment(t, f.sessionPGFixture, "order_id", order.Order.OrderID)
		if financialAuditCount(t, f.sessionPGFixture, "payments", paymentID) != 1 {
			t.Fatalf("%s payment audited more/less than once", method)
		}
		var count int
		if err := f.pool.QueryRow(f.ctx, `SELECT COUNT(*) FROM audit_log a JOIN balance_transactions bt
			ON a.entity_name='balance_transactions' AND a.entity_id=bt.transaction_id WHERE bt.payment_id=$1`, paymentID).Scan(&count); err != nil {
			t.Fatal(err)
		}
		want := 0
		if method == "balance" {
			want = 1
		}
		if count != want {
			t.Fatalf("%s ledger audit count=%d", method, count)
		}
		before := orderPaymentPGSnapshot(t, f)
		if _, err := f.orders.PayOrder(f.ctx, f.db, order.Order.OrderID, method); err == nil {
			t.Fatal("repeat payment accepted")
		}
		if orderPaymentPGSnapshot(t, f) != before {
			t.Fatal("repeated order payment changed the audit")
		}
	}
	var leaked bool
	if err := f.pool.QueryRow(f.ctx, `SELECT EXISTS(SELECT 1 FROM audit_log WHERE entity_name IN ('payments','balance_transactions')
		AND (COALESCE(old_data::text,'') || COALESCE(new_data::text,'')) LIKE '%b11-secret-payment-reference%')`).Scan(&leaked); err != nil || leaked {
		t.Fatalf("payment reference leaked: %v/%v", leaked, err)
	}
}

func TestAuditPGStatusRefundAndAdjustmentSnapshots(t *testing.T) {
	f := newOrderPGFixture(t)
	product := f.product("B11-REFUND", 10.29, 5)
	order := f.create(OrderLineInput{ProductID: product.ProductID, Quantity: 2})
	if _, err := f.orders.PayOrder(f.ctx, f.db, order.Order.OrderID, "balance"); err != nil {
		t.Fatal(err)
	}
	paymentID := financialAuditPayment(t, f.sessionPGFixture, "order_id", order.Order.OrderID)
	actor := f.insertID(`INSERT INTO users(username,email,password_hash) VALUES ('b11-actor','b11-actor@example.test','unused') RETURNING user_id`)
	tx, err := f.pool.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(f.ctx)
	if _, err := tx.Exec(f.ctx, `SELECT set_config('app.user_id',$1,true)`, fmt.Sprint(actor)); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(f.ctx, `UPDATE payments SET status='refunded' WHERE payment_id=$1`, paymentID); err != nil {
		t.Fatal(err)
	}
	var refundID int64
	if err := tx.QueryRow(f.ctx, `INSERT INTO balance_transactions(user_id,payment_id,transaction_type,amount,balance_after)
		VALUES ($1,$2,'refund',20.58,0) RETURNING transaction_id`, f.userID, paymentID).Scan(&refundID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(f.ctx, `UPDATE food_orders SET status='refunded' WHERE order_id=$1`, order.Order.OrderID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	var oldStatus, newStatus string
	var auditActor int64
	var changed bool
	if err := f.pool.QueryRow(f.ctx, `SELECT old_data->>'status',new_data->>'status',actor_user_id,changed_at IS NOT NULL
		FROM audit_log WHERE entity_name='payments' AND entity_id=$1 AND operation='UPDATE'`, paymentID).Scan(&oldStatus, &newStatus, &auditActor, &changed); err != nil {
		t.Fatal(err)
	}
	if oldStatus != "succeeded" || newStatus != "refunded" || auditActor != actor || !changed {
		t.Fatal("incorrect payment old/new/actor/date")
	}
	var oldNull bool
	var delta, beforeBalance, afterBalance string
	if err := f.pool.QueryRow(f.ctx, `SELECT old_data IS NULL,new_data->>'amount',new_data->>'balance_before',new_data->>'balance_after',actor_user_id
		FROM audit_log WHERE entity_name='balance_transactions' AND entity_id=$1`, refundID).Scan(&oldNull, &delta, &beforeBalance, &afterBalance, &auditActor); err != nil {
		t.Fatal(err)
	}
	if !oldNull || delta != "20.58" || beforeBalance != "79.42" || afterBalance != "100.00" || auditActor != actor {
		t.Fatalf("incorrect refund: %v %s %s %s %d", oldNull, delta, beforeBalance, afterBalance, auditActor)
	}
	if _, err := f.pool.Exec(f.ctx, `CALL adjust_user_balance($1,-0.29,100,'B11 correction',$2)`, f.userID, actor); err != nil {
		t.Fatal(err)
	}
	var reason string
	if err := f.pool.QueryRow(f.ctx, `SELECT old_data IS NULL,new_data->>'amount',new_data->>'balance_before',new_data->>'balance_after',new_data->>'reason',actor_user_id
		FROM audit_log WHERE entity_name='balance_transactions' AND new_data->>'transaction_type'='adjustment'`).Scan(&oldNull, &delta, &beforeBalance, &afterBalance, &reason, &auditActor); err != nil {
		t.Fatal(err)
	}
	if !oldNull || delta != "-0.29" || beforeBalance != "100.00" || afterBalance != "99.71" || reason != "B11 correction" || auditActor != actor {
		t.Fatal("adjustment snapshot/reason/actor incorrect")
	}
	// No-op updates and failed retries must not produce new history rows.
	beforeCount := financialAuditCount(t, f.sessionPGFixture, "payments", paymentID)
	f.exec(`UPDATE payments SET status=status WHERE payment_id=$1`, paymentID)
	if beforeCount != financialAuditCount(t, f.sessionPGFixture, "payments", paymentID) {
		t.Fatal("no-op payment update wrote an extra audit")
	}
}

func TestAuditPGFailureRollsBackEveryFinancialOperation(t *testing.T) {
	for _, operation := range []string{"topup", "session", "order", "adjustment", "refund"} {
		t.Run(operation, func(t *testing.T) {
			f := newOrderPGFixture(t)
			product := f.product("B11-FAIL", 10, 5)
			order := f.create(OrderLineInput{ProductID: product.ProductID, Quantity: 1})
			if operation == "refund" {
				if _, err := f.orders.PayOrder(f.ctx, f.db, order.Order.OrderID, "balance"); err != nil {
					t.Fatal(err)
				}
			}
			f.exec(`CREATE FUNCTION b11_fail_audit() RETURNS TRIGGER LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'B11 mandatory audit failed'; END; $$`)
			f.exec(`CREATE TRIGGER b11_fail BEFORE INSERT ON audit_log FOR EACH ROW
				WHEN (NEW.entity_name IN ('payments','balance_transactions')) EXECUTE FUNCTION b11_fail_audit()`)
			before := orderPaymentPGSnapshot(t, f)
			var err error
			switch operation {
			case "topup":
				_, err = f.balance.TopUp(f.ctx, f.db, f.userID, "10", "card", "b11-failed-topup")
			case "session":
				_, err = f.start("balance", "", 0)
			case "order":
				_, err = f.orders.PayOrder(f.ctx, f.db, order.Order.OrderID, "balance")
			case "adjustment":
				_, err = f.pool.Exec(f.ctx, `CALL adjust_user_balance($1,1,100,'B11 failure',NULL)`, f.userID)
			case "refund":
				paymentID := financialAuditPayment(t, f.sessionPGFixture, "order_id", order.Order.OrderID)
				_, err = f.pool.Exec(f.ctx, `UPDATE payments SET status='refunded' WHERE payment_id=$1`, paymentID)
			}
			if err == nil {
				t.Fatal("operation ignored mandatory audit failure")
			}
			if before != orderPaymentPGSnapshot(t, f) {
				t.Fatal("audit failure left partial financial writes")
			}
		})
	}
}

func TestAuditPGHistoryIsProtectedAndActorDeletionRemainsCompatible(t *testing.T) {
	f := newSessionPGFixture(t, "100", "0")
	if _, err := f.balance.TopUp(f.ctx, f.db, f.userID, "10", "cash", "b11-protected"); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{`UPDATE audit_log SET new_data='{}' WHERE entity_name='payments'`, `DELETE FROM audit_log WHERE entity_name='payments'`, `TRUNCATE audit_log`} {
		_, err := f.pool.Exec(f.ctx, query)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Fatalf("history mutation not rejected properly: %s: %v", query, err)
		}
	}
	actor := f.insertID(`INSERT INTO users(username,email,password_hash) VALUES ('b11-delete-actor','b11-delete-actor@example.test','unused') RETURNING user_id`)
	if _, err := f.pool.Exec(f.ctx, `CALL adjust_user_balance($1,1,10,'actor deletion',$2)`, f.userID, actor); err != nil {
		t.Fatal(err)
	}
	var snapshot string
	if err := f.pool.QueryRow(f.ctx, `SELECT (to_jsonb(a)-'actor_user_id')::text FROM audit_log a WHERE actor_user_id=$1`, actor).Scan(&snapshot); err != nil {
		t.Fatal(err)
	}
	if err := NewUserUseCase(repository.NewUserRepository(), repository.NewAuditRepository(), 4).DeleteUser(f.ctx, f.db, actor); err != nil {
		t.Fatalf("audit actor FK cleanup broke user deletion: %v", err)
	}
	var after string
	var actorNull bool
	if err := f.pool.QueryRow(f.ctx, `SELECT (to_jsonb(a)-'actor_user_id')::text,actor_user_id IS NULL FROM audit_log a
		WHERE entity_name='balance_transactions' AND new_data->>'reason'='actor deletion'`).Scan(&after, &actorNull); err != nil {
		t.Fatal(err)
	}
	if !actorNull || after != snapshot {
		t.Fatal("actor removal changed financial history")
	}
}

func TestAuditPGReadFilteringPaginationAndLegacyRedaction(t *testing.T) {
	f := newSessionPGFixture(t, "100", "0")
	// Simulate a pre-B11 row. Only this isolated test DB temporarily skips the
	// insert sanitizer; existing history must remain immutable after upgrade.
	f.exec(`ALTER TABLE audit_log DISABLE TRIGGER trg_prepare_audit_entry`)
	legacyID := f.insertID(`INSERT INTO audit_log(entity_name,entity_id,operation,new_data,changed_at)
		VALUES ('payments',101,'INSERT','{"payment_id":101,"amount":10.29,"external_reference":"legacy-secret","password_hash":"legacy-hash"}','2099-01-01Z') RETURNING audit_id`)
	f.exec(`ALTER TABLE audit_log ENABLE TRIGGER trg_prepare_audit_entry`)
	secondID := f.insertID(`INSERT INTO audit_log(entity_name,entity_id,operation,new_data,changed_at)
		VALUES ('payments',102,'INSERT','{"payment_id":102,"amount":-0.29}','2099-01-01Z') RETURNING audit_id`)
	f.exec(`INSERT INTO audit_log(entity_name,entity_id,operation,new_data,changed_at)
		VALUES ('balance_transactions',999,'INSERT','{"transaction_id":999,"amount":1}','2098-01-01Z')`)
	svc := NewAuditUseCase(repository.NewAuditRepository())
	entries, err := svc.ListFinancial(f.ctx, f.db, "payments", 1, 0)
	if err != nil || len(entries) != 1 || entries[0].AuditID != secondID {
		t.Fatalf("newest ID tie-break: %+v %v", entries, err)
	}
	entries, err = svc.ListFinancial(f.ctx, f.db, "payments", 1, 1)
	if err != nil || len(entries) != 1 || entries[0].AuditID != legacyID {
		t.Fatalf("pagination: %+v %v", entries, err)
	}
	if strings.Contains(entries[0].NewData, "legacy") || strings.Contains(entries[0].NewData, "password") {
		t.Fatal("legacy secrets exposed")
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal([]byte(entries[0].NewData), &payload); err != nil || string(payload["amount"]) != "10.29" {
		t.Fatal("money precision changed during redaction")
	}
	var stored string
	if err := f.pool.QueryRow(f.ctx, `SELECT new_data::text FROM audit_log WHERE audit_id=$1`, legacyID).Scan(&stored); err != nil || !strings.Contains(stored, "legacy-secret") {
		t.Fatal("read rewrote historical data")
	}
	entries, err = svc.ListFinancial(f.ctx, f.db, "", 100, 0)
	if err != nil || len(entries) != 3 {
		t.Fatalf("financial scope: %d %v", len(entries), err)
	}
	entries, err = svc.ListFinancial(f.ctx, f.db, "", 50, 99)
	if err != nil || len(entries) != 0 {
		t.Fatalf("empty page: %v %v", entries, err)
	}
	// Sanitize recursively on storage, including audit written through Go.
	entry := &model.AuditLog{EntityName: "test", EntityID: 1, Operation: "INSERT", NewData: `{"password":"hidden","nested":[{"token":"hidden","safe":true}],"safe":1}`, ActorUserID: sql.NullInt64{}}
	entry.ChangedAt = time.Now().UTC()
	if err := repository.NewAuditRepository().Log(f.ctx, f.db, entry); err != nil {
		t.Fatal(err)
	}
	if err := f.pool.QueryRow(f.ctx, `SELECT new_data::text FROM audit_log WHERE entity_name='test'`).Scan(&stored); err != nil || strings.Contains(stored, "hidden") || !strings.Contains(stored, "safe") {
		t.Fatalf("recursive sanitizer: %s %v", stored, err)
	}
	// Upgrade is idempotent and does not backfill/rewrite the old history.
	script, err := os.ReadFile(filepath.Join("..", "..", "SQL_Scripts", "b11_financial_audit.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, string(script), pgx.QueryExecModeSimpleProtocol); err != nil {
		t.Fatal(err)
	}
	if financialAuditCount(t, f, "payments", 101) != 1 {
		t.Fatal("reinstall duplicated audit history")
	}
}

func TestAuditPGStartupRequiresEnabledAuditTriggers(t *testing.T) {
	f := newSessionPGFixture(t, "100", "0")
	repo := repository.NewAuditRepository()
	if err := repo.VerifyFinancialAudit(f.ctx, f.db); err != nil {
		t.Fatal(err)
	}
	for _, trigger := range []struct{ table, name string }{
		{"payments", "trg_audit_payments"},
		{"balance_transactions", "trg_audit_balance_transactions"},
		{"audit_log", "trg_prepare_audit_entry"},
		{"audit_log", "trg_protect_audit_history"},
		{"audit_log", "trg_protect_audit_truncate"},
	} {
		f.exec("ALTER TABLE " + trigger.table + " DISABLE TRIGGER " + trigger.name)
		if err := repo.VerifyFinancialAudit(f.ctx, f.db); err == nil || !strings.Contains(err.Error(), "b11_financial_audit.sql") {
			t.Fatalf("missing %s must prevent startup: %v", trigger.name, err)
		}
		f.exec("ALTER TABLE " + trigger.table + " ENABLE TRIGGER " + trigger.name)
	}
	if err := repo.VerifyFinancialAudit(f.ctx, f.db); err != nil {
		t.Fatal(err)
	}
}

func TestAuditPGPendingStatusAndDeleteHaveBeforeAfterData(t *testing.T) {
	f := newSessionPGFixture(t, "100", "0")
	id := f.insertID(`INSERT INTO payments(user_id,amount,purpose,method,status) VALUES ($1,1,'topup','cash','pending') RETURNING payment_id`, f.userID)
	f.exec(`UPDATE payments SET status='failed' WHERE payment_id=$1`, id)
	var oldStatus, newStatus string
	var unknownActor bool
	if err := f.pool.QueryRow(f.ctx, `SELECT old_data->>'status',new_data->>'status',actor_user_id IS NULL
		FROM audit_log WHERE entity_name='payments' AND entity_id=$1 AND operation='UPDATE'`, id).Scan(&oldStatus, &newStatus, &unknownActor); err != nil {
		t.Fatal(err)
	}
	if oldStatus != "pending" || newStatus != "failed" || !unknownActor {
		t.Fatal("pending transition snapshots or unknown actor incorrect")
	}
	pending := f.insertID(`INSERT INTO payments(user_id,amount,purpose,method,status) VALUES ($1,1,'topup','cash','pending') RETURNING payment_id`, f.userID)
	f.exec(`DELETE FROM payments WHERE payment_id=$1`, pending)
	var newNull bool
	if err := f.pool.QueryRow(f.ctx, `SELECT old_data->>'status',new_data IS NULL FROM audit_log
		WHERE entity_name='payments' AND entity_id=$1 AND operation='DELETE'`, pending).Scan(&oldStatus, &newNull); err != nil {
		t.Fatal(err)
	}
	if oldStatus != "pending" || !newNull || financialAuditCount(t, f, "payments", pending) != 2 {
		t.Fatal("pending deletion audit incorrect")
	}
}

func TestAuditPGAdjustmentRestoresTransactionLocalActorAndReason(t *testing.T) {
	f := newSessionPGFixture(t, "100", "0")
	actor := f.insertID(`INSERT INTO users(username,email,password_hash) VALUES ('b11-context-actor','b11-context@example.test','unused') RETURNING user_id`)
	conn, err := f.pool.Acquire(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	tx, err := conn.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(f.ctx)
	if _, err := tx.Exec(f.ctx, `SELECT set_config('app.user_id',$1,true),set_config('app.audit_reason','outer context',true)`, fmt.Sprint(f.userID)); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(f.ctx, `CALL adjust_user_balance($1,1,0,'inner context',$2)`, f.userID, actor); err != nil {
		t.Fatal(err)
	}
	var restoredActor, restoredReason string
	if err := tx.QueryRow(f.ctx, `SELECT current_setting('app.user_id',true),current_setting('app.audit_reason',true)`).Scan(&restoredActor, &restoredReason); err != nil {
		t.Fatal(err)
	}
	if restoredActor != fmt.Sprint(f.userID) || restoredReason != "outer context" {
		t.Fatal("procedure leaked its actor/reason to following actions")
	}
	if err := tx.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(f.ctx, `SELECT COALESCE(current_setting('app.user_id',true),''),COALESCE(current_setting('app.audit_reason',true),'')`).Scan(&restoredActor, &restoredReason); err != nil {
		t.Fatal(err)
	}
	if restoredActor != "" || restoredReason != "" {
		t.Fatal("transaction-local audit context leaked to pooled connection")
	}
}

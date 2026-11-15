//go:build integration

package service

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestB10SQLFinancialRegression(t *testing.T) {
	f := newSessionPGFixture(t, "100", "0")
	script, err := os.ReadFile(filepath.Join("..", "..", "SQL_Scripts", "tests", "b10_financial_tests.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, string(script), pgx.QueryExecModeSimpleProtocol); err != nil {
		t.Fatalf("B10 SQL regression script: %v", err)
	}
	var count int
	if err := f.pool.QueryRow(f.ctx, `SELECT COUNT(*) FROM users WHERE username IN ('b10-sql-tests','b10-poor-tests')`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("SQL test fixtures survived ROLLBACK: %d", count)
	}
}

func TestB10ObjectsInstallIdempotently(t *testing.T) {
	f := newSessionPGFixture(t, "100", "0")
	for pass := 0; pass < 2; pass++ {
		for _, name := range []string{"b10_routines.sql", "b10_integrity.sql"} {
			script, err := os.ReadFile(filepath.Join("..", "..", "SQL_Scripts", name))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.pool.Exec(f.ctx, string(script), pgx.QueryExecModeSimpleProtocol); err != nil {
				t.Fatalf("install %s, pass %d: %v", name, pass+1, err)
			}
		}
	}
	var triggers, routines int
	if err := f.pool.QueryRow(f.ctx, `SELECT COUNT(*) FROM pg_trigger
		WHERE NOT tgisinternal AND tgname IN ('trg_apply_balance_transaction',
		'trg_update_stock_on_order_status','trg_require_balance_ledger_for_payment',
		'trg_protect_payment_history')`).Scan(&triggers); err != nil {
		t.Fatal(err)
	}
	if err := f.pool.QueryRow(f.ctx, `SELECT COUNT(*) FROM pg_proc p
		JOIN pg_namespace n ON n.oid=p.pronamespace WHERE n.nspname='public'
		AND ((p.proname IN ('assert_user_balance','get_financial_statistics') AND p.prokind='f')
		OR (p.proname='adjust_user_balance' AND p.prokind='p'))`).Scan(&routines); err != nil {
		t.Fatal(err)
	}
	if triggers != 4 || routines != 3 {
		t.Fatalf("unexpected object counts: triggers=%d, routines=%d", triggers, routines)
	}
}

func TestB10ConcurrentAdjustmentsUseExpectedBalance(t *testing.T) {
	f := newSessionPGFixture(t, "100", "0")
	const requests = 8
	start := make(chan struct{})
	errorsCh := make(chan error, requests)
	var workers sync.WaitGroup
	for i := 0; i < requests; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			_, err := f.pool.Exec(f.ctx, `CALL adjust_user_balance($1,10,0,'concurrent B10 correction',$1)`, f.userID)
			errorsCh <- err
		}()
	}
	close(start)
	workers.Wait()
	close(errorsCh)
	succeeded, rejected := 0, 0
	for err := range errorsCh {
		if err == nil {
			succeeded++
			continue
		}
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "40001" {
			t.Fatalf("unexpected concurrent adjustment error: %v", err)
		}
		rejected++
	}
	var balance string
	var entries, audits int
	if err := f.pool.QueryRow(f.ctx, `SELECT balance::text,
		(SELECT COUNT(*) FROM balance_transactions WHERE user_id=$1),
		(SELECT COUNT(*) FROM audit_log WHERE entity_name='balance_transactions' AND actor_user_id=$1)
		FROM users WHERE user_id=$1`, f.userID).Scan(&balance, &entries, &audits); err != nil {
		t.Fatal(err)
	}
	if succeeded != 1 || rejected != requests-1 || balance != "10.00" || entries != 1 || audits != 1 {
		t.Fatalf("concurrent correction: success=%d rejected=%d balance=%s ledger=%d audit=%d",
			succeeded, rejected, balance, entries, audits)
	}
}

func TestB10ConcurrentDuplicateLedgerCannotApplyTwice(t *testing.T) {
	f := newSessionPGFixture(t, "100", "0")
	paymentID := f.insertID(`INSERT INTO payments(user_id,amount,purpose,method,status)
		VALUES ($1,10,'topup','card','pending') RETURNING payment_id`, f.userID)
	const requests = 8
	start := make(chan struct{})
	errorsCh := make(chan error, requests)
	var workers sync.WaitGroup
	for i := 0; i < requests; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			tx, err := f.pool.Begin(f.ctx)
			if err != nil {
				errorsCh <- err
				return
			}
			defer tx.Rollback(f.ctx)
			if _, err := tx.Exec(f.ctx, `SELECT user_id FROM users WHERE user_id=$1 FOR UPDATE`, f.userID); err != nil {
				errorsCh <- err
				return
			}
			if _, err := tx.Exec(f.ctx, `UPDATE payments SET status='succeeded',paid_at=COALESCE(paid_at,CURRENT_TIMESTAMP)
				WHERE payment_id=$1`, paymentID); err != nil {
				errorsCh <- err
				return
			}
			if _, err := tx.Exec(f.ctx, `INSERT INTO balance_transactions(user_id,payment_id,transaction_type,amount,balance_after)
				VALUES ($1,$2,'topup',10,0) ON CONFLICT DO NOTHING`, f.userID, paymentID); err != nil {
				errorsCh <- err
				return
			}
			errorsCh <- tx.Commit(f.ctx)
		}()
	}
	close(start)
	workers.Wait()
	close(errorsCh)
	succeeded, rejected := 0, 0
	for err := range errorsCh {
		if err == nil {
			succeeded++
			continue
		}
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "23505" || pgErr.ConstraintName != "uq_balance_transaction_once_per_payment_type" {
			t.Fatalf("unexpected duplicate-ledger error: %v", err)
		}
		rejected++
	}
	var balance string
	var entries int
	if err := f.pool.QueryRow(f.ctx, `SELECT balance::text,
		(SELECT COUNT(*) FROM balance_transactions WHERE payment_id=$2)
		FROM users WHERE user_id=$1`, f.userID, paymentID).Scan(&balance, &entries); err != nil {
		t.Fatal(err)
	}
	if succeeded != 1 || rejected != requests-1 || balance != "10.00" || entries != 1 {
		t.Fatalf("concurrent ledger insert: success=%d rejected=%d balance=%s ledger=%d", succeeded, rejected, balance, entries)
	}
}

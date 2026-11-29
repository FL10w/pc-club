//go:build integration

package service_test

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"myproject/internal/database"

	"github.com/jackc/pgx/v5"
)

// The test deliberately inverts two owner locks after writing real financial
// data. PostgreSQL must detect a genuine deadlock, roll back one full attempt,
// and let the service retry it without retaining its first payment/debit/audit.
type retryPGCommitGate struct {
	database.DB
	owner, otherUser int64
	ready            chan<- struct{}
	release          <-chan struct{}
	calls            atomic.Int32
}

func (g *retryPGCommitGate) BeginTx(ctx context.Context, opts pgx.TxOptions) (pgx.Tx, error) {
	tx, err := g.DB.(interface {
		BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error)
	}).BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &retryPGCommitTx{Tx: tx, gate: g}, nil
}

type retryPGCommitTx struct {
	pgx.Tx
	gate *retryPGCommitGate
}

func (tx *retryPGCommitTx) Commit(ctx context.Context) error {
	g := tx.gate
	var audited int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM sessions s
		JOIN payments p ON p.session_id=s.session_id
		JOIN balance_transactions b ON b.payment_id=p.payment_id
		JOIN audit_log sa ON sa.entity_name='sessions' AND sa.entity_id=s.session_id
		JOIN audit_log pa ON pa.entity_name='payments' AND pa.entity_id=p.payment_id
		JOIN audit_log ba ON ba.entity_name='balance_transactions' AND ba.entity_id=b.transaction_id
		WHERE s.user_id=$1`, g.owner).Scan(&audited); err != nil {
		return err
	}
	if audited != 1 {
		return fmt.Errorf("before commit, expected one fully audited session for user %d, got %d", g.owner, audited)
	}
	if g.calls.Add(1) == 1 {
		g.ready <- struct{}{}
		select {
		case <-g.release:
		case <-ctx.Done():
			return ctx.Err()
		}
		var id int64
		if err := tx.QueryRow(ctx, "SELECT user_id FROM users WHERE user_id=$1 FOR UPDATE", g.otherUser).Scan(&id); err != nil {
			return err
		}
	}
	return tx.Tx.Commit(ctx)
}

func TestTransactionRetryPGRealDeadlockRollsBackPaymentAndWalletBeforeRetry(t *testing.T) {
	f := newSessionPGFixture(t, "75", "200")
	other := newFixtureUser(t, f, "a09-deadlock")
	if _, err := f.balance.TopUp(f.ctx, f.db, other, "200", "card", "a09-deadlock-funding"); err != nil {
		t.Fatal(err)
	}
	ready, release := make(chan struct{}, 2), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	gates := []*retryPGCommitGate{
		{DB: f.db, owner: f.userID, otherUser: other, ready: ready, release: release},
		{DB: f.db, owner: other, otherUser: f.userID, ready: ready, release: release},
	}
	owners := []int64{f.userID, other}
	results := make(chan error, 2)
	for i := range owners {
		go func(i int) {
			_, err := f.svc.StartSession(f.ctx, gates[i], owners[i], f.places[i], f.tariff, 60, "", "balance")
			results <- err
		}(i)
	}
	for range 2 {
		select {
		case <-ready:
		case <-f.ctx.Done():
			t.Fatal("operations did not reach financial audit before deadlock")
		}
	}
	unblock()
	for range 2 {
		if err := awaitCompetingTransaction(t, f.ctx, results); err != nil {
			t.Fatalf("deadlock victim was not recovered: %v", err)
		}
	}
	if attempts := gates[0].calls.Load() + gates[1].calls.Load(); attempts != 3 {
		t.Fatalf("expected one aborted financial attempt plus two successful attempts, got %d", attempts)
	}
	var sessions, payments, ledger, sessionAudits, paymentAudits, ledgerAudits int
	if err := f.pool.QueryRow(f.ctx, `SELECT
		(SELECT count(*) FROM sessions),
		(SELECT count(*) FROM payments WHERE purpose='session'),
		(SELECT count(*) FROM balance_transactions WHERE transaction_type='session_payment'),
		(SELECT count(*) FROM audit_log WHERE entity_name='sessions'),
		(SELECT count(*) FROM audit_log WHERE entity_name='payments' AND new_data->>'purpose'='session'),
		(SELECT count(*) FROM audit_log WHERE entity_name='balance_transactions' AND new_data->>'transaction_type'='session_payment')`).
		Scan(&sessions, &payments, &ledger, &sessionAudits, &paymentAudits, &ledgerAudits); err != nil ||
		sessions != 2 || payments != 2 || ledger != 2 || sessionAudits != 2 || paymentAudits != 2 || ledgerAudits != 2 {
		t.Fatalf("aborted financial history remained: sessions/payments/ledger=%d/%d/%d audits=%d/%d/%d err=%v",
			sessions, payments, ledger, sessionAudits, paymentAudits, ledgerAudits, err)
	}
	for _, owner := range owners {
		var balance string
		if err := f.pool.QueryRow(f.ctx, "SELECT balance::text FROM users WHERE user_id=$1", owner).Scan(&balance); err != nil || balance != "125.00" {
			t.Fatalf("owner %d balance=%s err=%v", owner, balance, err)
		}
	}
	f.exec("SELECT assert_user_balance(user_id) FROM users")
}

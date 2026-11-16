//go:build integration

package service

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/repository"
)

// The test deliberately inverts two owner locks after writing real financial
// data. PostgreSQL must detect a genuine deadlock, roll back one full attempt,
// and let the service retry it without retaining its first payment/debit/audit.
type retryPGAuditGate struct {
	repository.AuditRepository
	otherUser int64
	ready     chan<- struct{}
	release   <-chan struct{}
	calls     atomic.Int32
}

func (r *retryPGAuditGate) Log(ctx context.Context, db database.DB, entry *model.AuditLog) error {
	if err := r.AuditRepository.Log(ctx, db, entry); err != nil {
		return err
	}
	if r.calls.Add(1) != 1 {
		return nil
	}
	r.ready <- struct{}{}
	select {
	case <-r.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	var id int64
	return db.QueryRow(ctx, "SELECT user_id FROM users WHERE user_id=$1 FOR UPDATE", r.otherUser).Scan(&id)
}

func TestTransactionRetryPGRealDeadlockRollsBackPaymentAndWalletBeforeRetry(t *testing.T) {
	f := newSessionPGFixture(t, "75", "200")
	other := reservationPGOtherUser(t, f, "a09-deadlock")
	if _, err := f.balance.TopUp(f.ctx, f.db, other, "200", "card", "a09-deadlock-funding"); err != nil {
		t.Fatal(err)
	}
	ready, release := make(chan struct{}, 2), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	gates := []*retryPGAuditGate{
		{AuditRepository: repository.NewAuditRepository(), otherUser: other, ready: ready, release: release},
		{AuditRepository: repository.NewAuditRepository(), otherUser: f.userID, ready: ready, release: release},
	}
	owners := []int64{f.userID, other}
	results := make(chan error, 2)
	for i := range owners {
		svc := NewSessionUseCase(repository.NewSessionRepository(), repository.NewUserRepository(), repository.NewTariffRepository(), repository.NewZoneRepository(), repository.NewMoneyRepository(), gates[i])
		go func(i int) {
			_, err := svc.StartSession(f.ctx, f.db, owners[i], f.places[i], f.tariff, 60, "", "balance")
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
		if err := waitPlacePGResult(t, f.ctx, results); err != nil {
			t.Fatalf("deadlock victim was not recovered: %v", err)
		}
	}
	if attempts := gates[0].calls.Load() + gates[1].calls.Load(); attempts != 3 {
		t.Fatalf("expected one aborted financial attempt plus two successful attempts, got %d", attempts)
	}
	var sessions, payments, ledger, audits int
	if err := f.pool.QueryRow(f.ctx, `SELECT (SELECT count(*) FROM sessions),(SELECT count(*) FROM payments WHERE purpose='session'),(SELECT count(*) FROM balance_transactions WHERE transaction_type='session_payment'),(SELECT count(*) FROM audit_log WHERE entity_name='sessions')`).Scan(&sessions, &payments, &ledger, &audits); err != nil || sessions != 2 || payments != 2 || ledger != 2 || audits != 2 {
		t.Fatalf("aborted financial history remained: sessions/payments/ledger/audit=%d/%d/%d/%d err=%v", sessions, payments, ledger, audits, err)
	}
	for _, owner := range owners {
		var balance string
		if err := f.pool.QueryRow(f.ctx, "SELECT balance::text FROM users WHERE user_id=$1", owner).Scan(&balance); err != nil || balance != "125.00" {
			t.Fatalf("owner %d balance=%s err=%v", owner, balance, err)
		}
	}
	f.exec("SELECT assert_user_balance(user_id) FROM users")
}

//go:build integration

package service

import (
	"errors"
	"reflect"
	"testing"

	"myproject/internal/model"
	"myproject/internal/money"

	"github.com/jackc/pgx/v5"
)

func TestBalanceHistoryPGSortsFiltersPaginatesAndDoesNotWrite(t *testing.T) {
	// The existing fixture creates an isolated random database. Funding and
	// session payment exercise the actual B03/B04 PostgreSQL triggers.
	f := newSessionPGFixture(t, "75", "100")
	if _, err := f.start("balance", "", 0); err != nil {
		t.Fatal(err)
	}
	// Explicit equal timestamps verify the transaction_id DESC tie-breaker.
	positiveAdjustment := f.insertID(`INSERT INTO balance_transactions
		(user_id,transaction_type,amount,balance_after,created_at)
		VALUES ($1,'adjustment',1.25,0,'2099-01-01T00:00:00Z') RETURNING transaction_id`, f.userID)
	negativeAdjustment := f.insertID(`INSERT INTO balance_transactions
		(user_id,transaction_type,amount,balance_after,created_at)
		VALUES ($1,'adjustment',-0.25,0,'2099-01-01T00:00:00Z') RETURNING transaction_id`, f.userID)
	otherUser := f.insertID(`INSERT INTO users(username,email,password_hash)
		VALUES ('other-history','other-history@example.test','unused') RETURNING user_id`)
	if _, err := f.balance.TopUp(f.ctx, f.db, otherUser, "50", "cash", "other-user-history"); err != nil {
		t.Fatal(err)
	}
	before := balanceHistoryPGSnapshot(t, f)

	// PostgreSQL itself rejects writes in this transaction, so the history
	// service must remain usable through read-only DB access.
	tx, err := f.pool.BeginTx(f.ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(f.ctx)
	entries, err := f.balance.ListTransactions(f.ctx, tx, f.userID, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 4 {
		t.Fatalf("got %d user operations, want 4", len(entries))
	}
	if entries[0].TransactionID != negativeAdjustment || entries[1].TransactionID != positiveAdjustment {
		t.Fatal("equal timestamps must be ordered by descending transaction ID")
	}
	for i, entry := range entries {
		if entry.UserID != f.userID {
			t.Fatal("history contains an operation belonging to another user")
		}
		if i > 0 {
			previous := entries[i-1]
			if previous.CreatedAt.Before(entry.CreatedAt) ||
				(previous.CreatedAt.Equal(entry.CreatedAt) && previous.TransactionID < entry.TransactionID) {
				t.Fatal("history is not ordered by created_at DESC, transaction_id DESC")
			}
		}
	}
	for i, want := range []struct {
		kind, amount, balance string
		payment               bool
	}{
		{"adjustment", "-0.25", "26.00", false},
		{"adjustment", "1.25", "26.25", false},
		{"session_payment", "-75.00", "25.00", true},
		{"topup", "100.00", "100.00", true},
	} {
		entry := entries[i]
		if entry.TransactionType != want.kind || money.Format(entry.Amount) != want.amount ||
			money.Format(entry.BalanceAfter) != want.balance || entry.PaymentID.Valid != want.payment {
			t.Fatalf("operation %d: got type=%s amount=%s balance_after=%s linked_payment=%v",
				i, entry.TransactionType, money.Format(entry.Amount), money.Format(entry.BalanceAfter), entry.PaymentID.Valid)
		}
	}
	for _, page := range []struct {
		limit, offset int
		want          []model.BalanceTransaction
	}{
		{2, 0, entries[:2]},
		{2, 2, entries[2:]},
		{1, 1, entries[1:2]},
		{2, 100, []model.BalanceTransaction{}},
	} {
		got, err := f.balance.ListTransactions(f.ctx, tx, f.userID, page.limit, page.offset)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, page.want) {
			t.Fatalf("incorrect history page for limit=%d offset=%d: got %d operations, want %d",
				page.limit, page.offset, len(got), len(page.want))
		}
	}
	otherHistory, err := f.balance.ListTransactions(f.ctx, tx, otherUser, 50, 0)
	if err != nil || len(otherHistory) != 1 {
		t.Fatalf("other user history: got %d operations, error=%v", len(otherHistory), err)
	}
	if otherHistory[0].UserID != otherUser || money.Format(otherHistory[0].Amount) != "50.00" {
		t.Fatal("other user's history is not isolated")
	}
	if err := tx.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	if after := balanceHistoryPGSnapshot(t, f); before != after {
		t.Fatal("reading history changed users, payments, sessions, ledger entries, or audit records")
	}
}

func TestBalanceHistoryPGEmptyAndMissingUsers(t *testing.T) {
	f := newSessionPGFixture(t, "75", "0")
	entries, err := f.balance.ListTransactions(f.ctx, f.db, f.userID, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if entries == nil || len(entries) != 0 {
		t.Fatalf("user without operations must receive an allocated empty slice; got %#v", entries)
	}
	if _, err := f.balance.ListTransactions(f.ctx, f.db, f.userID+1000, 50, 0); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("missing user: got %v, want ErrUserNotFound", err)
	}
}

func balanceHistoryPGSnapshot(t *testing.T, f *sessionPGFixture) string {
	t.Helper()
	var snapshot string
	err := f.pool.QueryRow(f.ctx, `SELECT jsonb_build_object(
		'users', (SELECT jsonb_agg(to_jsonb(u) ORDER BY u.user_id) FROM users u),
		'payments', (SELECT jsonb_agg(to_jsonb(p) ORDER BY p.payment_id) FROM payments p),
		'ledger', (SELECT jsonb_agg(to_jsonb(b) ORDER BY b.transaction_id) FROM balance_transactions b),
		'sessions', (SELECT jsonb_agg(to_jsonb(s) ORDER BY s.session_id) FROM sessions s),
		'audit', (SELECT jsonb_agg(to_jsonb(a) ORDER BY a.audit_id) FROM audit_log a)
	)::text`).Scan(&snapshot)
	if err != nil {
		t.Fatal(err)
	}
	return snapshot
}

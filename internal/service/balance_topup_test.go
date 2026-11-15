package service

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/money"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5"
)

type topUpUnitUsers struct {
	repository.UserRepository
	h *topUpUnitHarness
}

func (r topUpUnitUsers) GetByIDForUpdate(_ context.Context, db database.DB, id int64) (*model.User, error) {
	r.h.record(db, "lock user")
	if id != 7 {
		r.h.t.Fatal("top-up locked another user")
	}
	user := r.h.user
	return &user, r.h.userErr
}

type topUpUnitMoney struct {
	repository.MoneyRepository
	h *topUpUnitHarness
}

func (r topUpUnitMoney) CreatePaymentOnce(_ context.Context, db database.DB, payment *model.Payment) (bool, error) {
	r.h.record(db, "create payment")
	payment.PaymentID = 10
	r.h.payment = *payment
	return r.h.created, r.h.paymentErr
}
func (r topUpUnitMoney) GetPaymentByReference(_ context.Context, db database.DB, key string) (*model.Payment, error) {
	r.h.record(db, "original payment")
	if key != "b12-topup" {
		r.h.t.Fatal("incorrect idempotency reference lookup")
	}
	payment := r.h.previous
	return &payment, r.h.previousErr
}
func (r topUpUnitMoney) GetBalanceTransactionByPayment(_ context.Context, db database.DB, id int64, kind string) (*model.BalanceTransaction, error) {
	r.h.record(db, "original ledger")
	if id != 10 || kind != "topup" {
		r.h.t.Fatal("replay read another payment or transaction type")
	}
	ledger := r.h.originalLedger
	return &ledger, r.h.previousLedgerErr
}
func (r topUpUnitMoney) CreateBalanceTransaction(_ context.Context, db database.DB, ledger *model.BalanceTransaction) (int64, error) {
	r.h.record(db, "create ledger")
	ledger.BalanceAfter = 88.77
	r.h.ledger = *ledger
	r.h.ledgerWrites++
	return 11, r.h.ledgerErr
}

type topUpUnitHarness struct {
	t                                                              *testing.T
	db                                                             *accountUnitDB
	tx                                                             *accountUnitTx
	svc                                                            BalanceUseCase
	user                                                           model.User
	payment, previous                                              model.Payment
	ledger, originalLedger                                         model.BalanceTransaction
	events                                                         []string
	created                                                        bool
	ledgerWrites                                                   int
	userErr, paymentErr, previousErr, previousLedgerErr, ledgerErr error
}

func newTopUpUnitHarness(t *testing.T) *topUpUnitHarness {
	t.Helper()
	h := &topUpUnitHarness{t: t, tx: &accountUnitTx{}, created: true, user: model.User{UserID: 7, Balance: 1.01, Status: "active"},
		previous:       model.Payment{PaymentID: 10, UserID: 7, Amount: 0.29, Purpose: "topup", Method: "card", Status: "succeeded"},
		originalLedger: model.BalanceTransaction{TransactionID: 11, UserID: 7, Amount: 0.29, BalanceAfter: 0.29, TransactionType: "topup"}}
	h.db = &accountUnitDB{tx: h.tx}
	// Financial audit belongs to SQL triggers. A Go Log call on this empty
	// embedded interface would panic, revealing an accidental duplicate writer.
	h.svc = NewBalanceUseCase(topUpUnitUsers{h: h}, topUpUnitMoney{h: h}, struct{ repository.AuditRepository }{})
	return h
}
func (h *topUpUnitHarness) record(db database.DB, event string) {
	h.t.Helper()
	if db != h.tx {
		h.t.Fatalf("%s used a connection outside the transaction", event)
	}
	h.events = append(h.events, event)
}
func (h *topUpUnitHarness) topUp() (*TopUpResult, error) {
	return h.svc.TopUp(context.Background(), h.db, 7, "0.29", "card", "b12-topup")
}

func TestTopUpLocksUserAndUsesTriggerBalanceWithoutDuplicateGoAudit(t *testing.T) {
	h := newTopUpUnitHarness(t)
	result, err := h.topUp()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(h.events, []string{"lock user", "create payment", "create ledger"}) {
		t.Fatalf("wrong transaction or lock ordering: %v", h.events)
	}
	if h.tx.commits != 1 || result.Replayed || result.PaymentID != 10 || result.TransactionID != 11 || result.UserID != 7 || money.Format(result.Amount) != "0.29" || result.BalanceAfter != 88.77 {
		t.Fatalf("wrong top-up result: %+v", result)
	}
	if h.payment.Purpose != "topup" || h.payment.Status != "succeeded" || h.payment.Method != "card" || !h.payment.PaidAt.Valid || h.payment.PaidAt.Time.IsZero() || !h.payment.ExternalReference.Valid || h.payment.ExternalReference.String != "b12-topup" {
		t.Fatal("payment did not retain its validated amount, reference or completion state")
	}
	if h.ledger.UserID != 7 || !h.ledger.PaymentID.Valid || h.ledger.PaymentID.Int64 != 10 || h.ledger.TransactionType != "topup" || money.Format(h.ledger.Amount) != "0.29" {
		t.Fatal("payment and ledger do not match")
	}
}

func TestTopUpReplayReturnsOriginalBalanceAndNeverCreatesAnotherLedger(t *testing.T) {
	h := newTopUpUnitHarness(t)
	h.created = false
	h.user.Balance = 9999999999.99
	result, err := h.topUp()
	if err != nil {
		t.Fatal(err)
	}
	if !result.Replayed || result.BalanceAfter != 0.29 || result.Amount != 0.29 || result.PaymentID != 10 || result.TransactionID != 11 || h.ledgerWrites != 0 || h.tx.commits != 1 {
		t.Fatalf("replay changed its original result or wrote again: %+v", result)
	}
	if !reflect.DeepEqual(h.events, []string{"lock user", "create payment", "original payment", "original ledger"}) {
		t.Fatalf("replay called unexpected writes: %v", h.events)
	}
}

func TestTopUpReferenceCannotBeReusedForDifferentPayment(t *testing.T) {
	for _, change := range []struct {
		name  string
		apply func(*model.Payment)
	}{
		{"different owner", func(p *model.Payment) { p.UserID = 8 }}, {"different amount", func(p *model.Payment) { p.Amount = 0.30 }},
		{"different method", func(p *model.Payment) { p.Method = "cash" }}, {"different purpose", func(p *model.Payment) { p.Purpose = "order" }},
		{"different status", func(p *model.Payment) { p.Status = "pending" }},
	} {
		t.Run(change.name, func(t *testing.T) {
			h := newTopUpUnitHarness(t)
			h.created = false
			change.apply(&h.previous)
			if _, err := h.topUp(); !errors.Is(err, ErrPaymentReferenceConflict) || h.tx.commits != 0 || h.ledgerWrites != 0 {
				t.Fatalf("conflicting reference reused: %v", err)
			}
			if !reflect.DeepEqual(h.events, []string{"lock user", "create payment", "original payment"}) {
				t.Fatalf("conflict accessed ledger: %v", h.events)
			}
		})
	}
}

func TestTopUpRejectsInvalidArgumentsBeforeOpeningTransaction(t *testing.T) {
	for _, amount := range []string{"", "0", "0.00", "-1", "01", "1.", "1.001", "1e2", "NaN", "Infinity", "+1", " 1", "1 ", "1,5", "10000000000", "9999999999.999"} {
		h := newTopUpUnitHarness(t)
		if _, err := h.svc.TopUp(context.Background(), h.db, 7, amount, "card", "b12-topup"); !errors.Is(err, ErrInvalidTopUpAmount) || h.db.begins != 0 {
			t.Fatalf("invalid amount %q reached database: %v", amount, err)
		}
	}
	for _, key := range []string{"", " leading", "trailing ", "new\nline", strings.Repeat("x", 151), string([]byte{0xff})} {
		h := newTopUpUnitHarness(t)
		if _, err := h.svc.TopUp(context.Background(), h.db, 7, "1", "cash", key); !errors.Is(err, ErrInvalidPaymentReference) || h.db.begins != 0 {
			t.Fatalf("invalid reference reached database: %v", err)
		}
	}
	for _, method := range []string{"balance", "free", "unknown"} {
		h := newTopUpUnitHarness(t)
		if _, err := h.svc.TopUp(context.Background(), h.db, 7, "1", method, "b12-topup"); !errors.Is(err, ErrInvalidPaymentMethod) || h.db.begins != 0 {
			t.Fatalf("invalid payment method reached storage: %v", err)
		}
	}
	h := newTopUpUnitHarness(t)
	if _, err := h.svc.TopUp(context.Background(), h.db, 0, "1", "card", "b12-topup"); !errors.Is(err, ErrInvalidUserID) || h.db.begins != 0 {
		t.Fatal("invalid user reached database")
	}
}

func TestTopUpAmountsAreExactCentsIncludingMaximum(t *testing.T) {
	for _, tc := range []struct{ input, want string }{{"0.01", "0.01"}, {"0.29", "0.29"}, {"1.1", "1.10"}, {"9999999999.99", "9999999999.99"}} {
		h := newTopUpUnitHarness(t)
		h.user.Balance = 0
		if _, err := h.svc.TopUp(context.Background(), h.db, 7, tc.input, "cash", strings.Repeat("я", 150)); err != nil {
			t.Fatalf("valid decimal %s rejected: %v", tc.input, err)
		}
		if money.Format(h.payment.Amount) != tc.want || h.ledger.Amount != h.payment.Amount {
			t.Fatal("amount changed between payment and ledger")
		}
	}
}

func TestTopUpBalanceOverflowAndStorageFailuresNeverCommit(t *testing.T) {
	for _, stage := range []string{"begin", "user", "missing user", "payment", "ledger", "commit", "previous payment", "previous ledger", "limit"} {
		t.Run(stage, func(t *testing.T) {
			h := newTopUpUnitHarness(t)
			failure := errors.New("injected top-up failure")
			want := failure
			switch stage {
			case "begin":
				h.db.beginErr = failure
			case "user":
				h.userErr = failure
			case "missing user":
				h.userErr = pgx.ErrNoRows
				want = ErrUserNotFound
			case "payment":
				h.paymentErr = failure
			case "ledger":
				h.ledgerErr = failure
			case "commit":
				h.tx.commitErr = failure
			case "previous payment":
				h.created = false
				h.previousErr = failure
			case "previous ledger":
				h.created = false
				h.previousLedgerErr = failure
			case "limit":
				h.user.Balance = 9999999999.99
				want = ErrBalanceLimitExceeded
			}
			if _, err := h.topUp(); !errors.Is(err, want) {
				t.Fatalf("wrong error: want %v, got %v", want, err)
			}
			if stage != "commit" && h.tx.commits != 0 {
				t.Fatal("failed transaction attempted commit")
			}
			if stage != "begin" && h.tx.rollbacks == 0 {
				t.Fatal("failed transaction did not attempt rollback")
			}
			if stage == "limit" && h.ledgerWrites != 0 {
				t.Fatal("overflow inserted a ledger entry")
			}
		})
	}
}

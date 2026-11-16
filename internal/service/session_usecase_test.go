package service

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"testing"
	"time"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// These unit fakes verify service decisions and error propagation. SQL-trigger
// behavior and real rollback/concurrency are tested separately with PostgreSQL.
type sessionUnitTx struct {
	pgx.Tx
	commits   int
	rollbacks int
	commitErr error
}

func (tx *sessionUnitTx) Commit(context.Context) error   { tx.commits++; return tx.commitErr }
func (tx *sessionUnitTx) Rollback(context.Context) error { tx.rollbacks++; return nil }

type sessionUnitDB struct {
	database.DB
	harness *sessionUnitHarness
	begins  int
}

func (db *sessionUnitDB) Begin(context.Context) (pgx.Tx, error) {
	db.begins++
	db.harness.events = append(db.harness.events, "begin")
	return db.harness.tx, nil
}

type sessionUnitUserRepo struct {
	repository.UserRepository
	h *sessionUnitHarness
}

func (r sessionUnitUserRepo) GetByIDForUpdate(_ context.Context, db database.DB, _ int64) (*model.User, error) {
	r.h.record(db, "lock user")
	if r.h.userErr != nil {
		return nil, r.h.userErr
	}
	user := r.h.user
	return &user, nil
}

type sessionUnitSessionRepo struct {
	repository.SessionRepository
	h *sessionUnitHarness
}

func (r sessionUnitSessionRepo) GetActiveSessionByUser(_ context.Context, db database.DB, _ int64) (*model.Session, error) {
	r.h.record(db, "active session")
	return r.h.active, r.h.activeErr
}

func (r sessionUnitSessionRepo) StartSession(_ context.Context, db database.DB, session *model.Session) (int64, error) {
	r.h.record(db, "create session")
	r.h.sessions = append(r.h.sessions, *session)
	return 10, nil
}

type sessionUnitZoneRepo struct {
	repository.ZoneRepository
	h *sessionUnitHarness
}

func (r sessionUnitZoneRepo) GetPlaceByID(_ context.Context, db database.DB, _ int64) (*model.Place, error) {
	r.h.record(db, "place")
	if r.h.placeErr != nil {
		return nil, r.h.placeErr
	}
	place := r.h.place
	return &place, nil
}

func (r sessionUnitZoneRepo) GetPlaceByIDForUpdate(ctx context.Context, db database.DB, id int64) (*model.Place, error) {
	return r.GetPlaceByID(ctx, db, id)
}

func (r sessionUnitZoneRepo) GetZoneByID(_ context.Context, db database.DB, _ int64) (*model.Zone, error) {
	r.h.record(db, "zone")
	return &model.Zone{ZoneID: r.h.place.ZoneID, IsActive: true}, nil
}

func (r sessionUnitZoneRepo) GetDeviceByPlace(_ context.Context, db database.DB, _ int64) (*model.Device, error) {
	r.h.record(db, "device")
	return &model.Device{PlaceID: r.h.place.PlaceID, Status: "working"}, nil
}

type sessionUnitTariffRepo struct {
	repository.TariffRepository
	h *sessionUnitHarness
}

func (r sessionUnitTariffRepo) GetTariffByID(_ context.Context, db database.DB, _ int64) (*model.Tariff, error) {
	r.h.record(db, "tariff")
	if r.h.tariffErr != nil {
		return nil, r.h.tariffErr
	}
	tariff := r.h.tariff
	return &tariff, nil
}

func (r sessionUnitTariffRepo) GetDiscountByCode(_ context.Context, db database.DB, _ string) (*model.Discount, error) {
	r.h.record(db, "discount")
	if r.h.discountErr != nil {
		return nil, r.h.discountErr
	}
	discount := r.h.discount
	return &discount, nil
}

type sessionUnitMoneyRepo struct {
	repository.MoneyRepository
	h *sessionUnitHarness
}

func (r sessionUnitMoneyRepo) CreatePayment(_ context.Context, db database.DB, payment *model.Payment) (int64, error) {
	r.h.record(db, "payment")
	r.h.payments = append(r.h.payments, *payment)
	return 20, r.h.paymentErr
}

func (r sessionUnitMoneyRepo) CreateBalanceTransaction(_ context.Context, db database.DB, entry *model.BalanceTransaction) (int64, error) {
	r.h.record(db, "ledger")
	r.h.ledger = append(r.h.ledger, *entry)
	return 30, r.h.ledgerErr
}

type sessionUnitAuditRepo struct {
	repository.AuditRepository
	h *sessionUnitHarness
}

func (r sessionUnitAuditRepo) Log(_ context.Context, db database.DB, entry *model.AuditLog) error {
	r.h.record(db, "audit")
	r.h.audit = append(r.h.audit, *entry)
	return r.h.auditErr
}

type sessionUnitHarness struct {
	t                                                    *testing.T
	tx                                                   *sessionUnitTx
	db                                                   *sessionUnitDB
	svc                                                  SessionUseCase
	events                                               []string
	user                                                 model.User
	place                                                model.Place
	tariff                                               model.Tariff
	discount                                             model.Discount
	active                                               *model.Session
	userErr, placeErr, tariffErr, discountErr, activeErr error
	paymentErr, ledgerErr, auditErr                      error
	sessions                                             []model.Session
	payments                                             []model.Payment
	ledger                                               []model.BalanceTransaction
	audit                                                []model.AuditLog
}

func newSessionUnitHarness(t *testing.T) *sessionUnitHarness {
	t.Helper()
	h := &sessionUnitHarness{
		t: t, tx: &sessionUnitTx{},
		user:      model.User{UserID: 1, Balance: 100, Status: "active"},
		place:     model.Place{PlaceID: 2, ZoneID: 3, Status: "active"},
		tariff:    model.Tariff{TariffID: 4, ZoneID: 3, DurationMinutes: 60, Price: 60, IsActive: true},
		discount:  model.Discount{DiscountID: 5, DiscountType: "percent", Value: 25, IsActive: true, ValidFrom: time.Now().Add(-time.Hour)},
		activeErr: pgx.ErrNoRows,
	}
	h.db = &sessionUnitDB{harness: h}
	h.svc = NewSessionUseCase(sessionUnitSessionRepo{h: h}, sessionUnitUserRepo{h: h}, sessionUnitTariffRepo{h: h}, sessionUnitZoneRepo{h: h}, sessionUnitMoneyRepo{h: h}, sessionUnitAuditRepo{h: h})
	return h
}

func (h *sessionUnitHarness) record(db database.DB, event string) {
	h.t.Helper()
	if db != h.tx {
		h.t.Fatalf("%s used a connection outside the transaction", event)
	}
	h.events = append(h.events, event)
}

func (h *sessionUnitHarness) start(method, discount string) (*model.Session, error) {
	return h.svc.StartSession(context.Background(), h.db, 1, 2, 4, 60, discount, method)
}

func TestSessionWalletPaymentUsesLockedUserAndOneTransaction(t *testing.T) {
	h := newSessionUnitHarness(t)
	session, err := h.start("balance", "VIP25")
	if err != nil {
		t.Fatal(err)
	}
	if len(h.events) < 2 || h.events[0] != "begin" || h.events[1] != "lock user" {
		t.Fatalf("must begin and lock the user before reading session or payment data: %v", h.events)
	}
	if session.TotalPrice != 45 || session.DiscountAmount != 15 {
		t.Fatalf("unexpected session price: %+v", session)
	}
	if len(h.payments) != 1 || len(h.ledger) != 1 {
		t.Fatalf("payment count=%d ledger count=%d", len(h.payments), len(h.ledger))
	}
	payment, entry := h.payments[0], h.ledger[0]
	if payment.UserID != 1 || !payment.SessionID.Valid || payment.SessionID.Int64 != 10 || payment.Amount != 45 || payment.Purpose != "session" || payment.Method != "balance" || payment.Status != "succeeded" || !payment.PaidAt.Valid {
		t.Fatalf("incorrect wallet payment: %+v", payment)
	}
	if entry.UserID != 1 || !entry.PaymentID.Valid || entry.PaymentID.Int64 != 20 || entry.TransactionType != "session_payment" || entry.Amount != -45 {
		t.Fatalf("incorrect wallet ledger entry: %+v", entry)
	}
	if len(h.audit) == 0 || h.tx.commits != 1 {
		t.Fatal("successful session must record audit and commit")
	}
}

func TestSessionExternalOrFreePaymentDoesNotCreateWalletEntry(t *testing.T) {
	for _, tc := range []struct {
		name, method string
		free         bool
	}{
		{"cash", "cash", false}, {"card", "card", false}, {"free balance session", "balance", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newSessionUnitHarness(t)
			h.user.Balance = 0
			code, expectedMethod := "", tc.method
			if tc.free {
				h.discount.Value = 100
				code = "FREE"
				expectedMethod = "free"
			}
			_, err := h.start(tc.method, code)
			if err != nil {
				t.Fatal(err)
			}
			if len(h.ledger) != 0 {
				t.Fatal("external or free payment must not debit the wallet")
			}
			if len(h.payments) != 1 || h.payments[0].Method != expectedMethod {
				t.Fatalf("unexpected payments: %+v", h.payments)
			}
			if tc.free && h.payments[0].Amount != 0 {
				t.Fatal("free payment must have zero amount")
			}
		})
	}
}

func TestSessionInsufficientFundsAndRepeatedActiveSessionDoNotWrite(t *testing.T) {
	for _, active := range []bool{false, true} {
		h := newSessionUnitHarness(t)
		h.user.Balance = 1
		want := ErrInsufficientBalance
		if active {
			h.active = &model.Session{SessionID: 99}
			h.activeErr = nil
			want = ErrAlreadyActiveSession
		}
		_, err := h.start("balance", "")
		if !errors.Is(err, want) {
			t.Fatalf("active=%v want %v, got %v", active, want, err)
		}
		if len(h.sessions) != 0 || len(h.payments) != 0 || len(h.ledger) != 0 || h.tx.commits != 0 {
			t.Fatal("rejected session must not create financial records or commit")
		}
		if h.tx.rollbacks == 0 {
			t.Fatal("rejected session must roll back the transaction")
		}
	}
}

func TestSessionDatabaseAndAuditErrorsPropagateWithoutCommit(t *testing.T) {
	for _, operation := range []string{"user", "active", "place", "tariff", "discount", "payment", "ledger", "audit", "commit"} {
		t.Run(operation, func(t *testing.T) {
			h := newSessionUnitHarness(t)
			failure := errors.New(operation + " unavailable")
			code := ""
			switch operation {
			case "user":
				h.userErr = failure
			case "active":
				h.activeErr = failure
			case "place":
				h.placeErr = failure
			case "tariff":
				h.tariffErr = failure
			case "discount":
				h.discountErr = failure
				code = "VIP25"
			case "payment":
				h.paymentErr = failure
			case "ledger":
				h.ledgerErr = failure
			case "audit":
				h.auditErr = failure
			case "commit":
				h.tx.commitErr = failure
			}
			_, err := h.start("balance", code)
			if !errors.Is(err, failure) {
				t.Fatalf("want original DB failure, got %v", err)
			}
			if operation != "commit" && h.tx.commits != 0 {
				t.Fatal("failed operation must not attempt to commit")
			}
			if h.tx.rollbacks == 0 {
				t.Fatal("failed transaction must be rolled back")
			}
			if operation == "active" && len(h.sessions) != 0 {
				t.Fatal("failed active-session lookup must stop session creation")
			}
		})
	}
}

func TestSessionRejectsMissingOrInapplicableData(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*sessionUnitHarness)
		want   error
	}{
		{"missing user", func(h *sessionUnitHarness) { h.userErr = pgx.ErrNoRows }, ErrUserNotFound},
		{"blocked user", func(h *sessionUnitHarness) { h.user.Status = "blocked" }, ErrUserBlocked},
		{"missing place", func(h *sessionUnitHarness) { h.placeErr = pgx.ErrNoRows }, ErrPlaceNotFound},
		{"inactive place", func(h *sessionUnitHarness) { h.place.Status = "maintenance" }, ErrPlaceNotFound},
		{"missing tariff", func(h *sessionUnitHarness) { h.tariffErr = pgx.ErrNoRows }, ErrTariffNotFound},
		{"inactive tariff", func(h *sessionUnitHarness) { h.tariff.IsActive = false }, ErrTariffNotApplicable},
		{"tariff in another zone", func(h *sessionUnitHarness) { h.tariff.ZoneID++ }, ErrTariffNotApplicable},
		{"duration mismatch", func(h *sessionUnitHarness) { h.tariff.DurationMinutes = 30 }, ErrDurationMismatch},
		{"negative price", func(h *sessionUnitHarness) { h.tariff.Price = -1 }, ErrInvalidSessionPrice},
		{"NaN price", func(h *sessionUnitHarness) { h.tariff.Price = math.NaN() }, ErrInvalidSessionPrice},
		{"infinite price", func(h *sessionUnitHarness) { h.tariff.Price = math.Inf(1) }, ErrInvalidSessionPrice},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newSessionUnitHarness(t)
			tc.change(h)
			_, err := h.start("balance", "")
			if !errors.Is(err, tc.want) {
				t.Fatalf("want %v, got %v", tc.want, err)
			}
			if len(h.sessions) != 0 || h.tx.commits != 0 {
				t.Fatal("invalid session data must not produce a session or commit")
			}
		})
	}
	h := newSessionUnitHarness(t)
	h.discountErr = pgx.ErrNoRows
	if _, err := h.start("balance", "UNKNOWN"); !errors.Is(err, ErrDiscountNotApplicable) {
		t.Fatalf("missing discount: %v", err)
	}
}

func TestSessionRejectsInvalidInputBeforeOpeningTransaction(t *testing.T) {
	maxMinutes := int64(math.MaxInt64) / int64(time.Minute)
	for _, tc := range []struct {
		name                string
		user, place, tariff int64
		duration            int
		want                error
	}{
		{"user", 0, 2, 4, 60, ErrInvalidUserID},
		{"place", 1, 0, 4, 60, ErrInvalidSessionInput},
		{"tariff", 1, 2, 0, 60, ErrInvalidSessionInput},
		{"duration", 1, 2, 4, 0, ErrInvalidSessionInput},
		{"duration overflow", 1, 2, 4, int(maxMinutes + 1), ErrInvalidSessionInput},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newSessionUnitHarness(t)
			_, err := h.svc.StartSession(context.Background(), h.db, tc.user, tc.place, tc.tariff, tc.duration, "", "balance")
			if !errors.Is(err, tc.want) {
				t.Fatalf("want %v, got %v", tc.want, err)
			}
			if h.db.begins != 0 {
				t.Fatal("invalid input should be rejected before opening a transaction")
			}
		})
	}
}

func TestCalculateDiscountMatchesDecimalRounding(t *testing.T) {
	for _, tc := range []struct {
		name, kind  string
		base, value float64
		cap         sql.NullFloat64
		want        float64
	}{
		{"half cent", "percent", 0.29, 50, sql.NullFloat64{}, 0.15},
		{"hundredths percent", "percent", 100, 12.34, sql.NullFloat64{}, 12.34},
		{"fixed", "fixed", 100, 12.34, sql.NullFloat64{}, 12.34},
		{"cap", "percent", 100, 50, sql.NullFloat64{Float64: 10.01, Valid: true}, 10.01},
		{"zero cap", "percent", 100, 50, sql.NullFloat64{Valid: true}, 0},
		{"full discount", "percent", 100, 100, sql.NullFloat64{}, 100},
		{"fixed exceeds price", "fixed", 100, 200, sql.NullFloat64{}, 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := calculateDiscount(tc.base, tc.kind, tc.value, tc.cap)
			if err != nil || got != tc.want {
				t.Fatalf("want discount %v, got %v, err=%v", tc.want, got, err)
			}
		})
	}
	for _, tc := range []struct {
		name, kind  string
		base, value float64
		cap         sql.NullFloat64
	}{
		{"negative value", "percent", 100, -1, sql.NullFloat64{}},
		{"percentage over100", "percent", 100, 101, sql.NullFloat64{}},
		{"unknown type", "unknown", 100, 10, sql.NullFloat64{}},
		{"NaN value", "percent", 100, math.NaN(), sql.NullFloat64{}},
		{"infinite value", "fixed", 100, math.Inf(1), sql.NullFloat64{}},
		{"negative cap", "fixed", 100, 10, sql.NullFloat64{Float64: -1, Valid: true}},
		{"NaN cap", "fixed", 100, 10, sql.NullFloat64{Float64: math.NaN(), Valid: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := calculateDiscount(tc.base, tc.kind, tc.value, tc.cap); err == nil {
				t.Fatal("invalid discount must be rejected")
			}
		})
	}
}

func TestSessionStartErrorOnlyTranslatesRecognizedBusinessConstraints(t *testing.T) {
	for _, tc := range []struct {
		name       string
		code       string
		constraint string
		message    string
		want       error
	}{
		{"duplicate active user", "23505", "uq_sessions_one_active_per_user", "", ErrAlreadyActiveSession},
		{"occupied place", "23505", "uq_sessions_one_active_per_place", "", ErrPlaceUnavailable},
		{"duplicate payment", "23505", "uq_payments_successful_session", "", ErrSessionPaymentConflict},
		{"duplicate ledger", "23505", "uq_balance_transaction_once_per_payment_type", "", ErrSessionPaymentConflict},
		{"wallet trigger shortage", "23514", "", "User 1 does not exist or has insufficient balance", ErrInsufficientBalance},
		{"unrelated check violation", "23514", "ck_session_total_price", "new row violates check constraint", nil},
		{"inconsistent ledger", "23514", "", "Session ledger entry does not match payment", nil},
		{"unrelated uniqueness", "23505", "other_unique_constraint", "", nil},
		{"connection failure", "08006", "", "connection failure", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := &pgconn.PgError{Code: tc.code, ConstraintName: tc.constraint, Message: tc.message}
			want := tc.want
			if want == nil {
				want = original
			}
			if got := sessionStartError(original); !errors.Is(got, want) {
				t.Fatalf("want %v, got %v", want, got)
			}
		})
	}
}

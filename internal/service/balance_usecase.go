package service

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/money"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5"
)

var (
	ErrInvalidTopUpAmount       = errors.New("сумма должна быть от 0.01 до 9999999999.99, не более двух знаков после точки")
	ErrInvalidPaymentReference  = errors.New("нужен один Idempotency-Key: от 1 до 150 символов без пробелов по краям и управляющих символов")
	ErrPaymentReferenceConflict = errors.New("Idempotency-Key уже использован для другого платежа")
	ErrBalanceLimitExceeded     = errors.New("после пополнения баланс превысит 9999999999.99")
	ErrInvalidPagination        = errors.New("limit должен быть от 1 до 100, offset не может быть отрицательным")
)

// TopUpResult includes the original operation's balance, even on a later retry.
type TopUpResult struct {
	PaymentID     int64   `json:"payment_id"`
	TransactionID int64   `json:"transaction_id"`
	UserID        int64   `json:"user_id"`
	Amount        float64 `json:"amount"`
	BalanceAfter  float64 `json:"balance_after"`
	Replayed      bool    `json:"replayed"`
}

type BalanceUseCase interface {
	TopUp(ctx context.Context, db database.DB, userID int64, amount, method, key string) (*TopUpResult, error)
	ListTransactions(ctx context.Context, db database.DB, userID int64, limit, offset int) ([]model.BalanceTransaction, error)
}

type balanceService struct {
	userRepo  repository.UserRepository
	moneyRepo repository.MoneyRepository
}

// The audit argument is retained for compatibility with existing module wiring.
// Financial audit rows are mandatory PostgreSQL triggers installed by B11.
func NewBalanceUseCase(userRepo repository.UserRepository, moneyRepo repository.MoneyRepository, _ repository.AuditRepository) BalanceUseCase {
	return &balanceService{userRepo: userRepo, moneyRepo: moneyRepo}
}

// ListTransactions reads stored ledger entries without changing the wallet or
// recalculating historical amounts. A missing user differs from an empty ledger.
func (s *balanceService) ListTransactions(ctx context.Context, db database.DB, userID int64, limit, offset int) ([]model.BalanceTransaction, error) {
	if userID <= 0 {
		return nil, ErrInvalidUserID
	}
	if limit < 1 || limit > 100 || offset < 0 {
		return nil, ErrInvalidPagination
	}
	if _, err := s.userRepo.GetByID(ctx, db, userID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, err
	}
	return s.moneyRepo.ListBalanceTransactionsByUser(ctx, db, userID, limit, offset)
}

func (s *balanceService) TopUp(ctx context.Context, db database.DB, userID int64, amount, method, key string) (*TopUpResult, error) {
	if userID <= 0 {
		return nil, ErrInvalidUserID
	}
	cents, err := parseTopUpAmount(amount)
	if err != nil {
		return nil, err
	}
	if method != "card" && method != "cash" {
		return nil, ErrInvalidPaymentMethod
	}
	if !validPaymentReference(key) {
		return nil, ErrInvalidPaymentReference
	}

	tx, err := db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	// Lock before inserting the payment. This also avoids lock upgrades from
	// the payment's foreign key when different top-ups target the same user.
	user, err := s.userRepo.GetByIDForUpdate(ctx, tx, userID)
	if err != nil {
		return nil, userError(err)
	}
	payment := &model.Payment{
		UserID:            userID,
		Amount:            float64(cents) / 100,
		Purpose:           "topup",
		Method:            method,
		Status:            "succeeded",
		ExternalReference: sql.NullString{String: key, Valid: true},
		PaidAt:            sql.NullTime{Time: time.Now().UTC(), Valid: true},
	}
	created, err := s.moneyRepo.CreatePaymentOnce(ctx, tx, payment)
	if err != nil {
		return nil, err
	}
	if !created {
		// Under PostgreSQL's default READ COMMITTED isolation, this next query
		// sees the committed payment that won the unique-reference conflict.
		previous, err := s.moneyRepo.GetPaymentByReference(ctx, tx, key)
		if err != nil {
			return nil, err
		}
		if previous.UserID != userID || previous.Purpose != "topup" ||
			previous.Status != "succeeded" || previous.Method != method ||
			money.Format(previous.Amount) != money.Format(payment.Amount) {
			return nil, ErrPaymentReferenceConflict
		}
		entry, err := s.moneyRepo.GetBalanceTransactionByPayment(ctx, tx, previous.PaymentID, "topup")
		if err != nil {
			return nil, err
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, err
		}
		return topUpResult(previous, entry, true), nil
	}

	// NUMERIC(12,2) has a maximum of 9999999999.99. Compare integer cents
	// rather than adding floating-point amounts in Go.
	const maxCents int64 = 999999999999
	if int64(math.Round(user.Balance*100)) > maxCents-cents {
		return nil, ErrBalanceLimitExceeded
	}
	entry := &model.BalanceTransaction{
		UserID:          userID,
		PaymentID:       sql.NullInt64{Int64: payment.PaymentID, Valid: true},
		TransactionType: "topup",
		Amount:          payment.Amount,
	}
	id, err := s.moneyRepo.CreateBalanceTransaction(ctx, tx, entry)
	if err != nil {
		return nil, err
	}
	entry.TransactionID = id
	// The existing BEFORE INSERT trigger has already increased users.balance
	// and filled entry.BalanceAfter. Do not call UpdateBalance as well.
	// B11 audits the payment and ledger INSERTs inside this same transaction.
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return topUpResult(payment, entry, false), nil
}

func topUpResult(payment *model.Payment, entry *model.BalanceTransaction, replayed bool) *TopUpResult {
	return &TopUpResult{
		PaymentID:     payment.PaymentID,
		TransactionID: entry.TransactionID,
		UserID:        payment.UserID,
		Amount:        payment.Amount,
		BalanceAfter:  entry.BalanceAfter,
		Replayed:      replayed,
	}
}

// Parse the submitted decimal as integer cents before converting to the
// project's float64 model. Extra decimal places are rejected, never rounded.
func parseTopUpAmount(value string) (int64, error) {
	whole, fraction, hasFraction := strings.Cut(value, ".")
	if whole == "" || len(whole) > 10 || (len(whole) > 1 && whole[0] == '0') ||
		(hasFraction && (len(fraction) == 0 || len(fraction) > 2)) {
		return 0, ErrInvalidTopUpAmount
	}
	for _, part := range []string{whole, fraction} {
		for _, digit := range part {
			if digit < '0' || digit > '9' {
				return 0, ErrInvalidTopUpAmount
			}
		}
	}
	units, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return 0, ErrInvalidTopUpAmount
	}
	var minor int64
	if hasFraction {
		minor, err = strconv.ParseInt(fraction, 10, 64)
		if err != nil {
			return 0, ErrInvalidTopUpAmount
		}
		if len(fraction) == 1 {
			minor *= 10
		}
	}
	cents := units*100 + minor
	if cents <= 0 || cents > 999999999999 {
		return 0, ErrInvalidTopUpAmount
	}
	return cents, nil
}

func validPaymentReference(key string) bool {
	if key == "" || strings.TrimSpace(key) != key || !utf8.ValidString(key) || utf8.RuneCountInString(key) > 150 {
		return false
	}
	for _, character := range key {
		if unicode.IsControl(character) {
			return false
		}
	}
	return true
}

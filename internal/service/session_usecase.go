package service

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"time"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/money"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5"
)

var (
	ErrAlreadyActiveSession  = errors.New("у пользователя уже активная сессия")
	ErrDurationMismatch      = errors.New("длительность сессии не совпадает с тарифом")
	ErrDiscountNotApplicable = errors.New("скидка не применима к этой сессии")
	ErrInvalidPaymentMethod  = errors.New("недопустимый способ оплаты")
	ErrInsufficientBalance   = errors.New("недостаточно средств на балансе")
	ErrPlaceNotFound         = errors.New("место не найдено или неактивно")
	ErrSessionNotActive      = errors.New("сессия не найдена или уже завершена")
)

// SessionUseCase orchestrates session reservation and start.
type SessionUseCase interface {
	StartSession(ctx context.Context, db database.DB, userID, placeID, tariffID int64, durationMinutes int, discountCode, paymentMethod string) (*model.Session, error)
	CompleteSession(ctx context.Context, db database.DB, sessionID int64) error
}

type sessionUseCase struct {
	sessionRepo repository.SessionRepository
	userRepo    repository.UserRepository
	tariffRepo  repository.TariffRepository
	zoneRepo    repository.ZoneRepository
	moneyRepo   repository.MoneyRepository
	auditRepo   repository.AuditRepository
}

func NewSessionUseCase(
	sessionRepo repository.SessionRepository,
	userRepo repository.UserRepository,
	tariffRepo repository.TariffRepository,
	zoneRepo repository.ZoneRepository,
	moneyRepo repository.MoneyRepository,
	auditRepo repository.AuditRepository,
) SessionUseCase {
	return &sessionUseCase{
		sessionRepo: sessionRepo,
		userRepo:    userRepo,
		tariffRepo:  tariffRepo,
		zoneRepo:    zoneRepo,
		moneyRepo:   moneyRepo,
		auditRepo:   auditRepo,
	}
}

// StartSession creates an active session, its payment and an audit entry
// inside one transaction. The schema enforces (via deferred constraint
// triggers) that an active session has a succeeded payment, so all writes
// must commit together.
func (s *sessionUseCase) StartSession(
	ctx context.Context,
	db database.DB,
	userID, placeID, tariffID int64,
	durationMinutes int,
	discountCode, paymentMethod string,
) (*model.Session, error) {
	switch paymentMethod {
	case "cash", "card", "balance":
	default:
		return nil, ErrInvalidPaymentMethod
	}

	place, err := s.zoneRepo.GetPlaceByID(ctx, db, placeID)
	if err != nil {
		return nil, ErrPlaceNotFound
	}

	tariff, err := s.tariffRepo.GetTariffByID(ctx, db, tariffID)
	if err != nil {
		return nil, err
	}

	if durationMinutes != tariff.DurationMinutes {
		return nil, ErrDurationMismatch
	}

	// Truncate to microseconds so started_at and planned_end_at survive
	// PostgreSQL timestamptz precision unchanged and stay consistent.
	startedAt := time.Now().UTC().Truncate(time.Microsecond)
	plannedEndAt := startedAt.Add(time.Duration(durationMinutes) * time.Minute)

	basePrice := money.Round2(tariff.Price)
	discountAmount := 0.0
	var discountID sql.NullInt64

	if discountCode != "" {
		disc, err := s.tariffRepo.GetDiscountByCode(ctx, db, discountCode)
		if err != nil {
			return nil, ErrDiscountNotApplicable
		}
		if err := validateDiscount(disc, place.ZoneID, durationMinutes, startedAt); err != nil {
			return nil, err
		}
		discountAmount, err = calculateDiscount(basePrice, disc.DiscountType, disc.Value, disc.MaxDiscountAmount)
		if err != nil {
			return nil, err
		}
		discountID = sql.NullInt64{Int64: disc.DiscountID, Valid: true}
	}

	totalPrice := money.Round2(basePrice - discountAmount)

	// A zero total can only be paid with method='free' (schema CHECK),
	// anything above zero cannot.
	if totalPrice == 0 {
		paymentMethod = "free"
	} else if paymentMethod == "free" {
		return nil, ErrInvalidPaymentMethod
	}

	// Pre-check funds for wallet payments; the database trigger is the
	// backstop, this yields a cleaner domain error.
	if paymentMethod == "balance" {
		user, err := s.userRepo.GetByID(ctx, db, userID)
		if err != nil {
			return nil, err
		}
		if user.Balance < totalPrice {
			return nil, ErrInsufficientBalance
		}
	}

	tx, err := db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	if active, _ := s.sessionRepo.GetActiveSessionByUser(ctx, tx, userID); active != nil {
		return nil, ErrAlreadyActiveSession
	}

	sess := &model.Session{
		UserID:          userID,
		PlaceID:         placeID,
		TariffID:        tariffID,
		DiscountID:      discountID,
		DurationMinutes: durationMinutes,
		StartedAt:       startedAt,
		PlannedEndAt:    plannedEndAt,
		BasePrice:       basePrice,
		DiscountAmount:  discountAmount,
		TotalPrice:      totalPrice,
	}

	sessionID, err := s.sessionRepo.StartSession(ctx, tx, sess)
	if err != nil {
		return nil, err
	}
	sess.SessionID = sessionID

	payment := &model.Payment{
		UserID:    userID,
		SessionID: sql.NullInt64{Int64: sessionID, Valid: true},
		Amount:    totalPrice,
		Purpose:   "session",
		Method:    paymentMethod,
		Status:    "succeeded",
		PaidAt:    sql.NullTime{Time: time.Now().UTC(), Valid: true},
	}
	paymentID, err := s.moneyRepo.CreatePayment(ctx, tx, payment)
	if err != nil {
		return nil, err
	}
	payment.PaymentID = paymentID

	// Wallet payments require a ledger entry; its BEFORE INSERT trigger
	// updates users.balance and fills balance_after itself.
	if paymentMethod == "balance" {
		ledger := &model.BalanceTransaction{
			UserID:          userID,
			PaymentID:       sql.NullInt64{Int64: paymentID, Valid: true},
			TransactionType: "session_payment",
			Amount:          -totalPrice,
		}
		if _, err := s.moneyRepo.CreateBalanceTransaction(ctx, tx, ledger); err != nil {
			return nil, err
		}
	}

	if err := s.auditRepo.Log(ctx, tx, &model.AuditLog{
		EntityName: "sessions",
		EntityID:   sessionID,
		Operation:  "INSERT",
		NewData: marshalAuditData(map[string]any{
			"session_id":       sessionID,
			"user_id":          userID,
			"place_id":         placeID,
			"tariff_id":        tariffID,
			"duration_minutes": durationMinutes,
			"total_price":      totalPrice,
			"payment_method":   paymentMethod,
		}),
		ActorUserID: sql.NullInt64{Int64: userID, Valid: true},
		ChangedAt:   time.Now().UTC(),
	}); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return sess, nil
}

// CompleteSession ends the session and writes an audit entry atomically.
// The repository returns the session owner (RETURNING user_id), which is
// recorded as the audit actor.
func (s *sessionUseCase) CompleteSession(ctx context.Context, db database.DB, sessionID int64) error {
	endedAt := time.Now().UTC()

	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	actorID, err := s.sessionRepo.CompleteSession(ctx, tx, sessionID, endedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrSessionNotActive
		}
		return err
	}

	if err := s.auditRepo.Log(ctx, tx, &model.AuditLog{
		EntityName: "sessions",
		EntityID:   sessionID,
		Operation:  "UPDATE",
		OldData: marshalAuditData(map[string]any{
			"status": "active",
		}),
		NewData: marshalAuditData(map[string]any{
			"status":   "completed",
			"ended_at": endedAt,
		}),
		ActorUserID: sql.NullInt64{Int64: actorID, Valid: true},
		ChangedAt:   endedAt,
	}); err != nil {
		return err
	}

	return tx.Commit(ctx)
}

// validateDiscount mirrors the applicability checks of the
// validate_session_rules trigger so callers get domain errors instead of
// raw constraint violations.
func validateDiscount(d *model.Discount, placeZoneID int64, durationMinutes int, startedAt time.Time) error {
	if !d.IsActive {
		return ErrDiscountNotApplicable
	}
	if d.ValidFrom.After(startedAt) {
		return ErrDiscountNotApplicable
	}
	if d.ValidTo.Valid && !d.ValidTo.Time.After(startedAt) {
		return ErrDiscountNotApplicable
	}
	if d.ZoneID.Valid && d.ZoneID.Int64 != placeZoneID {
		return ErrDiscountNotApplicable
	}
	if d.MinDurationMinutes.Valid && durationMinutes < int(d.MinDurationMinutes.Int64) {
		return ErrDiscountNotApplicable
	}
	return nil
}

// calculateDiscount mirrors calculate_discount_amount() from the schema,
// including the ROUND(x, 2) semantics.
func calculateDiscount(basePrice float64, discType string, value float64, maxDiscount sql.NullFloat64) (float64, error) {
	if basePrice < 0 || value < 0 {
		return 0, ErrDiscountNotApplicable
	}
	var disc float64
	switch discType {
	case "percent":
		if value > 100 {
			return 0, ErrDiscountNotApplicable
		}
		disc = money.Round2(basePrice * value / 100)
	case "fixed":
		disc = money.Round2(value)
	default:
		return 0, ErrDiscountNotApplicable
	}
	if maxDiscount.Valid {
		disc = math.Min(disc, maxDiscount.Float64)
	}
	return math.Min(basePrice, math.Max(disc, 0)), nil
}

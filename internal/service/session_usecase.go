package service

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"strings"
	"time"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/money"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrAlreadyActiveSession   = errors.New("у пользователя уже активная сессия")
	ErrDurationMismatch       = errors.New("длительность сессии не совпадает с тарифом")
	ErrDiscountNotApplicable  = errors.New("скидка не применима к этой сессии")
	ErrInvalidPaymentMethod   = errors.New("недопустимый способ оплаты")
	ErrInsufficientBalance    = errors.New("недостаточно средств на балансе")
	ErrPlaceNotFound          = errors.New("место не найдено или неактивно")
	ErrSessionNotActive       = errors.New("сессия не найдена или уже завершена")
	ErrInvalidSessionInput    = errors.New("некорректные ID или длительность сессии")
	ErrUserBlocked            = errors.New("пользователь заблокирован")
	ErrTariffNotFound         = errors.New("тариф не найден")
	ErrTariffNotApplicable    = errors.New("тариф неактивен или не подходит для зоны места")
	ErrInvalidSessionPrice    = errors.New("некорректная стоимость сессии")
	ErrPlaceUnavailable       = errors.New("место занято или забронировано на это время")
	ErrSessionPaymentConflict = errors.New("платёж или списание для этой сессии уже зарегистрированы")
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
	if userID <= 0 {
		return nil, ErrInvalidUserID
	}
	// Bound the conversion to time.Duration before multiplying by time.Minute.
	if placeID <= 0 || tariffID <= 0 || durationMinutes <= 0 || int64(durationMinutes) > math.MaxInt64/int64(time.Minute) {
		return nil, ErrInvalidSessionInput
	}

	tx, err := db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	// Use the same user-first lock order as balance top-ups. The balance and
	// active-session checks must see the state after any previous request commits.
	user, err := s.userRepo.GetByIDForUpdate(ctx, tx, userID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, err
	}
	if user.Status != "active" {
		return nil, ErrUserBlocked
	}
	active, err := s.sessionRepo.GetActiveSessionByUser(ctx, tx, userID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	if err == nil && active != nil {
		return nil, ErrAlreadyActiveSession
	}

	place, err := s.zoneRepo.GetPlaceByID(ctx, tx, placeID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrPlaceNotFound
		}
		return nil, err
	}
	if place.Status != "active" {
		return nil, ErrPlaceNotFound
	}

	tariff, err := s.tariffRepo.GetTariffByID(ctx, tx, tariffID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTariffNotFound
		}
		return nil, err
	}
	if !tariff.IsActive || tariff.ZoneID != place.ZoneID {
		return nil, ErrTariffNotApplicable
	}
	if !validSessionAmount(tariff.Price) || tariff.Price < 0.01 {
		return nil, ErrInvalidSessionPrice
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
		disc, err := s.tariffRepo.GetDiscountByCode(ctx, tx, discountCode)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, ErrDiscountNotApplicable
			}
			return nil, err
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

	// Both operands are already monetary values; subtract integer cents.
	totalCents := int64(math.Round(basePrice*100)) - int64(math.Round(discountAmount*100))
	if totalCents < 0 {
		return nil, ErrInvalidSessionPrice
	}
	totalPrice := float64(totalCents) / 100

	// A zero total can only be paid with method='free' (schema CHECK),
	// anything above zero cannot.
	if totalPrice == 0 {
		paymentMethod = "free"
	}

	// The user remains locked until commit, including through the trigger's
	// balance update. Other session starts and top-ups must wait their turn.
	if paymentMethod == "balance" {
		if int64(math.Round(user.Balance*100)) < totalCents {
			return nil, ErrInsufficientBalance
		}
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
		return nil, sessionStartError(err)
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
		return nil, sessionStartError(err)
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
			return nil, sessionStartError(err)
		}
	}

	if err := s.auditRepo.Log(ctx, tx, &model.AuditLog{
		EntityName: "sessions",
		EntityID:   sessionID,
		Operation:  "INSERT",
		NewData: marshalAuditData(map[string]any{
			"session_id":       sessionID,
			"payment_id":       paymentID,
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
		return nil, sessionStartError(err)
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
	if !validSessionAmount(basePrice) || !validSessionAmount(value) ||
		(maxDiscount.Valid && !validSessionAmount(maxDiscount.Float64)) {
		return 0, ErrDiscountNotApplicable
	}
	baseCents := int64(math.Round(basePrice * 100))
	var discountCents int64
	switch discType {
	case "percent":
		if value > 100 {
			return 0, ErrDiscountNotApplicable
		}
		// NUMERIC percentages have two decimal places. Integer arithmetic
		// matches PostgreSQL ROUND, including half-cent ties (0.29 * 50%).
		percentHundredths := int64(math.Round(value * 100))
		discountCents = (baseCents*percentHundredths + 5000) / 10000
	case "fixed":
		discountCents = int64(math.Round(value * 100))
	default:
		return 0, ErrDiscountNotApplicable
	}
	if maxDiscount.Valid {
		discountCents = min(discountCents, int64(math.Round(maxDiscount.Float64*100)))
	}
	return float64(min(baseCents, discountCents)) / 100, nil
}

func validSessionAmount(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value >= 0 && value <= 9999999999.99
}

// Only recognized business constraints become domain errors. A generic 23514
// can also mean corrupted payment/ledger data and must not be called a shortage.
func sessionStartError(err error) error {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return err
	}
	if pgErr.Code == "23505" {
		switch pgErr.ConstraintName {
		case "uq_sessions_one_active_per_user":
			return ErrAlreadyActiveSession
		case "uq_sessions_one_active_per_place":
			return ErrPlaceUnavailable
		case "uq_payments_successful_session", "uq_balance_transaction_once_per_payment_type":
			return ErrSessionPaymentConflict
		}
	}
	if pgErr.Code != "23514" {
		return err
	}
	message := pgErr.Message
	switch {
	case strings.HasPrefix(message, "User ") && strings.HasSuffix(message, " does not exist or has insufficient balance"):
		return ErrInsufficientBalance
	case strings.HasPrefix(message, "Place ") && strings.HasSuffix(message, " is missing or not active"),
		message == "Zone is inactive", message == "Place has no working computer":
		return ErrPlaceNotFound
	case message == "Blocked user cannot start a session":
		return ErrUserBlocked
	case strings.HasPrefix(message, "Tariff ") && strings.HasSuffix(message, " is missing or inactive"):
		return ErrTariffNotApplicable
	case strings.HasPrefix(message, "Tariff ") && strings.HasSuffix(message, " does not belong to the place zone"):
		return ErrTariffNotApplicable
	case message == "Session duration does not match the selected tariff":
		return ErrDurationMismatch
	case message == "Session base price must equal the current tariff price":
		return ErrInvalidSessionPrice
	case message == "The place is reserved for this time interval":
		return ErrPlaceUnavailable
	case strings.HasPrefix(message, "Discount ") &&
		(strings.HasSuffix(message, " does not exist") || strings.HasSuffix(message, " is not applicable to this session")),
		strings.HasPrefix(message, "Incorrect discount amount:"):
		return ErrDiscountNotApplicable
	}
	return err
}

package service

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrInvalidDiscountID     = errors.New("ID скидки должен быть положительным числом")
	ErrInvalidDiscountData   = errors.New("некорректные условия скидки: название, код, тип, сумма, длительность или период действия")
	ErrInvalidDiscountFilter = errors.New("некорректный фильтр скидок")
	ErrDiscountNotFound      = errors.New("скидка не найдена")
	ErrDiscountCodeTaken     = errors.New("код скидки уже используется без учёта регистра")
	ErrDiscountHasRelations  = errors.New("скидка используется сессиями; вместо удаления можно установить is_active=false")
	ErrDiscountStateConflict = errors.New("конфликт конкурентного изменения скидки")
)

type CreateDiscountInput struct {
	ZoneID                          *int64
	Name, Code, DiscountType, Value string
	MaxDiscountAmount               *string
	MinDurationMinutes              *int64
	ValidFrom                       time.Time
	ValidTo                         *time.Time
	IsActive                        *bool
}

type UpdateDiscountInput struct {
	ZoneID                          *int64
	ZoneIDSet                       bool
	Name, Code, DiscountType, Value *string
	MaxDiscountAmount               *string
	MaxDiscountAmountSet            bool
	MinDurationMinutes              *int64
	MinDurationMinutesSet           bool
	ValidFrom                       *time.Time
	ValidTo                         *time.Time
	ValidToSet                      bool
	IsActive                        *bool
}

type DiscountFilter struct {
	Limit, Offset int
	ZoneID        *int64
	IsActive      *bool
	DiscountType  *string
}

type DiscountUseCase interface {
	CreateDiscount(context.Context, database.DB, CreateDiscountInput) (*model.Discount, error)
	GetDiscount(context.Context, database.DB, int64) (*model.Discount, error)
	ListDiscounts(context.Context, database.DB, DiscountFilter) ([]model.Discount, error)
	UpdateDiscount(context.Context, database.DB, int64, UpdateDiscountInput) (*model.Discount, error)
	DeleteDiscount(context.Context, database.DB, int64) error
}

type discountService struct {
	tariffRepo repository.TariffRepository
	zoneRepo   repository.ZoneRepository
}

func NewDiscountUseCase(tariffRepo repository.TariffRepository, zoneRepo repository.ZoneRepository) DiscountUseCase {
	return &discountService{tariffRepo: tariffRepo, zoneRepo: zoneRepo}
}

func (s *discountService) CreateDiscount(ctx context.Context, db database.DB, input CreateDiscountInput) (*model.Discount, error) {
	value, err := pricingValue(input.Value, false)
	if err != nil {
		return nil, ErrInvalidDiscountData
	}
	d := &model.Discount{Name: strings.TrimSpace(input.Name), Code: strings.TrimSpace(input.Code), DiscountType: input.DiscountType, Value: value, ValidFrom: input.ValidFrom, IsActive: true}
	if err := applyDiscountUpdate(d, UpdateDiscountInput{ZoneID: input.ZoneID, MaxDiscountAmount: input.MaxDiscountAmount, MinDurationMinutes: input.MinDurationMinutes, ValidTo: input.ValidTo, IsActive: input.IsActive}); err != nil {
		return nil, err
	}
	if d.ZoneID.Valid {
		if _, err := s.zoneRepo.GetZoneByID(ctx, db, d.ZoneID.Int64); err != nil {
			return nil, zoneError(err)
		}
	}
	id, err := s.tariffRepo.CreateDiscount(ctx, db, d)
	if err != nil {
		return nil, discountError(err)
	}
	d.DiscountID = id
	return d, nil
}

func (s *discountService) GetDiscount(ctx context.Context, db database.DB, id int64) (*model.Discount, error) {
	if id <= 0 {
		return nil, ErrInvalidDiscountID
	}
	d, err := s.tariffRepo.GetDiscountByID(ctx, db, id)
	return d, discountError(err)
}

func (s *discountService) ListDiscounts(ctx context.Context, db database.DB, filter DiscountFilter) ([]model.Discount, error) {
	if filter.Limit < 1 || filter.Limit > 100 || filter.Offset < 0 {
		return nil, ErrInvalidPagination
	}
	if (filter.ZoneID != nil && *filter.ZoneID <= 0) || (filter.DiscountType != nil && !validDiscountType(*filter.DiscountType)) {
		return nil, ErrInvalidDiscountFilter
	}
	rows, err := s.tariffRepo.ListDiscounts(ctx, db, repository.DiscountFilter{Limit: filter.Limit, Offset: filter.Offset, ZoneID: filter.ZoneID, IsActive: filter.IsActive, DiscountType: filter.DiscountType})
	if err != nil {
		return nil, err
	}
	result := make([]model.Discount, 0, len(rows))
	for _, row := range rows {
		result = append(result, *row)
	}
	return result, nil
}

func (s *discountService) UpdateDiscount(ctx context.Context, db database.DB, id int64, input UpdateDiscountInput) (*model.Discount, error) {
	if id <= 0 {
		return nil, ErrInvalidDiscountID
	}
	if !hasDiscountChanges(input) {
		return nil, ErrInvalidDiscountData
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return nil, discountError(err)
	}
	defer tx.Rollback(ctx)
	d, err := s.tariffRepo.GetDiscountByIDForUpdate(ctx, tx, id)
	if err != nil {
		return nil, discountError(err)
	}
	oldZone := d.ZoneID
	if err := applyDiscountUpdate(d, input); err != nil {
		return nil, err
	}
	if d.ZoneID.Valid && d.ZoneID != oldZone {
		if _, err := s.zoneRepo.GetZoneByID(ctx, tx, d.ZoneID.Int64); err != nil {
			return nil, zoneError(err)
		}
	}
	if err := s.tariffRepo.UpdateDiscount(ctx, tx, d); err != nil {
		return nil, discountError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, discountError(err)
	}
	return d, nil
}

func (s *discountService) DeleteDiscount(ctx context.Context, db database.DB, id int64) error {
	if id <= 0 {
		return ErrInvalidDiscountID
	}
	return discountError(s.tariffRepo.DeleteDiscount(ctx, db, id))
}

func hasDiscountChanges(i UpdateDiscountInput) bool {
	return i.ZoneID != nil || i.ZoneIDSet || i.Name != nil || i.Code != nil || i.DiscountType != nil || i.Value != nil ||
		i.MaxDiscountAmount != nil || i.MaxDiscountAmountSet || i.MinDurationMinutes != nil || i.MinDurationMinutesSet || i.ValidFrom != nil || i.ValidTo != nil || i.ValidToSet || i.IsActive != nil
}

func applyDiscountUpdate(d *model.Discount, i UpdateDiscountInput) error {
	if i.Name != nil {
		d.Name = strings.TrimSpace(*i.Name)
	}
	if i.Code != nil {
		d.Code = strings.TrimSpace(*i.Code)
	}
	if i.DiscountType != nil {
		d.DiscountType = *i.DiscountType
	}
	if i.Value != nil {
		value, err := pricingValue(*i.Value, false)
		if err != nil {
			return ErrInvalidDiscountData
		}
		d.Value = value
	}
	if i.ZoneIDSet || i.ZoneID != nil {
		d.ZoneID = sql.NullInt64{}
		if i.ZoneID != nil {
			d.ZoneID = sql.NullInt64{Int64: *i.ZoneID, Valid: true}
		}
	}
	if i.MaxDiscountAmountSet || i.MaxDiscountAmount != nil {
		d.MaxDiscountAmount = sql.NullFloat64{}
		if i.MaxDiscountAmount != nil {
			value, err := pricingValue(*i.MaxDiscountAmount, true)
			if err != nil {
				return ErrInvalidDiscountData
			}
			d.MaxDiscountAmount = sql.NullFloat64{Float64: value, Valid: true}
		}
	}
	if i.MinDurationMinutesSet || i.MinDurationMinutes != nil {
		d.MinDurationMinutes = sql.NullInt64{}
		if i.MinDurationMinutes != nil {
			d.MinDurationMinutes = sql.NullInt64{Int64: *i.MinDurationMinutes, Valid: true}
		}
	}
	if i.ValidFrom != nil {
		d.ValidFrom = *i.ValidFrom
	}
	if i.ValidToSet || i.ValidTo != nil {
		d.ValidTo = sql.NullTime{}
		if i.ValidTo != nil {
			d.ValidTo = sql.NullTime{Time: *i.ValidTo, Valid: true}
		}
	}
	if i.IsActive != nil {
		d.IsActive = *i.IsActive
	}
	d.ValidFrom = d.ValidFrom.UTC().Truncate(time.Microsecond)
	if d.ValidTo.Valid {
		d.ValidTo.Time = d.ValidTo.Time.UTC().Truncate(time.Microsecond)
	}
	return validateDiscountData(d)
}

func validateDiscountData(d *model.Discount) error {
	if !validPricingText(d.Name, 100) || !validPricingText(d.Code, 40) || !validDiscountType(d.DiscountType) ||
		!validPricingMoney(d.Value, false) || (d.DiscountType == "percent" && d.Value > 100) ||
		(d.ZoneID.Valid && d.ZoneID.Int64 <= 0) || (d.MaxDiscountAmount.Valid && !validPricingMoney(d.MaxDiscountAmount.Float64, true)) ||
		(d.MinDurationMinutes.Valid && (d.MinDurationMinutes.Int64 < 1 || d.MinDurationMinutes.Int64 > 2147483647)) ||
		!validDiscountTime(d.ValidFrom) || (d.ValidTo.Valid && (!validDiscountTime(d.ValidTo.Time) || !d.ValidTo.Time.After(d.ValidFrom))) {
		return ErrInvalidDiscountData
	}
	return nil
}

func validDiscountType(value string) bool { return value == "percent" || value == "fixed" }
func validDiscountTime(value time.Time) bool {
	return !value.IsZero() && value.Year() >= 1 && value.Year() <= 9999
}

func discountError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrDiscountNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch {
		case pgErr.Code == "23505" && pgErr.ConstraintName == "uq_discounts_code_ci":
			return ErrDiscountCodeTaken
		case pgErr.Code == "23503" && pgErr.ConstraintName == "discounts_zone_id_fkey":
			return ErrZoneNotFound
		case pgErr.Code == "23503" || pgErr.Code == "23001":
			return ErrDiscountHasRelations
		case pgErr.Code == "23514":
			return ErrInvalidDiscountData
		case pgErr.Code == "40001" || pgErr.Code == "40P01":
			return ErrDiscountStateConflict
		}
	}
	return err
}

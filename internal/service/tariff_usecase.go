package service

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/money"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrInvalidTariffID     = errors.New("ID тарифа должен быть положительным числом")
	ErrInvalidTariffData   = errors.New("некорректные данные тарифа: зона, название, длительность или положительная цена с точностью до копеек")
	ErrInvalidTariffFilter = errors.New("некорректный фильтр тарифов")
	ErrTariffTaken         = errors.New("тариф с таким названием и длительностью уже существует в этой зоне")
	ErrTariffHasRelations  = errors.New("тариф используется сессиями; удаление и изменение зоны или длительности запрещены")
	ErrTariffStateConflict = errors.New("конфликт конкурентного изменения тарифа")
)

type CreateTariffInput struct {
	ZoneID          int64
	Name            string
	DurationMinutes int
	Price           string
	IsActive        *bool
}

type UpdateTariffInput struct {
	ZoneID          *int64
	Name            *string
	DurationMinutes *int
	Price           *string
	IsActive        *bool
}

type TariffFilter struct {
	Limit, Offset int
	ZoneID        *int64
	IsActive      *bool
}

type TariffUseCase interface {
	CreateTariff(context.Context, database.DB, CreateTariffInput) (*model.Tariff, error)
	GetTariff(context.Context, database.DB, int64) (*model.Tariff, error)
	ListTariffs(context.Context, database.DB, TariffFilter) ([]model.Tariff, error)
	UpdateTariff(context.Context, database.DB, int64, UpdateTariffInput) (*model.Tariff, error)
	DeleteTariff(context.Context, database.DB, int64) error
}

type tariffService struct {
	tariffRepo repository.TariffRepository
	zoneRepo   repository.ZoneRepository
}

func NewTariffUseCase(tariffRepo repository.TariffRepository, zoneRepo repository.ZoneRepository) TariffUseCase {
	return &tariffService{tariffRepo: tariffRepo, zoneRepo: zoneRepo}
}

func (s *tariffService) CreateTariff(ctx context.Context, db database.DB, input CreateTariffInput) (*model.Tariff, error) {
	price, err := pricingValue(input.Price, false)
	if err != nil {
		return nil, ErrInvalidTariffData
	}
	tariff := &model.Tariff{ZoneID: input.ZoneID, Name: strings.TrimSpace(input.Name), DurationMinutes: input.DurationMinutes, Price: price, IsActive: true}
	if input.IsActive != nil {
		tariff.IsActive = *input.IsActive
	}
	if err := validateTariff(tariff); err != nil {
		return nil, err
	}
	if _, err := s.zoneRepo.GetZoneByID(ctx, db, tariff.ZoneID); err != nil {
		return nil, zoneError(err)
	}
	id, err := s.tariffRepo.CreateTariff(ctx, db, tariff)
	if err != nil {
		return nil, tariffError(err)
	}
	tariff.TariffID = id
	return tariff, nil
}

func (s *tariffService) GetTariff(ctx context.Context, db database.DB, id int64) (*model.Tariff, error) {
	if id <= 0 {
		return nil, ErrInvalidTariffID
	}
	tariff, err := s.tariffRepo.GetTariffByID(ctx, db, id)
	return tariff, tariffError(err)
}

func (s *tariffService) ListTariffs(ctx context.Context, db database.DB, filter TariffFilter) ([]model.Tariff, error) {
	if filter.Limit < 1 || filter.Limit > 100 || filter.Offset < 0 {
		return nil, ErrInvalidPagination
	}
	if filter.ZoneID != nil && *filter.ZoneID <= 0 {
		return nil, ErrInvalidTariffFilter
	}
	rows, err := s.tariffRepo.ListTariffs(ctx, db, repository.TariffFilter{Limit: filter.Limit, Offset: filter.Offset, ZoneID: filter.ZoneID, IsActive: filter.IsActive})
	if err != nil {
		return nil, err
	}
	result := make([]model.Tariff, 0, len(rows))
	for _, row := range rows {
		result = append(result, *row)
	}
	return result, nil
}

func (s *tariffService) UpdateTariff(ctx context.Context, db database.DB, id int64, input UpdateTariffInput) (*model.Tariff, error) {
	if id <= 0 {
		return nil, ErrInvalidTariffID
	}
	if input.ZoneID == nil && input.Name == nil && input.DurationMinutes == nil && input.Price == nil && input.IsActive == nil {
		return nil, ErrInvalidTariffData
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return nil, tariffError(err)
	}
	defer tx.Rollback(ctx)
	tariff, err := s.tariffRepo.GetTariffByIDForUpdate(ctx, tx, id)
	if err != nil {
		return nil, tariffError(err)
	}
	oldZone, oldDuration := tariff.ZoneID, tariff.DurationMinutes
	if input.ZoneID != nil {
		tariff.ZoneID = *input.ZoneID
	}
	if input.Name != nil {
		tariff.Name = strings.TrimSpace(*input.Name)
	}
	if input.DurationMinutes != nil {
		tariff.DurationMinutes = *input.DurationMinutes
	}
	if input.Price != nil {
		tariff.Price, err = pricingValue(*input.Price, false)
		if err != nil {
			return nil, ErrInvalidTariffData
		}
	}
	if input.IsActive != nil {
		tariff.IsActive = *input.IsActive
	}
	if err := validateTariff(tariff); err != nil {
		return nil, err
	}
	if tariff.ZoneID != oldZone || tariff.DurationMinutes != oldDuration {
		used, err := s.tariffRepo.TariffHasSessions(ctx, tx, id)
		if err != nil {
			return nil, tariffError(err)
		}
		if used {
			return nil, ErrTariffHasRelations
		}
	}
	if tariff.ZoneID != oldZone {
		if _, err := s.zoneRepo.GetZoneByID(ctx, tx, tariff.ZoneID); err != nil {
			return nil, zoneError(err)
		}
	}
	if err := s.tariffRepo.UpdateTariff(ctx, tx, tariff); err != nil {
		return nil, tariffError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, tariffError(err)
	}
	return tariff, nil
}

func (s *tariffService) DeleteTariff(ctx context.Context, db database.DB, id int64) error {
	if id <= 0 {
		return ErrInvalidTariffID
	}
	return tariffError(s.tariffRepo.DeleteTariff(ctx, db, id))
}

func validateTariff(t *model.Tariff) error {
	if t.ZoneID <= 0 || !validPricingText(t.Name, 80) || t.DurationMinutes < 1 || t.DurationMinutes > 2147483647 || !validPricingMoney(t.Price, false) {
		return ErrInvalidTariffData
	}
	return nil
}

// A05 retains the project's float64 model only after validating exact cents.
// Repository writes then use the existing money.Format for PostgreSQL NUMERIC.
func pricingValue(raw string, allowZero bool) (float64, error) {
	cents, err := money.ParseCents(raw)
	if err != nil || (!allowZero && cents == 0) {
		return 0, money.ErrInvalidDecimal
	}
	return float64(cents) / 100, nil
}

func validPricingMoney(value float64, allowZero bool) bool {
	_, err := pricingValue(strconv.FormatFloat(value, 'f', -1, 64), allowZero)
	return err == nil
}

func validPricingText(value string, maximum int) bool {
	return value != "" && utf8.ValidString(value) && utf8.RuneCountInString(value) <= maximum && !strings.ContainsRune(value, '\x00')
}

func tariffError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrTariffNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch {
		case pgErr.Code == "23505" && pgErr.ConstraintName == "uq_tariffs_zone_name_duration":
			return ErrTariffTaken
		case pgErr.Code == "23503" && pgErr.ConstraintName == "tariffs_zone_id_fkey":
			return ErrZoneNotFound
		case pgErr.Code == "23503" || pgErr.Code == "23001":
			return ErrTariffHasRelations
		case pgErr.Code == "23514":
			return ErrInvalidTariffData
		case pgErr.Code == "40001" || pgErr.Code == "40P01":
			return ErrTariffStateConflict
		}
	}
	return err
}

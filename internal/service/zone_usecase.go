package service

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode/utf8"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrInvalidZoneID    = errors.New("ID зоны должен быть положительным числом")
	ErrInvalidZoneData  = errors.New("некорректные данные зоны: название должно содержать от 1 до 80 символов, текст не должен содержать NUL")
	ErrZoneNotFound     = errors.New("зона не найдена")
	ErrZoneNameTaken    = errors.New("название зоны уже используется")
	ErrZoneHasRelations = errors.New("зона используется другими объектами; вместо удаления можно установить is_active=false")
)

type CreateZoneInput struct {
	Name        string
	Description *string
	IsActive    *bool
}

type UpdateZoneInput struct {
	Name           *string
	Description    *string
	DescriptionSet bool // Distinguishes an omitted description from an explicit NULL.
	IsActive       *bool
}

type ZoneUseCase interface {
	CreateZone(ctx context.Context, db database.DB, input CreateZoneInput) (*model.Zone, error)
	ListZones(ctx context.Context, db database.DB, limit, offset int) ([]model.Zone, error)
	GetZone(ctx context.Context, db database.DB, id int64) (*model.Zone, error)
	UpdateZone(ctx context.Context, db database.DB, id int64, input UpdateZoneInput) (*model.Zone, error)
	DeleteZone(ctx context.Context, db database.DB, id int64) error
}

type zoneService struct{ zoneRepo repository.ZoneRepository }

func NewZoneUseCase(zoneRepo repository.ZoneRepository) ZoneUseCase {
	return &zoneService{zoneRepo: zoneRepo}
}

func (s *zoneService) CreateZone(ctx context.Context, db database.DB, input CreateZoneInput) (*model.Zone, error) {
	zone := &model.Zone{Name: strings.TrimSpace(input.Name), IsActive: true}
	if input.Description != nil {
		zone.Description = sql.NullString{String: *input.Description, Valid: true}
	}
	if input.IsActive != nil {
		zone.IsActive = *input.IsActive
	}
	if err := validateZone(zone); err != nil {
		return nil, err
	}
	id, err := s.zoneRepo.CreateZone(ctx, db, zone)
	if err != nil {
		return nil, zoneError(err)
	}
	zone.ZoneID = id
	return zone, nil
}

func (s *zoneService) ListZones(ctx context.Context, db database.DB, limit, offset int) ([]model.Zone, error) {
	if limit < 1 || limit > 100 || offset < 0 {
		return nil, ErrInvalidPagination
	}
	zones, err := s.zoneRepo.ListZones(ctx, db, limit, offset)
	if err != nil {
		return nil, err
	}
	result := make([]model.Zone, 0, len(zones))
	for _, zone := range zones {
		result = append(result, *zone)
	}
	return result, nil
}

func (s *zoneService) GetZone(ctx context.Context, db database.DB, id int64) (*model.Zone, error) {
	if id <= 0 {
		return nil, ErrInvalidZoneID
	}
	zone, err := s.zoneRepo.GetZoneByID(ctx, db, id)
	return zone, zoneError(err)
}

func (s *zoneService) UpdateZone(ctx context.Context, db database.DB, id int64, input UpdateZoneInput) (*model.Zone, error) {
	if id <= 0 {
		return nil, ErrInvalidZoneID
	}
	if input.Name == nil && input.Description == nil && !input.DescriptionSet && input.IsActive == nil {
		return nil, ErrInvalidZoneData
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	// Read and write under one row lock so concurrent PATCH requests preserve
	// each other's fields instead of overwriting an older snapshot.
	zone, err := s.zoneRepo.GetZoneByIDForUpdate(ctx, tx, id)
	if err != nil {
		return nil, zoneError(err)
	}
	if input.Name != nil {
		zone.Name = strings.TrimSpace(*input.Name)
	}
	if input.DescriptionSet || input.Description != nil {
		zone.Description = sql.NullString{}
		if input.Description != nil {
			zone.Description = sql.NullString{String: *input.Description, Valid: true}
		}
	}
	if input.IsActive != nil {
		zone.IsActive = *input.IsActive
	}
	if err := validateZone(zone); err != nil {
		return nil, err
	}
	if err := s.zoneRepo.UpdateZone(ctx, tx, zone); err != nil {
		return nil, zoneError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, zoneError(err)
	}
	return zone, nil
}

func (s *zoneService) DeleteZone(ctx context.Context, db database.DB, id int64) error {
	if id <= 0 {
		return ErrInvalidZoneID
	}
	return zoneError(s.zoneRepo.DeleteZone(ctx, db, id))
}

func validateZone(zone *model.Zone) error {
	if zone.Name == "" || !utf8.ValidString(zone.Name) || utf8.RuneCountInString(zone.Name) > 80 || strings.ContainsRune(zone.Name, '\x00') {
		return ErrInvalidZoneData
	}
	if zone.Description.Valid && (!utf8.ValidString(zone.Description.String) || strings.ContainsRune(zone.Description.String, '\x00')) {
		return ErrInvalidZoneData
	}
	return nil
}

func zoneError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrZoneNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch {
		case pgErr.Code == "23505" && pgErr.ConstraintName == "zones_name_key":
			return ErrZoneNameTaken
		case pgErr.Code == "23503" || pgErr.Code == "23001":
			return ErrZoneHasRelations
		}
	}
	return err
}

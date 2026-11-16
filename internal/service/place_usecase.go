package service

import (
	"context"
	"errors"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrInvalidPlaceID       = errors.New("ID места должен быть положительным числом")
	ErrInvalidPlaceData     = errors.New("некорректные данные места: положительная зона, номер от 1 до 2147483647, статус active, maintenance или retired")
	ErrInvalidPlaceFilter   = errors.New("некорректный фильтр мест: положительный zone_id и статус active, maintenance или retired")
	ErrPlaceNumberTaken     = errors.New("номер места уже используется в этой зоне")
	ErrPlaceHasRelations    = errors.New("место связано с оборудованием, бронированиями или сессиями; физическое удаление запрещено")
	ErrPlaceStateConflict   = errors.New("изменение места конфликтует с активной сессией, бронированием или конкурентной операцией")
	ErrPlaceHistoryConflict = errors.New("нельзя перенести место в другую зону при наличии истории сессий или бронирований")
)

const maxPlaceNumber = 2147483647

type CreatePlaceInput struct {
	ZoneID      int64
	PlaceNumber int
	Status      *string
}

type UpdatePlaceInput struct {
	ZoneID      *int64
	PlaceNumber *int
	Status      *string
}

type PlaceFilter struct {
	Limit, Offset int
	ZoneID        *int64
	Status        *string
}

type PlaceUseCase interface {
	CreatePlace(ctx context.Context, db database.DB, input CreatePlaceInput) (*model.Place, error)
	GetPlace(ctx context.Context, db database.DB, id int64) (*model.Place, error)
	ListPlaces(ctx context.Context, db database.DB, filter PlaceFilter) ([]model.Place, error)
	UpdatePlace(ctx context.Context, db database.DB, id int64, input UpdatePlaceInput) (*model.Place, error)
	DeletePlace(ctx context.Context, db database.DB, id int64) error
}

type placeService struct{ zoneRepo repository.ZoneRepository }

func NewPlaceUseCase(zoneRepo repository.ZoneRepository) PlaceUseCase {
	return &placeService{zoneRepo: zoneRepo}
}

func (s *placeService) CreatePlace(ctx context.Context, db database.DB, input CreatePlaceInput) (*model.Place, error) {
	place := &model.Place{ZoneID: input.ZoneID, PlaceNumber: input.PlaceNumber, Status: "active"}
	if input.Status != nil {
		place.Status = *input.Status
	}
	if err := validatePlace(place); err != nil {
		return nil, err
	}
	if _, err := s.zoneRepo.GetZoneByID(ctx, db, place.ZoneID); err != nil {
		return nil, zoneError(err)
	}
	id, err := s.zoneRepo.CreatePlace(ctx, db, place)
	if err != nil {
		return nil, placeError(err)
	}
	place.PlaceID = id
	return place, nil
}

func (s *placeService) GetPlace(ctx context.Context, db database.DB, id int64) (*model.Place, error) {
	if id <= 0 {
		return nil, ErrInvalidPlaceID
	}
	place, err := s.zoneRepo.GetPlaceByID(ctx, db, id)
	return place, placeError(err)
}

func (s *placeService) ListPlaces(ctx context.Context, db database.DB, filter PlaceFilter) ([]model.Place, error) {
	if filter.Limit < 1 || filter.Limit > 100 || filter.Offset < 0 {
		return nil, ErrInvalidPagination
	}
	if (filter.ZoneID != nil && *filter.ZoneID <= 0) || (filter.Status != nil && !validPlaceStatus(*filter.Status)) {
		return nil, ErrInvalidPlaceFilter
	}
	places, err := s.zoneRepo.ListPlaces(ctx, db, repository.PlaceFilter{
		Limit: filter.Limit, Offset: filter.Offset, ZoneID: filter.ZoneID, Status: filter.Status,
	})
	if err != nil {
		return nil, err
	}
	result := make([]model.Place, 0, len(places))
	for _, place := range places {
		result = append(result, *place)
	}
	return result, nil
}

func (s *placeService) UpdatePlace(ctx context.Context, db database.DB, id int64, input UpdatePlaceInput) (*model.Place, error) {
	if id <= 0 {
		return nil, ErrInvalidPlaceID
	}
	if input.ZoneID == nil && input.PlaceNumber == nil && input.Status == nil {
		return nil, ErrInvalidPlaceData
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	place, err := s.zoneRepo.GetPlaceByIDForUpdate(ctx, tx, id)
	if err != nil {
		return nil, placeError(err)
	}
	oldZone, oldStatus := place.ZoneID, place.Status
	if input.ZoneID != nil {
		place.ZoneID = *input.ZoneID
	}
	if input.PlaceNumber != nil {
		place.PlaceNumber = *input.PlaceNumber
	}
	if input.Status != nil {
		place.Status = *input.Status
	}
	if err := validatePlace(place); err != nil {
		return nil, err
	}
	zoneChanged := place.ZoneID != oldZone
	disabling := place.Status != oldStatus && place.Status != "active"
	if zoneChanged || disabling {
		// This is a separate statement after acquiring the lock, so it sees any
		// session/reservation that committed while the PATCH waited for the row.
		usage, err := s.zoneRepo.GetPlaceUsage(ctx, tx, id)
		if err != nil {
			return nil, placeError(err)
		}
		if zoneChanged && usage.HasHistory {
			return nil, ErrPlaceHistoryConflict
		}
		if disabling && (usage.HasActiveSession || usage.HasUpcomingReservations) {
			return nil, ErrPlaceStateConflict
		}
	}
	if zoneChanged {
		if _, err := s.zoneRepo.GetZoneByID(ctx, tx, place.ZoneID); err != nil {
			return nil, zoneError(err)
		}
	}
	if err := s.zoneRepo.UpdatePlace(ctx, tx, place); err != nil {
		return nil, placeError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, placeError(err)
	}
	return place, nil
}

func (s *placeService) DeletePlace(ctx context.Context, db database.DB, id int64) error {
	if id <= 0 {
		return ErrInvalidPlaceID
	}
	return placeError(s.zoneRepo.DeletePlace(ctx, db, id))
}

func validatePlace(place *model.Place) error {
	if place.ZoneID <= 0 || place.PlaceNumber <= 0 || place.PlaceNumber > maxPlaceNumber || !validPlaceStatus(place.Status) {
		return ErrInvalidPlaceData
	}
	return nil
}

func validPlaceStatus(status string) bool {
	return status == "active" || status == "maintenance" || status == "retired"
}

func placeError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrPlaceNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch {
		case pgErr.Code == "23505" && pgErr.ConstraintName == "uq_places_zone_number":
			return ErrPlaceNumberTaken
		case pgErr.Code == "23503" && pgErr.ConstraintName == "places_zone_id_fkey":
			return ErrZoneNotFound
		case pgErr.Code == "23503" || pgErr.Code == "23001":
			return ErrPlaceHasRelations
		case pgErr.Code == "23514":
			return ErrInvalidPlaceData
		case pgErr.Code == "40001" || pgErr.Code == "40P01":
			return ErrPlaceStateConflict
		}
	}
	return err
}

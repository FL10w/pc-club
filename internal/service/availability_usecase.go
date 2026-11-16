package service

import (
	"context"
	"errors"
	"time"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/repository"
)

var (
	ErrInvalidAvailabilityInterval = errors.New("укажите будущий интервал с окончанием строго позже начала и длительностью не более 30 дней")
	ErrInvalidAvailabilityFilter   = errors.New("zone_id должен быть положительным числом")
)

const MaxAvailabilityDuration = 30 * 24 * time.Hour

type AvailabilityFilter struct {
	StartsAt, EndsAt time.Time
	ZoneID           *int64
	Limit, Offset    int
}

type AvailabilityResult struct {
	StartsAt, EndsAt time.Time
	Places           []model.AvailablePlace
}

type AvailabilityUseCase interface {
	FindAvailablePlaces(context.Context, database.DB, AvailabilityFilter) (*AvailabilityResult, error)
}

type availabilityService struct {
	availabilityRepo repository.AvailabilityRepository
	zoneRepo         repository.ZoneRepository
	now              func() time.Time
}

func NewAvailabilityUseCase(availabilityRepo repository.AvailabilityRepository, zoneRepo repository.ZoneRepository, now func() time.Time) AvailabilityUseCase {
	if now == nil {
		now = time.Now
	}
	return &availabilityService{availabilityRepo: availabilityRepo, zoneRepo: zoneRepo, now: now}
}

func (s *availabilityService) FindAvailablePlaces(ctx context.Context, db database.DB, filter AvailabilityFilter) (*AvailabilityResult, error) {
	if filter.Limit < 1 || filter.Limit > 100 || filter.Offset < 0 {
		return nil, ErrInvalidPagination
	}
	if filter.ZoneID != nil && *filter.ZoneID <= 0 {
		return nil, ErrInvalidAvailabilityFilter
	}
	// Match PostgreSQL's microsecond resolution before comparing boundaries.
	filter.StartsAt = filter.StartsAt.UTC().Truncate(time.Microsecond)
	filter.EndsAt = filter.EndsAt.UTC().Truncate(time.Microsecond)
	if !validAvailabilityTime(filter.StartsAt) || !validAvailabilityTime(filter.EndsAt) ||
		!filter.EndsAt.After(filter.StartsAt) || filter.EndsAt.After(filter.StartsAt.Add(MaxAvailabilityDuration)) ||
		filter.StartsAt.Before(s.now().UTC().Truncate(time.Microsecond)) {
		return nil, ErrInvalidAvailabilityInterval
	}
	if filter.ZoneID != nil {
		if _, err := s.zoneRepo.GetZoneByID(ctx, db, *filter.ZoneID); err != nil {
			return nil, zoneError(err)
		}
	}
	places, err := s.availabilityRepo.FindAvailablePlaces(ctx, db, repository.AvailabilityFilter{
		StartsAt: filter.StartsAt, EndsAt: filter.EndsAt, ZoneID: filter.ZoneID, Limit: filter.Limit, Offset: filter.Offset,
	})
	if err != nil {
		return nil, err
	}
	if places == nil {
		places = make([]model.AvailablePlace, 0)
	}
	return &AvailabilityResult{StartsAt: filter.StartsAt, EndsAt: filter.EndsAt, Places: places}, nil
}

func validAvailabilityTime(value time.Time) bool {
	return !value.IsZero() && value.Year() >= 1 && value.Year() <= 9999
}

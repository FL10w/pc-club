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

type AvailabilityService struct {
	availabilityRepo repository.AvailabilityRepository
	zoneRepo         repository.ZoneRepository
	now              func() time.Time
}

func NewAvailabilityService(availabilityRepo repository.AvailabilityRepository, zoneRepo repository.ZoneRepository, now func() time.Time) *AvailabilityService {
	if now == nil {
		now = time.Now
	}
	return &AvailabilityService{availabilityRepo: availabilityRepo, zoneRepo: zoneRepo, now: now}
}

func (s *AvailabilityService) FindAvailablePlaces(ctx context.Context, db database.DB, filter model.AvailabilityFilter) (*model.AvailabilityResult, error) {
	if !validPagination(filter.Limit, filter.Offset) {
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
	places, err := s.availabilityRepo.FindAvailablePlaces(ctx, db, filter)
	if err != nil {
		return nil, err
	}
	if places == nil {
		places = make([]model.AvailablePlace, 0)
	}
	return &model.AvailabilityResult{StartsAt: filter.StartsAt, EndsAt: filter.EndsAt, Places: places}, nil
}

func validAvailabilityTime(value time.Time) bool {
	return !value.IsZero() && value.Year() >= 1 && value.Year() <= 9999
}

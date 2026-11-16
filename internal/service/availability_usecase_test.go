package service

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5"
)

type availabilityUnitRepo struct {
	repository.AvailabilityRepository
	find func(database.DB, repository.AvailabilityFilter) ([]model.AvailablePlace, error)
}

func (r *availabilityUnitRepo) FindAvailablePlaces(_ context.Context, db database.DB, filter repository.AvailabilityFilter) ([]model.AvailablePlace, error) {
	return r.find(db, filter)
}

type availabilityUnitZones struct {
	repository.ZoneRepository
	get func(database.DB, int64) (*model.Zone, error)
}

func (r *availabilityUnitZones) GetZoneByID(_ context.Context, db database.DB, id int64) (*model.Zone, error) {
	return r.get(db, id)
}

func availabilityUnitNow() time.Time {
	return time.Date(2026, time.November, 16, 12, 0, 0, 0, time.UTC)
}

func availabilityUnitFilter() AvailabilityFilter {
	return AvailabilityFilter{StartsAt: availabilityUnitNow().Add(time.Hour), EndsAt: availabilityUnitNow().Add(2 * time.Hour), Limit: 50}
}

func availabilityZoneID(value int64) *int64 { return &value }

func TestAvailabilityNormalizesTimesAndPassesOneReadToRepository(t *testing.T) {
	db := &struct{ database.DB }{}
	filter := availabilityUnitFilter()
	offset := time.FixedZone("UTC+03", 3*60*60)
	filter.StartsAt = filter.StartsAt.In(offset).Add(123456789 * time.Nanosecond)
	filter.EndsAt = filter.EndsAt.In(offset).Add(987654321 * time.Nanosecond)
	filter.Limit, filter.Offset = 10, 3
	want := []model.AvailablePlace{{PlaceID: 17, ZoneID: 2, ZoneName: "VIP", PlaceNumber: 4, DeviceID: 8, CPU: "CPU", GPU: "GPU", RamGB: 32}}
	calls, clockCalls := 0, 0
	repo := &availabilityUnitRepo{find: func(gotDB database.DB, got repository.AvailabilityFilter) ([]model.AvailablePlace, error) {
		calls++
		if gotDB != db || !got.StartsAt.Equal(filter.StartsAt.Truncate(time.Microsecond)) || !got.EndsAt.Equal(filter.EndsAt.Truncate(time.Microsecond)) || got.StartsAt.Location() != time.UTC || got.EndsAt.Location() != time.UTC || got.Limit != 10 || got.Offset != 3 || got.ZoneID != nil {
			t.Fatalf("incorrect repository filter: %+v", got)
		}
		return want, nil
	}}
	svc := NewAvailabilityUseCase(repo, &availabilityUnitZones{}, func() time.Time { clockCalls++; return availabilityUnitNow() })
	result, err := svc.FindAvailablePlaces(context.Background(), db, filter)
	if err != nil || result == nil || !reflect.DeepEqual(result.Places, want) || !result.StartsAt.Equal(filter.StartsAt.Truncate(time.Microsecond)) || !result.EndsAt.Equal(filter.EndsAt.Truncate(time.Microsecond)) || calls != 1 || clockCalls != 1 {
		t.Fatalf("result=%+v err=%v reads=%d clock=%d", result, err, calls, clockCalls)
	}
}

func TestAvailabilityEmptyResultUsesAnEmptySlice(t *testing.T) {
	repo := &availabilityUnitRepo{find: func(database.DB, repository.AvailabilityFilter) ([]model.AvailablePlace, error) { return nil, nil }}
	result, err := NewAvailabilityUseCase(repo, &availabilityUnitZones{}, availabilityUnitNow).FindAvailablePlaces(context.Background(), nil, availabilityUnitFilter())
	if err != nil || result == nil || result.Places == nil || len(result.Places) != 0 {
		t.Fatalf("empty result: %#v err=%v", result, err)
	}
}

func TestAvailabilityRejectsInvalidIntervalsBeforeStorage(t *testing.T) {
	now := availabilityUnitNow()
	for _, tc := range []struct {
		name     string
		from, to time.Time
	}{
		{"missing start", time.Time{}, now.Add(time.Hour)},
		{"missing end", now.Add(time.Hour), time.Time{}},
		{"past", now.Add(-time.Microsecond), now.Add(time.Hour)},
		{"zero", now.Add(time.Hour), now.Add(time.Hour)},
		{"reversed", now.Add(2 * time.Hour), now.Add(time.Hour)},
		{"too long", now.Add(time.Hour), now.Add(time.Hour + 30*24*time.Hour + time.Microsecond)},
		{"year zero", time.Date(0, 1, 1, 0, 0, 0, 0, time.UTC), now.Add(time.Hour)},
		{"year overflow", now.Add(time.Hour), time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)},
		{"submicrosecond collapse", now.Add(time.Hour), now.Add(time.Hour + time.Nanosecond)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			filter := availabilityUnitFilter()
			filter.StartsAt, filter.EndsAt = tc.from, tc.to
			_, err := NewAvailabilityUseCase(&availabilityUnitRepo{}, &availabilityUnitZones{}, availabilityUnitNow).FindAvailablePlaces(context.Background(), nil, filter)
			if !errors.Is(err, ErrInvalidAvailabilityInterval) {
				t.Fatalf("wanted invalid interval, got %v", err)
			}
		})
	}
}

func TestAvailabilityAllowsNowAndMaximumDuration(t *testing.T) {
	repo := &availabilityUnitRepo{find: func(database.DB, repository.AvailabilityFilter) ([]model.AvailablePlace, error) {
		return []model.AvailablePlace{}, nil
	}}
	svc := NewAvailabilityUseCase(repo, &availabilityUnitZones{}, availabilityUnitNow)
	filter := availabilityUnitFilter()
	filter.StartsAt, filter.EndsAt = availabilityUnitNow(), availabilityUnitNow().Add(30*24*time.Hour)
	if _, err := svc.FindAvailablePlaces(context.Background(), nil, filter); err != nil {
		t.Fatalf("valid boundary rejected: %v", err)
	}
}

func TestAvailabilityRejectsBadFiltersAndPaginationBeforeStorage(t *testing.T) {
	for _, filter := range []AvailabilityFilter{
		{StartsAt: availabilityUnitNow().Add(time.Hour), EndsAt: availabilityUnitNow().Add(2 * time.Hour), Limit: 0},
		{StartsAt: availabilityUnitNow().Add(time.Hour), EndsAt: availabilityUnitNow().Add(2 * time.Hour), Limit: 101},
		{StartsAt: availabilityUnitNow().Add(time.Hour), EndsAt: availabilityUnitNow().Add(2 * time.Hour), Limit: 50, Offset: -1},
	} {
		if _, err := NewAvailabilityUseCase(&availabilityUnitRepo{}, &availabilityUnitZones{}, availabilityUnitNow).FindAvailablePlaces(context.Background(), nil, filter); !errors.Is(err, ErrInvalidPagination) {
			t.Fatalf("bad pagination: %v", err)
		}
	}
	for _, id := range []int64{0, -1} {
		filter := availabilityUnitFilter()
		filter.ZoneID = &id
		if _, err := NewAvailabilityUseCase(&availabilityUnitRepo{}, &availabilityUnitZones{}, availabilityUnitNow).FindAvailablePlaces(context.Background(), nil, filter); !errors.Is(err, ErrInvalidAvailabilityFilter) {
			t.Fatalf("bad zone filter: %v", err)
		}
	}
}

func TestAvailabilityChecksZoneWithoutTreatingInactiveAsMissing(t *testing.T) {
	filter := availabilityUnitFilter()
	filter.ZoneID = availabilityZoneID(9)
	for _, active := range []bool{true, false} {
		checked := false
		zones := &availabilityUnitZones{get: func(_ database.DB, id int64) (*model.Zone, error) {
			if id != 9 {
				t.Fatalf("zone=%d", id)
			}
			checked = true
			return &model.Zone{ZoneID: id, IsActive: active}, nil
		}}
		repo := &availabilityUnitRepo{find: func(_ database.DB, got repository.AvailabilityFilter) ([]model.AvailablePlace, error) {
			if !checked || got.ZoneID == nil || *got.ZoneID != 9 {
				t.Fatal("zone was not checked before the search")
			}
			return nil, nil
		}}
		if _, err := NewAvailabilityUseCase(repo, zones, availabilityUnitNow).FindAvailablePlaces(context.Background(), nil, filter); err != nil {
			t.Fatalf("existing inactive=%v zone should not be404: %v", !active, err)
		}
	}
	zones := &availabilityUnitZones{get: func(database.DB, int64) (*model.Zone, error) { return nil, pgx.ErrNoRows }}
	if _, err := NewAvailabilityUseCase(&availabilityUnitRepo{}, zones, availabilityUnitNow).FindAvailablePlaces(context.Background(), nil, filter); !errors.Is(err, ErrZoneNotFound) {
		t.Fatalf("missing zone: %v", err)
	}
}

func TestAvailabilityPropagatesStorageFailures(t *testing.T) {
	failure := errors.New("database unavailable")
	filter := availabilityUnitFilter()
	repo := &availabilityUnitRepo{find: func(database.DB, repository.AvailabilityFilter) ([]model.AvailablePlace, error) { return nil, failure }}
	if _, err := NewAvailabilityUseCase(repo, &availabilityUnitZones{}, availabilityUnitNow).FindAvailablePlaces(context.Background(), nil, filter); !errors.Is(err, failure) {
		t.Fatalf("repository error lost: %v", err)
	}
	filter.ZoneID = availabilityZoneID(9)
	zones := &availabilityUnitZones{get: func(database.DB, int64) (*model.Zone, error) { return nil, failure }}
	if _, err := NewAvailabilityUseCase(&availabilityUnitRepo{}, zones, availabilityUnitNow).FindAvailablePlaces(context.Background(), nil, filter); !errors.Is(err, failure) {
		t.Fatalf("zone error lost: %v", err)
	}
}

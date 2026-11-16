package repository

import (
	"context"
	"time"

	"myproject/internal/database"
	"myproject/internal/model"
)

type AvailabilityFilter struct {
	StartsAt, EndsAt time.Time
	ZoneID           *int64
	Limit, Offset    int
}

type AvailabilityRepository interface {
	FindAvailablePlaces(context.Context, database.DB, AvailabilityFilter) ([]model.AvailablePlace, error)
}

// The SQL function owns availability rules and can be inlined by PostgreSQL,
// allowing this ORDER BY/LIMIT to use existing indexes without loading all rows.
const availablePlacesSelect = `SELECT place_id, zone_id, zone_name, place_number,
	device_id, cpu, gpu, ram_gb
	FROM public.find_available_places($1, $2, $3)
	ORDER BY place_id ASC LIMIT $4 OFFSET $5`

type pgAvailabilityRepository struct{}

func NewAvailabilityRepository() AvailabilityRepository { return &pgAvailabilityRepository{} }

func (r *pgAvailabilityRepository) FindAvailablePlaces(ctx context.Context, db database.DB, filter AvailabilityFilter) ([]model.AvailablePlace, error) {
	rows, err := db.Query(ctx, availablePlacesSelect, filter.StartsAt, filter.EndsAt, filter.ZoneID, filter.Limit, filter.Offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	places := make([]model.AvailablePlace, 0)
	for rows.Next() {
		var place model.AvailablePlace
		if err := rows.Scan(&place.PlaceID, &place.ZoneID, &place.ZoneName, &place.PlaceNumber, &place.DeviceID, &place.CPU, &place.GPU, &place.RamGB); err != nil {
			return nil, err
		}
		places = append(places, place)
	}
	return places, rows.Err()
}

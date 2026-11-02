package repository

import (
	"context"

	"myproject/internal/database"
	"myproject/internal/model"
)

// ZoneRepository abstracts zones/places/devices access.
type ZoneRepository interface {
	CreateZone(ctx context.Context, db database.DB, z *model.Zone) (int64, error)
	GetZoneByID(ctx context.Context, db database.DB, id int64) (*model.Zone, error)
	GetZones(ctx context.Context, db database.DB) ([]*model.Zone, error)
	CreatePlace(ctx context.Context, db database.DB, p *model.Place) (int64, error)
	GetPlaceByID(ctx context.Context, db database.DB, id int64) (*model.Place, error)
	CreateDevice(ctx context.Context, db database.DB, d *model.Device) (int64, error)
	GetDeviceByPlace(ctx context.Context, db database.DB, placeID int64) (*model.Device, error)
}

const (
	zonesInsert = `
		INSERT INTO zones (name, description, is_active)
		VALUES ($1, $2, $3) RETURNING zone_id, name, description, is_active, created_at, updated_at`
	zonesSelectByID = `SELECT zone_id, name, description, is_active, created_at, updated_at
		FROM zones WHERE zone_id = $1`
	zonesAll = `SELECT zone_id, name, description, is_active, created_at, updated_at FROM zones`

	placesInsert = `
		INSERT INTO places (zone_id, place_number, status)
		VALUES ($1, $2, $3) RETURNING place_id, zone_id, place_number, status, created_at, updated_at`
	placesSelectByID = `SELECT place_id, zone_id, place_number, status, created_at, updated_at
		FROM places WHERE place_id = $1`

	devicesInsert = `
		INSERT INTO devices (place_id, inventory_code, cpu, gpu, ram_gb, storage_gb, operating_system, status)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING device_id, place_id, inventory_code, cpu, gpu, ram_gb, storage_gb, operating_system, status, created_at, updated_at`
	devicesSelectByPlace = `SELECT device_id, place_id, inventory_code, cpu, gpu, ram_gb, storage_gb, operating_system, status, created_at, updated_at
		FROM devices WHERE place_id = $1`
)

type pgZoneRepository struct{}

func NewZoneRepository() ZoneRepository {
	return &pgZoneRepository{}
}

func (r *pgZoneRepository) CreateZone(ctx context.Context, db database.DB, z *model.Zone) (int64, error) {
	var id int64
	err := db.QueryRow(ctx, zonesInsert, z.Name, z.Description, z.IsActive).Scan(
		&id, &z.Name, &z.Description, &z.IsActive, &z.CreatedAt, &z.UpdatedAt,
	)
	return id, err
}

func (r *pgZoneRepository) GetZoneByID(ctx context.Context, db database.DB, id int64) (*model.Zone, error) {
	z := &model.Zone{}
	err := db.QueryRow(ctx, zonesSelectByID, id).Scan(
		&z.ZoneID, &z.Name, &z.Description, &z.IsActive, &z.CreatedAt, &z.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return z, nil
}

func (r *pgZoneRepository) GetZones(ctx context.Context, db database.DB) ([]*model.Zone, error) {
	rows, err := db.Query(ctx, zonesAll)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var zones []*model.Zone
	for rows.Next() {
		z := &model.Zone{}
		if err := rows.Scan(&z.ZoneID, &z.Name, &z.Description, &z.IsActive, &z.CreatedAt, &z.UpdatedAt); err != nil {
			return nil, err
		}
		zones = append(zones, z)
	}
	return zones, rows.Err()
}

func (r *pgZoneRepository) CreatePlace(ctx context.Context, db database.DB, p *model.Place) (int64, error) {
	var id int64
	err := db.QueryRow(ctx, placesInsert, p.ZoneID, p.PlaceNumber, p.Status).Scan(
		&id, &p.ZoneID, &p.PlaceNumber, &p.Status, &p.CreatedAt, &p.UpdatedAt,
	)
	return id, err
}

func (r *pgZoneRepository) GetPlaceByID(ctx context.Context, db database.DB, id int64) (*model.Place, error) {
	p := &model.Place{}
	err := db.QueryRow(ctx, placesSelectByID, id).Scan(
		&p.PlaceID, &p.ZoneID, &p.PlaceNumber, &p.Status, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return p, nil
}

func (r *pgZoneRepository) CreateDevice(ctx context.Context, db database.DB, d *model.Device) (int64, error) {
	var id int64
	err := db.QueryRow(ctx, devicesInsert,
		d.PlaceID, d.InventoryCode, d.CPU, d.GPU, d.RamGB, d.StorageGB, d.OperatingSystem, d.Status).Scan(
		&id, &d.PlaceID, &d.InventoryCode, &d.CPU, &d.GPU, &d.RamGB, &d.StorageGB,
		&d.OperatingSystem, &d.Status, &d.CreatedAt, &d.UpdatedAt,
	)
	return id, err
}

func (r *pgZoneRepository) GetDeviceByPlace(ctx context.Context, db database.DB, placeID int64) (*model.Device, error) {
	d := &model.Device{}
	err := db.QueryRow(ctx, devicesSelectByPlace, placeID).Scan(
		&d.DeviceID, &d.PlaceID, &d.InventoryCode, &d.CPU, &d.GPU, &d.RamGB,
		&d.StorageGB, &d.OperatingSystem, &d.Status, &d.CreatedAt, &d.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return d, nil
}

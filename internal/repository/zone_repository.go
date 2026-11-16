package repository

import (
	"context"

	"myproject/internal/database"
	"myproject/internal/model"

	"github.com/jackc/pgx/v5"
)

// ZoneRepository abstracts zones/places/devices access.
type ZoneRepository interface {
	CreateZone(ctx context.Context, db database.DB, z *model.Zone) (int64, error)
	GetZoneByID(ctx context.Context, db database.DB, id int64) (*model.Zone, error)
	GetZones(ctx context.Context, db database.DB) ([]*model.Zone, error)
	ListZones(ctx context.Context, db database.DB, limit, offset int) ([]*model.Zone, error)
	GetZoneByIDForUpdate(ctx context.Context, db database.DB, id int64) (*model.Zone, error)
	UpdateZone(ctx context.Context, db database.DB, z *model.Zone) error
	DeleteZone(ctx context.Context, db database.DB, id int64) error
	CreatePlace(ctx context.Context, db database.DB, p *model.Place) (int64, error)
	GetPlaceByID(ctx context.Context, db database.DB, id int64) (*model.Place, error)
	ListPlaces(ctx context.Context, db database.DB, filter PlaceFilter) ([]*model.Place, error)
	GetPlaceByIDForUpdate(ctx context.Context, db database.DB, id int64) (*model.Place, error)
	GetPlaceUsage(ctx context.Context, db database.DB, id int64) (PlaceUsage, error)
	UpdatePlace(ctx context.Context, db database.DB, p *model.Place) error
	DeletePlace(ctx context.Context, db database.DB, id int64) error
	CreateDevice(ctx context.Context, db database.DB, d *model.Device) (int64, error)
	GetDeviceByPlace(ctx context.Context, db database.DB, placeID int64) (*model.Device, error)
	GetDeviceByID(ctx context.Context, db database.DB, id int64) (*model.Device, error)
	GetDeviceByIDForUpdate(ctx context.Context, db database.DB, id int64) (*model.Device, error)
	ListDevices(ctx context.Context, db database.DB, filter DeviceFilter) ([]*model.Device, error)
	UpdateDevice(ctx context.Context, db database.DB, d *model.Device) error
	DeleteDevice(ctx context.Context, db database.DB, id int64) error
}

type PlaceFilter struct {
	Limit, Offset int
	ZoneID        *int64
	Status        *string
}

type PlaceUsage struct {
	HasHistory              bool
	HasActiveSession        bool
	HasUpcomingReservations bool
}

type DeviceFilter struct {
	Limit, Offset int
	PlaceID       *int64
	Status        *string
}

const (
	zonesInsert = `
		INSERT INTO zones (name, description, is_active)
		VALUES ($1, $2, $3) RETURNING zone_id, name, description, is_active, created_at, updated_at`
	zonesSelectByID = `SELECT zone_id, name, description, is_active, created_at, updated_at
		FROM zones WHERE zone_id = $1`
	zonesAll = `SELECT zone_id, name, description, is_active, created_at, updated_at
		FROM zones ORDER BY zone_id`
	zonesUpdate = `UPDATE zones SET name = $2, description = $3, is_active = $4
		WHERE zone_id = $1 RETURNING name, description, is_active, created_at, updated_at`
	zonesDelete = `DELETE FROM zones WHERE zone_id = $1`

	placesInsert = `
		INSERT INTO places (zone_id, place_number, status)
		VALUES ($1, $2, $3) RETURNING place_id, zone_id, place_number, status, created_at, updated_at`
	placesSelectByID = `SELECT place_id, zone_id, place_number, status, created_at, updated_at
		FROM places WHERE place_id = $1`
	placesList = `SELECT place_id, zone_id, place_number, status, created_at, updated_at
		FROM places WHERE ($1::bigint IS NULL OR zone_id = $1)
		AND ($2::text IS NULL OR status = $2)
		ORDER BY place_id LIMIT $3 OFFSET $4`
	placesUsage = `SELECT
		EXISTS (SELECT 1 FROM sessions WHERE place_id = $1)
		    OR EXISTS (SELECT 1 FROM reservations WHERE place_id = $1),
		EXISTS (SELECT 1 FROM sessions WHERE place_id = $1 AND status = 'active'),
		EXISTS (SELECT 1 FROM reservations WHERE place_id = $1
		    AND status IN ('pending', 'confirmed') AND ends_at > statement_timestamp())`
	placesUpdate = `UPDATE places SET zone_id = $2, place_number = $3, status = $4
		WHERE place_id = $1 RETURNING zone_id, place_number, status, created_at, updated_at`
	placesDelete = `DELETE FROM places WHERE place_id = $1`

	devicesInsert = `
		INSERT INTO devices (place_id, inventory_code, cpu, gpu, ram_gb, storage_gb, operating_system, status)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING device_id, place_id, inventory_code, cpu, gpu, ram_gb, storage_gb, operating_system, status, created_at, updated_at`
	devicesSelect        = `SELECT device_id, place_id, inventory_code, cpu, gpu, ram_gb, storage_gb, operating_system, status, created_at, updated_at FROM devices`
	devicesSelectByPlace = devicesSelect + ` WHERE place_id = $1`
	devicesSelectByID    = devicesSelect + ` WHERE device_id = $1`
	devicesList          = devicesSelect + ` WHERE ($1::bigint IS NULL OR place_id = $1)
		AND ($2::text IS NULL OR status = $2) ORDER BY device_id LIMIT $3 OFFSET $4`
	devicesUpdate = `UPDATE devices SET place_id = $2, inventory_code = $3, cpu = $4,
		gpu = $5, ram_gb = $6, storage_gb = $7, operating_system = $8, status = $9
		WHERE device_id = $1
		RETURNING device_id, place_id, inventory_code, cpu, gpu, ram_gb, storage_gb, operating_system, status, created_at, updated_at`
	devicesDelete = `DELETE FROM devices WHERE device_id = $1`
)

type pgZoneRepository struct{}

func NewZoneRepository() ZoneRepository {
	return &pgZoneRepository{}
}

func (r *pgZoneRepository) CreateZone(ctx context.Context, db database.DB, z *model.Zone) (int64, error) {
	err := db.QueryRow(ctx, zonesInsert, z.Name, z.Description, z.IsActive).Scan(
		&z.ZoneID, &z.Name, &z.Description, &z.IsActive, &z.CreatedAt, &z.UpdatedAt,
	)
	return z.ZoneID, err
}

func (r *pgZoneRepository) GetZoneByID(ctx context.Context, db database.DB, id int64) (*model.Zone, error) {
	return scanZone(db.QueryRow(ctx, zonesSelectByID, id))
}

// The caller must hold a transaction for this lock to protect a partial update.
func (r *pgZoneRepository) GetZoneByIDForUpdate(ctx context.Context, db database.DB, id int64) (*model.Zone, error) {
	return scanZone(db.QueryRow(ctx, zonesSelectByID+" FOR UPDATE", id))
}

func scanZone(row pgx.Row) (*model.Zone, error) {
	z := &model.Zone{}
	err := row.Scan(
		&z.ZoneID, &z.Name, &z.Description, &z.IsActive, &z.CreatedAt, &z.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return z, nil
}

func (r *pgZoneRepository) GetZones(ctx context.Context, db database.DB) ([]*model.Zone, error) {
	return r.queryZones(ctx, db, zonesAll)
}

func (r *pgZoneRepository) ListZones(ctx context.Context, db database.DB, limit, offset int) ([]*model.Zone, error) {
	return r.queryZones(ctx, db, zonesAll+" LIMIT $1 OFFSET $2", limit, offset)
}

func (r *pgZoneRepository) queryZones(ctx context.Context, db database.DB, query string, args ...any) ([]*model.Zone, error) {
	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	zones := make([]*model.Zone, 0)
	for rows.Next() {
		z := &model.Zone{}
		if err := rows.Scan(&z.ZoneID, &z.Name, &z.Description, &z.IsActive, &z.CreatedAt, &z.UpdatedAt); err != nil {
			return nil, err
		}
		zones = append(zones, z)
	}
	return zones, rows.Err()
}

func (r *pgZoneRepository) UpdateZone(ctx context.Context, db database.DB, z *model.Zone) error {
	// PostgreSQL's existing trg_zones_updated_at owns the timestamp.
	return db.QueryRow(ctx, zonesUpdate, z.ZoneID, z.Name, z.Description, z.IsActive).Scan(
		&z.Name, &z.Description, &z.IsActive, &z.CreatedAt, &z.UpdatedAt,
	)
}

func (r *pgZoneRepository) DeleteZone(ctx context.Context, db database.DB, id int64) error {
	// Existing foreign keys atomically reject deletion of a referenced zone.
	result, err := db.Exec(ctx, zonesDelete, id)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return nil
}

func (r *pgZoneRepository) CreatePlace(ctx context.Context, db database.DB, p *model.Place) (int64, error) {
	var id int64
	err := db.QueryRow(ctx, placesInsert, p.ZoneID, p.PlaceNumber, p.Status).Scan(
		&id, &p.ZoneID, &p.PlaceNumber, &p.Status, &p.CreatedAt, &p.UpdatedAt,
	)
	return id, err
}

func (r *pgZoneRepository) GetPlaceByID(ctx context.Context, db database.DB, id int64) (*model.Place, error) {
	return scanPlace(db.QueryRow(ctx, placesSelectByID, id))
}

func (r *pgZoneRepository) GetPlaceByIDForUpdate(ctx context.Context, db database.DB, id int64) (*model.Place, error) {
	return scanPlace(db.QueryRow(ctx, placesSelectByID+" FOR UPDATE", id))
}

func scanPlace(row pgx.Row) (*model.Place, error) {
	p := &model.Place{}
	err := row.Scan(
		&p.PlaceID, &p.ZoneID, &p.PlaceNumber, &p.Status, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return p, nil
}

func (r *pgZoneRepository) ListPlaces(ctx context.Context, db database.DB, filter PlaceFilter) ([]*model.Place, error) {
	rows, err := db.Query(ctx, placesList, filter.ZoneID, filter.Status, filter.Limit, filter.Offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	places := make([]*model.Place, 0)
	for rows.Next() {
		p, err := scanPlace(rows)
		if err != nil {
			return nil, err
		}
		places = append(places, p)
	}
	return places, rows.Err()
}

// Call after locking the place in the same transaction. The existing session
// and reservation INSERT triggers acquire the same FOR UPDATE row lock.
func (r *pgZoneRepository) GetPlaceUsage(ctx context.Context, db database.DB, id int64) (PlaceUsage, error) {
	var usage PlaceUsage
	err := db.QueryRow(ctx, placesUsage, id).Scan(&usage.HasHistory, &usage.HasActiveSession, &usage.HasUpcomingReservations)
	return usage, err
}

func (r *pgZoneRepository) UpdatePlace(ctx context.Context, db database.DB, p *model.Place) error {
	return db.QueryRow(ctx, placesUpdate, p.PlaceID, p.ZoneID, p.PlaceNumber, p.Status).Scan(
		&p.ZoneID, &p.PlaceNumber, &p.Status, &p.CreatedAt, &p.UpdatedAt,
	)
}

func (r *pgZoneRepository) DeletePlace(ctx context.Context, db database.DB, id int64) error {
	result, err := db.Exec(ctx, placesDelete, id)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return nil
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
	return scanDevice(db.QueryRow(ctx, devicesSelectByPlace, placeID))
}

func (r *pgZoneRepository) GetDeviceByID(ctx context.Context, db database.DB, id int64) (*model.Device, error) {
	return scanDevice(db.QueryRow(ctx, devicesSelectByID, id))
}

func (r *pgZoneRepository) GetDeviceByIDForUpdate(ctx context.Context, db database.DB, id int64) (*model.Device, error) {
	return scanDevice(db.QueryRow(ctx, devicesSelectByID+" FOR UPDATE", id))
}

func scanDevice(row pgx.Row) (*model.Device, error) {
	d := &model.Device{}
	err := row.Scan(
		&d.DeviceID, &d.PlaceID, &d.InventoryCode, &d.CPU, &d.GPU, &d.RamGB,
		&d.StorageGB, &d.OperatingSystem, &d.Status, &d.CreatedAt, &d.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return d, nil
}

func (r *pgZoneRepository) ListDevices(ctx context.Context, db database.DB, filter DeviceFilter) ([]*model.Device, error) {
	rows, err := db.Query(ctx, devicesList, filter.PlaceID, filter.Status, filter.Limit, filter.Offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	devices := make([]*model.Device, 0)
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		devices = append(devices, d)
	}
	return devices, rows.Err()
}

func (r *pgZoneRepository) UpdateDevice(ctx context.Context, db database.DB, d *model.Device) error {
	updated, err := scanDevice(db.QueryRow(ctx, devicesUpdate, d.DeviceID, d.PlaceID,
		d.InventoryCode, d.CPU, d.GPU, d.RamGB, d.StorageGB, d.OperatingSystem, d.Status))
	if err != nil {
		return err
	}
	*d = *updated
	return nil
}

func (r *pgZoneRepository) DeleteDevice(ctx context.Context, db database.DB, id int64) error {
	result, err := db.Exec(ctx, devicesDelete, id)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return nil
}

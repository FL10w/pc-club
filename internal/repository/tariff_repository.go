package repository

import (
	"context"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/money"
)

// TariffRepository abstracts tariffs/discounts access.
type TariffRepository interface {
	CreateTariff(ctx context.Context, db database.DB, t *model.Tariff) (int64, error)
	GetTariffByID(ctx context.Context, db database.DB, id int64) (*model.Tariff, error)
	GetActiveTariffsByZone(ctx context.Context, db database.DB, zoneID int64) ([]*model.Tariff, error)
	CreateDiscount(ctx context.Context, db database.DB, d *model.Discount) (int64, error)
	GetDiscountByCode(ctx context.Context, db database.DB, code string) (*model.Discount, error)
}

const (
	tariffsInsert = `
		INSERT INTO tariffs (zone_id, name, duration_minutes, price, is_active)
		VALUES ($1, $2, $3, $4, $5) RETURNING tariff_id, zone_id, name, duration_minutes, price, is_active, created_at, updated_at`
	tariffsSelectByID = `SELECT tariff_id, zone_id, name, duration_minutes, price, is_active, created_at, updated_at
		FROM tariffs WHERE tariff_id = $1`
	tariffsByZoneActive = `SELECT tariff_id, zone_id, name, duration_minutes, price, is_active, created_at, updated_at
		FROM tariffs WHERE zone_id = $1 AND is_active = true`

	discountsInsert = `
		INSERT INTO discounts (zone_id, name, code, discount_type, value, max_discount_amount, min_duration_minutes, valid_from, valid_to, is_active)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING discount_id, zone_id, name, code, discount_type, value, max_discount_amount, min_duration_minutes, valid_from, valid_to, is_active, created_at, updated_at`
	discountsByCode = `SELECT discount_id, zone_id, name, code, discount_type, value, max_discount_amount, min_duration_minutes, valid_from, valid_to, is_active, created_at, updated_at
		FROM discounts WHERE UPPER(code) = UPPER($1)`
)

type pgTariffRepository struct{}

func NewTariffRepository() TariffRepository {
	return &pgTariffRepository{}
}

func (r *pgTariffRepository) CreateTariff(ctx context.Context, db database.DB, t *model.Tariff) (int64, error) {
	var id int64
	err := db.QueryRow(ctx, tariffsInsert, t.ZoneID, t.Name, t.DurationMinutes, money.Format(t.Price), t.IsActive).Scan(
		&id, &t.ZoneID, &t.Name, &t.DurationMinutes, &t.Price, &t.IsActive, &t.CreatedAt, &t.UpdatedAt,
	)
	return id, err
}

func (r *pgTariffRepository) GetTariffByID(ctx context.Context, db database.DB, id int64) (*model.Tariff, error) {
	t := &model.Tariff{}
	err := db.QueryRow(ctx, tariffsSelectByID, id).Scan(
		&t.TariffID, &t.ZoneID, &t.Name, &t.DurationMinutes, &t.Price, &t.IsActive, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return t, nil
}

func (r *pgTariffRepository) GetActiveTariffsByZone(ctx context.Context, db database.DB, zoneID int64) ([]*model.Tariff, error) {
	rows, err := db.Query(ctx, tariffsByZoneActive, zoneID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ts []*model.Tariff
	for rows.Next() {
		t := &model.Tariff{}
		if err := rows.Scan(&t.TariffID, &t.ZoneID, &t.Name, &t.DurationMinutes, &t.Price, &t.IsActive, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return nil, err
		}
		ts = append(ts, t)
	}
	return ts, rows.Err()
}

func (r *pgTariffRepository) CreateDiscount(ctx context.Context, db database.DB, d *model.Discount) (int64, error) {
	var id int64
	err := db.QueryRow(ctx, discountsInsert,
		d.ZoneID, d.Name, d.Code, d.DiscountType, money.Format(d.Value), money.FormatOrNull(d.MaxDiscountAmount), d.MinDurationMinutes,
		d.ValidFrom, d.ValidTo, d.IsActive).Scan(
		&id, &d.ZoneID, &d.Name, &d.Code, &d.DiscountType, &d.Value, &d.MaxDiscountAmount,
		&d.MinDurationMinutes, &d.ValidFrom, &d.ValidTo, &d.IsActive, &d.CreatedAt, &d.UpdatedAt,
	)
	return id, err
}

func (r *pgTariffRepository) GetDiscountByCode(ctx context.Context, db database.DB, code string) (*model.Discount, error) {
	d := &model.Discount{}
	err := db.QueryRow(ctx, discountsByCode, code).Scan(
		&d.DiscountID, &d.ZoneID, &d.Name, &d.Code, &d.DiscountType, &d.Value, &d.MaxDiscountAmount,
		&d.MinDurationMinutes, &d.ValidFrom, &d.ValidTo, &d.IsActive, &d.CreatedAt, &d.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return d, nil
}

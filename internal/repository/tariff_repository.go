package repository

import (
	"context"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/money"

	"github.com/jackc/pgx/v5"
)

// TariffRepository abstracts tariffs/discounts access.
type TariffRepository interface {
	CreateTariff(ctx context.Context, db database.DB, t *model.Tariff) (int64, error)
	GetTariffByID(ctx context.Context, db database.DB, id int64) (*model.Tariff, error)
	GetActiveTariffsByZone(ctx context.Context, db database.DB, zoneID int64) ([]*model.Tariff, error)
	CreateDiscount(ctx context.Context, db database.DB, d *model.Discount) (int64, error)
	GetDiscountByCode(ctx context.Context, db database.DB, code string) (*model.Discount, error)
	GetTariffByIDForUpdate(ctx context.Context, db database.DB, id int64) (*model.Tariff, error)
	ListTariffs(ctx context.Context, db database.DB, filter TariffFilter) ([]*model.Tariff, error)
	TariffHasSessions(ctx context.Context, db database.DB, id int64) (bool, error)
	UpdateTariff(ctx context.Context, db database.DB, t *model.Tariff) error
	DeleteTariff(ctx context.Context, db database.DB, id int64) error
	GetDiscountByID(ctx context.Context, db database.DB, id int64) (*model.Discount, error)
	GetDiscountByIDForUpdate(ctx context.Context, db database.DB, id int64) (*model.Discount, error)
	ListDiscounts(ctx context.Context, db database.DB, filter DiscountFilter) ([]*model.Discount, error)
	UpdateDiscount(ctx context.Context, db database.DB, d *model.Discount) error
	DeleteDiscount(ctx context.Context, db database.DB, id int64) error
}

type TariffFilter struct {
	Limit, Offset int
	ZoneID        *int64
	IsActive      *bool
}

type DiscountFilter struct {
	Limit, Offset int
	ZoneID        *int64
	IsActive      *bool
	DiscountType  *string
}

const (
	tariffsInsert = `
		INSERT INTO tariffs (zone_id, name, duration_minutes, price, is_active)
		VALUES ($1, $2, $3, $4, $5) RETURNING tariff_id, zone_id, name, duration_minutes, price, is_active, created_at, updated_at`
	tariffsSelectByID = `SELECT tariff_id, zone_id, name, duration_minutes, price, is_active, created_at, updated_at
		FROM tariffs WHERE tariff_id = $1`
	tariffsByZoneActive = `SELECT tariff_id, zone_id, name, duration_minutes, price, is_active, created_at, updated_at
		FROM tariffs WHERE zone_id = $1 AND is_active = true`
	tariffsList = `SELECT tariff_id, zone_id, name, duration_minutes, price, is_active, created_at, updated_at
		FROM tariffs WHERE ($1::bigint IS NULL OR zone_id = $1)
		AND ($2::boolean IS NULL OR is_active = $2) ORDER BY tariff_id LIMIT $3 OFFSET $4`
	tariffsUpdate = `UPDATE tariffs SET zone_id=$2, name=$3, duration_minutes=$4, price=$5, is_active=$6
		WHERE tariff_id=$1 RETURNING tariff_id, zone_id, name, duration_minutes, price, is_active, created_at, updated_at`

	discountsInsert = `
		INSERT INTO discounts (zone_id, name, code, discount_type, value, max_discount_amount, min_duration_minutes, valid_from, valid_to, is_active)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING discount_id, zone_id, name, code, discount_type, value, max_discount_amount, min_duration_minutes, valid_from, valid_to, is_active, created_at, updated_at`
	discountsByCode = `SELECT discount_id, zone_id, name, code, discount_type, value, max_discount_amount, min_duration_minutes, valid_from, valid_to, is_active, created_at, updated_at
		FROM discounts WHERE UPPER(code) = UPPER($1)`
	discountsByID = `SELECT discount_id, zone_id, name, code, discount_type, value, max_discount_amount, min_duration_minutes, valid_from, valid_to, is_active, created_at, updated_at
		FROM discounts WHERE discount_id=$1`
	discountsList = `SELECT discount_id, zone_id, name, code, discount_type, value, max_discount_amount, min_duration_minutes, valid_from, valid_to, is_active, created_at, updated_at
		FROM discounts WHERE ($1::bigint IS NULL OR zone_id=$1 OR zone_id IS NULL)
		AND ($2::boolean IS NULL OR is_active=$2) AND ($3::text IS NULL OR discount_type=$3)
		ORDER BY discount_id LIMIT $4 OFFSET $5`
	discountsUpdate = `UPDATE discounts SET zone_id=$2, name=$3, code=$4, discount_type=$5,
		value=$6, max_discount_amount=$7, min_duration_minutes=$8, valid_from=$9, valid_to=$10, is_active=$11
		WHERE discount_id=$1 RETURNING discount_id, zone_id, name, code, discount_type, value, max_discount_amount, min_duration_minutes, valid_from, valid_to, is_active, created_at, updated_at`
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
	// StartSession passes its transaction here. Hold this snapshot stable until
	// its SQL validation, payment and commit complete. A pool read releases it
	// at the end of its implicit transaction.
	return scanTariff(db.QueryRow(ctx, tariffsSelectByID+" FOR SHARE", id))
}

func scanTariff(row pgx.Row) (*model.Tariff, error) {
	t := &model.Tariff{}
	err := row.Scan(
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
	return scanDiscount(db.QueryRow(ctx, discountsByCode+" FOR SHARE", code))
}

func scanDiscount(row pgx.Row) (*model.Discount, error) {
	d := &model.Discount{}
	err := row.Scan(
		&d.DiscountID, &d.ZoneID, &d.Name, &d.Code, &d.DiscountType, &d.Value, &d.MaxDiscountAmount,
		&d.MinDurationMinutes, &d.ValidFrom, &d.ValidTo, &d.IsActive, &d.CreatedAt, &d.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return d, nil
}

func (r *pgTariffRepository) GetTariffByIDForUpdate(ctx context.Context, db database.DB, id int64) (*model.Tariff, error) {
	return scanTariff(db.QueryRow(ctx, tariffsSelectByID+" FOR UPDATE", id))
}

func (r *pgTariffRepository) ListTariffs(ctx context.Context, db database.DB, filter TariffFilter) ([]*model.Tariff, error) {
	rows, err := db.Query(ctx, tariffsList, filter.ZoneID, filter.IsActive, filter.Limit, filter.Offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tariffs := make([]*model.Tariff, 0)
	for rows.Next() {
		tariff, err := scanTariff(rows)
		if err != nil {
			return nil, err
		}
		tariffs = append(tariffs, tariff)
	}
	return tariffs, rows.Err()
}

func (r *pgTariffRepository) TariffHasSessions(ctx context.Context, db database.DB, id int64) (bool, error) {
	var used bool
	err := db.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM sessions WHERE tariff_id=$1)", id).Scan(&used)
	return used, err
}

func (r *pgTariffRepository) UpdateTariff(ctx context.Context, db database.DB, t *model.Tariff) error {
	updated, err := scanTariff(db.QueryRow(ctx, tariffsUpdate, t.TariffID, t.ZoneID, t.Name, t.DurationMinutes, money.Format(t.Price), t.IsActive))
	if err != nil {
		return err
	}
	*t = *updated
	return nil
}

func (r *pgTariffRepository) DeleteTariff(ctx context.Context, db database.DB, id int64) error {
	result, err := db.Exec(ctx, "DELETE FROM tariffs WHERE tariff_id=$1", id)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return nil
}

func (r *pgTariffRepository) GetDiscountByID(ctx context.Context, db database.DB, id int64) (*model.Discount, error) {
	return scanDiscount(db.QueryRow(ctx, discountsByID, id))
}

func (r *pgTariffRepository) GetDiscountByIDForUpdate(ctx context.Context, db database.DB, id int64) (*model.Discount, error) {
	return scanDiscount(db.QueryRow(ctx, discountsByID+" FOR UPDATE", id))
}

func (r *pgTariffRepository) ListDiscounts(ctx context.Context, db database.DB, filter DiscountFilter) ([]*model.Discount, error) {
	rows, err := db.Query(ctx, discountsList, filter.ZoneID, filter.IsActive, filter.DiscountType, filter.Limit, filter.Offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	discounts := make([]*model.Discount, 0)
	for rows.Next() {
		discount, err := scanDiscount(rows)
		if err != nil {
			return nil, err
		}
		discounts = append(discounts, discount)
	}
	return discounts, rows.Err()
}

func (r *pgTariffRepository) UpdateDiscount(ctx context.Context, db database.DB, d *model.Discount) error {
	updated, err := scanDiscount(db.QueryRow(ctx, discountsUpdate, d.DiscountID, d.ZoneID, d.Name, d.Code,
		d.DiscountType, money.Format(d.Value), money.FormatOrNull(d.MaxDiscountAmount), d.MinDurationMinutes, d.ValidFrom, d.ValidTo, d.IsActive))
	if err != nil {
		return err
	}
	*d = *updated
	return nil
}

func (r *pgTariffRepository) DeleteDiscount(ctx context.Context, db database.DB, id int64) error {
	result, err := db.Exec(ctx, "DELETE FROM discounts WHERE discount_id=$1", id)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return nil
}

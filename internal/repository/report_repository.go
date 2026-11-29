package repository

import (
	"context"

	"github.com/jackc/pgx/v5"

	"myproject/internal/database"
	"myproject/internal/model"
)

type ReportRepository interface {
	ZoneUtilization(context.Context, database.DB, model.ReportFilter) ([]model.ZoneUtilizationRow, error)
	ReservationTrends(context.Context, database.DB, model.ReportFilter) ([]model.ReservationTrendRow, error)
	TariffUsage(context.Context, database.DB, model.ReportFilter) ([]model.TariffUsageRow, error)
}

type pgReportRepository struct{}

func NewReportRepository() ReportRepository { return &pgReportRepository{} }

const zoneUtilizationSQL = `SELECT * FROM public.report_zone_utilization($1,$2)
ORDER BY rank,zone_id LIMIT $3 OFFSET $4`

const reservationTrendsSQL = `SELECT to_char(r.day::timestamp,'YYYY-MM-DD') AS day,
       zone_id,zone_name,total,pending,confirmed,completed,cancelled,no_show,
       previous_day_total,day_change,rolling_7_day_average,average_lead_minutes
FROM public.report_reservation_trends($1,$2) r
ORDER BY r.day DESC,zone_id LIMIT $3 OFFSET $4`

const tariffUsageSQL = `SELECT * FROM public.report_tariff_usage($1,$2)
ORDER BY rank,tariff_id LIMIT $3 OFFSET $4`

func (r *pgReportRepository) ZoneUtilization(ctx context.Context, db database.DB, f model.ReportFilter) ([]model.ZoneUtilizationRow, error) {
	return collectReport(ctx, db, zoneUtilizationSQL, f, func(rows pgx.CollectableRow) (model.ZoneUtilizationRow, error) {
		var row model.ZoneUtilizationRow
		err := rows.Scan(&row.Rank, &row.ZoneID, &row.ZoneName, &row.PlaceCount, &row.SessionCount, &row.OccupiedMinutes, &row.CapacityMinutes, &row.UtilizationPercent)
		return row, err
	})
}

func (r *pgReportRepository) ReservationTrends(ctx context.Context, db database.DB, f model.ReportFilter) ([]model.ReservationTrendRow, error) {
	return collectReport(ctx, db, reservationTrendsSQL, f, func(rows pgx.CollectableRow) (model.ReservationTrendRow, error) {
		var row model.ReservationTrendRow
		err := rows.Scan(&row.Day, &row.ZoneID, &row.ZoneName, &row.Total, &row.Pending, &row.Confirmed, &row.Completed, &row.Cancelled, &row.NoShow, &row.PreviousDayTotal, &row.DayChange, &row.Rolling7DayAverage, &row.AverageLeadMinutes)
		return row, err
	})
}

func (r *pgReportRepository) TariffUsage(ctx context.Context, db database.DB, f model.ReportFilter) ([]model.TariffUsageRow, error) {
	return collectReport(ctx, db, tariffUsageSQL, f, func(rows pgx.CollectableRow) (model.TariffUsageRow, error) {
		var row model.TariffUsageRow
		err := rows.Scan(&row.Rank, &row.TariffID, &row.ZoneID, &row.ZoneName, &row.TariffName, &row.SessionCount, &row.UniqueUsers, &row.CompletedSessions, &row.ActiveSessions, &row.CancelledSessions, &row.BookedMinutes, &row.AverageBookedMinutes, &row.SharePercent)
		return row, err
	})
}

func collectReport[T any](ctx context.Context, db database.DB, query string, f model.ReportFilter, scan pgx.RowToFunc[T]) ([]T, error) {
	rows, err := db.Query(ctx, query, f.From, f.To, f.Limit, f.Offset)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scan)
}

package repository

import (
	"context"
	"time"

	"myproject/internal/database"
	"myproject/internal/model"
)

type ReportFilter struct {
	From, To      time.Time
	Limit, Offset int
}

type ReportRepository interface {
	ZoneUtilization(context.Context, database.DB, ReportFilter) ([]model.ZoneUtilizationRow, error)
	ReservationTrends(context.Context, database.DB, ReportFilter) ([]model.ReservationTrendRow, error)
	TariffUsage(context.Context, database.DB, ReportFilter) ([]model.TariffUsageRow, error)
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

func (r *pgReportRepository) ZoneUtilization(ctx context.Context, db database.DB, f ReportFilter) ([]model.ZoneUtilizationRow, error) {
	rows, err := db.Query(ctx, zoneUtilizationSQL, f.From, f.To, f.Limit, f.Offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]model.ZoneUtilizationRow, 0)
	for rows.Next() {
		var row model.ZoneUtilizationRow
		if err := rows.Scan(&row.Rank, &row.ZoneID, &row.ZoneName, &row.PlaceCount, &row.SessionCount, &row.OccupiedMinutes, &row.CapacityMinutes, &row.UtilizationPercent); err != nil {
			return nil, err
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

func (r *pgReportRepository) ReservationTrends(ctx context.Context, db database.DB, f ReportFilter) ([]model.ReservationTrendRow, error) {
	rows, err := db.Query(ctx, reservationTrendsSQL, f.From, f.To, f.Limit, f.Offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]model.ReservationTrendRow, 0)
	for rows.Next() {
		var row model.ReservationTrendRow
		if err := rows.Scan(&row.Day, &row.ZoneID, &row.ZoneName, &row.Total, &row.Pending, &row.Confirmed, &row.Completed, &row.Cancelled, &row.NoShow, &row.PreviousDayTotal, &row.DayChange, &row.Rolling7DayAverage, &row.AverageLeadMinutes); err != nil {
			return nil, err
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

func (r *pgReportRepository) TariffUsage(ctx context.Context, db database.DB, f ReportFilter) ([]model.TariffUsageRow, error) {
	rows, err := db.Query(ctx, tariffUsageSQL, f.From, f.To, f.Limit, f.Offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]model.TariffUsageRow, 0)
	for rows.Next() {
		var row model.TariffUsageRow
		if err := rows.Scan(&row.Rank, &row.TariffID, &row.ZoneID, &row.ZoneName, &row.TariffName, &row.SessionCount, &row.UniqueUsers, &row.CompletedSessions, &row.ActiveSessions, &row.CancelledSessions, &row.BookedMinutes, &row.AverageBookedMinutes, &row.SharePercent); err != nil {
			return nil, err
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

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

// Union ranges before aggregation: overlapping historical rows cannot produce
// utilization above 100%. Current registered places define installed capacity;
// historical hardware availability is not reconstructed from current statuses.
const zoneUtilizationSQL = `WITH clipped AS (
    SELECT s.place_id, GREATEST(s.started_at,$1::timestamptz) AS starts_at,
           LEAST(COALESCE(s.ended_at,statement_timestamp()),$2::timestamptz) AS ends_at
    FROM sessions s
    WHERE s.started_at < $2 AND COALESCE(s.ended_at,statement_timestamp()) > $1
), ranges AS (
    SELECT place_id,COUNT(*)::bigint AS session_count,
           range_agg(tstzrange(starts_at,ends_at,'[)')) AS occupied
    FROM clipped WHERE ends_at > starts_at GROUP BY place_id
), place_usage AS (
    SELECT r.place_id,r.session_count,
           SUM(EXTRACT(EPOCH FROM (upper(part)-lower(part)))) AS occupied_seconds
    FROM ranges r CROSS JOIN LATERAL unnest(r.occupied) part
    GROUP BY r.place_id,r.session_count
), zone_totals AS (
    SELECT z.zone_id,z.name AS zone_name,COUNT(p.place_id)::bigint AS place_count,
           COALESCE(SUM(u.session_count),0)::bigint AS session_count,
           COALESCE(SUM(u.occupied_seconds),0) AS occupied_seconds,
           COUNT(p.place_id)*EXTRACT(EPOCH FROM ($2::timestamptz-$1::timestamptz)) AS capacity_seconds
    FROM zones z LEFT JOIN places p ON p.zone_id=z.zone_id
    LEFT JOIN place_usage u ON u.place_id=p.place_id GROUP BY z.zone_id,z.name
)
SELECT DENSE_RANK() OVER (ORDER BY COALESCE(occupied_seconds/NULLIF(capacity_seconds,0),0) DESC)::bigint,
       zone_id,zone_name,place_count,session_count,
       ROUND(occupied_seconds/60,2)::float8,ROUND(capacity_seconds/60,2)::float8,
       ROUND(100*occupied_seconds/NULLIF(capacity_seconds,0),2)::float8
FROM zone_totals ORDER BY 1,zone_id LIMIT $3 OFFSET $4`

// Cohorts are grouped by reservation creation day, in the club's Moscow
// calendar. Status counts describe their current outcomes, not transition dates.
// Zero days make LAG and a seven-day moving average meaningful.
const reservationTrendsSQL = `WITH days AS (
    SELECT d::date AS day FROM generate_series(
        (($1::timestamptz AT TIME ZONE 'Europe/Moscow')::date)::timestamp,
        ((($2::timestamptz-interval '1 microsecond') AT TIME ZONE 'Europe/Moscow')::date)::timestamp,
        interval '1 day') d
), cohorts AS (
    SELECT (r.created_at AT TIME ZONE 'Europe/Moscow')::date AS day,p.zone_id,
           COUNT(*)::bigint AS total,
           COUNT(*) FILTER (WHERE r.status='pending')::bigint AS pending,
           COUNT(*) FILTER (WHERE r.status='confirmed')::bigint AS confirmed,
           COUNT(*) FILTER (WHERE r.status='completed')::bigint AS completed,
           COUNT(*) FILTER (WHERE r.status='cancelled')::bigint AS cancelled,
           COUNT(*) FILTER (WHERE r.status='no_show')::bigint AS no_show,
           AVG(EXTRACT(EPOCH FROM (r.starts_at-r.created_at))/60) AS average_lead_minutes
    FROM reservations r JOIN places p ON p.place_id=r.place_id
    WHERE r.created_at >= $1 AND r.created_at < $2
    GROUP BY 1,p.zone_id
), complete_days AS (
    SELECT d.day,z.zone_id,z.name AS zone_name,
           COALESCE(c.total,0) AS total,COALESCE(c.pending,0) AS pending,
           COALESCE(c.confirmed,0) AS confirmed,COALESCE(c.completed,0) AS completed,
           COALESCE(c.cancelled,0) AS cancelled,COALESCE(c.no_show,0) AS no_show,
           c.average_lead_minutes
    FROM days d CROSS JOIN zones z LEFT JOIN cohorts c ON c.day=d.day AND c.zone_id=z.zone_id
), trends AS (
    SELECT *,LAG(total) OVER (PARTITION BY zone_id ORDER BY day) AS previous_day_total,
           AVG(total) OVER (PARTITION BY zone_id ORDER BY day ROWS BETWEEN 6 PRECEDING AND CURRENT ROW) AS rolling_average
    FROM complete_days
)
SELECT to_char(day::timestamp,'YYYY-MM-DD'),zone_id,zone_name,total,pending,confirmed,completed,cancelled,no_show,
       previous_day_total,(total-previous_day_total)::bigint,
       ROUND(rolling_average,2)::float8,ROUND(average_lead_minutes,2)::float8
FROM trends ORDER BY day DESC,zone_id LIMIT $3 OFFSET $4`

const tariffUsageSQL = `WITH usage AS (
    SELECT tariff_id,COUNT(*)::bigint AS session_count,COUNT(DISTINCT user_id)::bigint AS unique_users,
           COUNT(*) FILTER (WHERE status='completed')::bigint AS completed,
           COUNT(*) FILTER (WHERE status='active')::bigint AS active,
           COUNT(*) FILTER (WHERE status='cancelled')::bigint AS cancelled,
           SUM(duration_minutes)::bigint AS booked_minutes,AVG(duration_minutes) AS average_booked_minutes
    FROM sessions WHERE started_at >= $1 AND started_at < $2 GROUP BY tariff_id
), totals AS (
    SELECT t.tariff_id,t.zone_id,z.name AS zone_name,t.name AS tariff_name,
           COALESCE(u.session_count,0) AS session_count,COALESCE(u.unique_users,0) AS unique_users,
           COALESCE(u.completed,0) AS completed,COALESCE(u.active,0) AS active,
           COALESCE(u.cancelled,0) AS cancelled,COALESCE(u.booked_minutes,0) AS booked_minutes,
           u.average_booked_minutes
    FROM tariffs t JOIN zones z ON z.zone_id=t.zone_id LEFT JOIN usage u ON u.tariff_id=t.tariff_id
)
SELECT DENSE_RANK() OVER (ORDER BY session_count DESC)::bigint,
       tariff_id,zone_id,zone_name,tariff_name,session_count,unique_users,completed,active,cancelled,
       booked_minutes,ROUND(average_booked_minutes,2)::float8,
       ROUND(100.0*session_count/NULLIF(SUM(session_count) OVER (),0),2)::float8
FROM totals ORDER BY 1,tariff_id LIMIT $3 OFFSET $4`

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

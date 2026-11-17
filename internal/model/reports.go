package model

// Report rows are aggregate read models, not editable database entities.
type ZoneUtilizationRow struct {
	Rank               int64    `json:"rank"`
	ZoneID             int64    `json:"zone_id"`
	ZoneName           string   `json:"zone_name"`
	PlaceCount         int64    `json:"place_count"`
	SessionCount       int64    `json:"session_count"`
	OccupiedMinutes    float64  `json:"occupied_minutes"`
	CapacityMinutes    float64  `json:"capacity_minutes"`
	UtilizationPercent *float64 `json:"utilization_percent"`
}

type ReservationTrendRow struct {
	Day                string   `json:"day"`
	ZoneID             int64    `json:"zone_id"`
	ZoneName           string   `json:"zone_name"`
	Total              int64    `json:"total"`
	Pending            int64    `json:"pending"`
	Confirmed          int64    `json:"confirmed"`
	Completed          int64    `json:"completed"`
	Cancelled          int64    `json:"cancelled"`
	NoShow             int64    `json:"no_show"`
	PreviousDayTotal   *int64   `json:"previous_day_total"`
	DayChange          *int64   `json:"day_change"`
	Rolling7DayAverage float64  `json:"rolling_7_day_average"`
	AverageLeadMinutes *float64 `json:"average_lead_minutes"`
}

type TariffUsageRow struct {
	Rank                 int64    `json:"rank"`
	TariffID             int64    `json:"tariff_id"`
	ZoneID               int64    `json:"zone_id"`
	ZoneName             string   `json:"zone_name"`
	TariffName           string   `json:"tariff_name"`
	SessionCount         int64    `json:"session_count"`
	UniqueUsers          int64    `json:"unique_users"`
	CompletedSessions    int64    `json:"completed_sessions"`
	ActiveSessions       int64    `json:"active_sessions"`
	CancelledSessions    int64    `json:"cancelled_sessions"`
	BookedMinutes        int64    `json:"booked_minutes"`
	AverageBookedMinutes *float64 `json:"average_booked_minutes"`
	SharePercent         *float64 `json:"share_percent"`
}

package api

import (
	"net/http"
	"time"

	"myproject/internal/api/httpx"
)

func (s server) reportRoutes(mux *http.ServeMux) {
	reports := map[string]string{
		"zone-utilization": "report_zone_utilization($1,$2) t ORDER BY rank,zone_id",
		"tariff-usage":     "report_tariff_usage($1,$2) t ORDER BY rank,tariff_id",
	}
	for route, source := range reports {
		mux.HandleFunc("GET /api/reports/"+route, func(w http.ResponseWriter, r *http.Request) {
			q, limit, offset, err := httpx.ListParams(r)
			if err == nil {
				err = uniqueParams(q, "from", "to", "limit", "offset")
			}
			from, to, periodErr := interval(q.Get("from"), q.Get("to"), 366*24*time.Hour)
			if err != nil || periodErr != nil {
				httpx.Error(w, http.StatusBadRequest, "provide RFC3339 from and to (at most 366 days) and valid pagination")
				return
			}
			s.many(w, r, "SELECT to_jsonb(t) FROM "+source+" LIMIT $3 OFFSET $4", from, to, limit, offset)
		})
	}
	mux.HandleFunc("GET /api/reports/daily-revenue", func(w http.ResponseWriter, r *http.Request) {
		q, limit, offset, err := httpx.ListParams(r)
		if err == nil {
			err = uniqueParams(q, "from", "to", "source", "limit", "offset")
		}
		if err != nil {
			httpx.Error(w, http.StatusBadRequest, err.Error())
			return
		}
		var bounds [2]*time.Time
		for i, key := range [...]string{"from", "to"} {
			if value := q.Get(key); value != "" {
				day, err := time.Parse(time.DateOnly, value)
				if err != nil || day.Year() == 0 {
					httpx.Error(w, http.StatusBadRequest, "provide "+key+" as YYYY-MM-DD")
					return
				}
				bounds[i] = &day
			}
		}
		from, to := bounds[0], bounds[1]
		if from != nil && to != nil && from.After(*to) {
			httpx.Error(w, http.StatusBadRequest, "from must not be after to")
			return
		}
		source := q.Get("source")
		if source != "" && source != "session" && source != "order" {
			httpx.Error(w, http.StatusBadRequest, "source must be session or order")
			return
		}
		s.many(w, r, `SELECT to_jsonb(t) FROM mv_daily_revenue t
			WHERE ($1::date IS NULL OR day >= $1) AND ($2::date IS NULL OR day <= $2)
			  AND ($3::text = '' OR source = $3)
			ORDER BY day DESC,source LIMIT $4 OFFSET $5`, from, to, source, limit, offset)
	})
}

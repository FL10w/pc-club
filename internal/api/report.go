package api

import (
	"net/http"
	"time"

	"myproject/internal/api/httpx"
)

func (s server) reportRoutes(mux *http.ServeMux) {
	reports := map[string]string{
		"zone-utilization":   "report_zone_utilization($1,$2) t ORDER BY rank,zone_id",
		"reservation-trends": "report_reservation_trends($1,$2) t ORDER BY day,zone_id",
		"tariff-usage":       "report_tariff_usage($1,$2) t ORDER BY rank,tariff_id",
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
			err = uniqueParams(q, "limit", "offset")
		}
		if err != nil {
			httpx.Error(w, http.StatusBadRequest, err.Error())
			return
		}
		s.many(w, r, "SELECT to_jsonb(t) FROM mv_daily_revenue t ORDER BY day DESC,source LIMIT $1 OFFSET $2", limit, offset)
	})
}

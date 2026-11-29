package api

import (
	"net/http"

	"myproject/internal/api/booking"
	"myproject/internal/api/club"
	"myproject/internal/api/httpx"
	"myproject/internal/api/pricing"
	"myproject/internal/api/sales"
	"myproject/internal/di"
)

func New(c *di.Container) *http.ServeMux {
	mux := http.NewServeMux()
	registerAPI(mux, c)
	registerDocsRoutes(mux)
	mux.HandleFunc("/health", healthHandler)
	return mux
}

func registerAPI(mux httpx.Routes, c *di.Container) {
	club.Register(mux, c)
	booking.Register(mux, c)
	pricing.Register(mux, c)
	sales.Register(mux, c)
	registerReportRoutes(mux, c)
}

func healthHandler(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("ok"))
}

package pricing

import (
	"myproject/internal/api/httpx"
	"myproject/internal/di"
)

func Register(mux httpx.Routes, container *di.Container) {
	tariff := tariffHandlers{container: container}
	mux.HandleFunc("POST /api/tariffs", tariff.create)
	mux.HandleFunc("GET /api/tariffs", tariff.list)
	mux.HandleFunc("GET /api/tariffs/{id}", tariff.get)
	mux.HandleFunc("PATCH /api/tariffs/{id}", tariff.update)
	mux.HandleFunc("DELETE /api/tariffs/{id}", tariff.delete)
	mux.HandleFunc("/api/tariffs", httpx.MethodNotAllowed("GET, HEAD, POST"))
	mux.HandleFunc("/api/tariffs/{id}", httpx.MethodNotAllowed("DELETE, GET, HEAD, PATCH"))

	discount := discountHandlers{container: container}
	mux.HandleFunc("POST /api/discounts", discount.create)
	mux.HandleFunc("GET /api/discounts", discount.list)
	mux.HandleFunc("GET /api/discounts/{id}", discount.get)
	mux.HandleFunc("PATCH /api/discounts/{id}", discount.update)
	mux.HandleFunc("DELETE /api/discounts/{id}", discount.delete)
	mux.HandleFunc("/api/discounts", httpx.MethodNotAllowed("GET, HEAD, POST"))
	mux.HandleFunc("/api/discounts/{id}", httpx.MethodNotAllowed("DELETE, GET, HEAD, PATCH"))
}

package booking

import (
	"myproject/internal/api/httpx"
	"myproject/internal/di"
)

func Register(mux httpx.Routes, container *di.Container) {
	session := sessionHandlers{container: container}
	mux.HandleFunc("POST /api/sessions", session.start)
	mux.HandleFunc("GET /api/sessions", session.list)
	mux.HandleFunc("GET /api/sessions/{id}", session.get)
	mux.HandleFunc("POST /api/sessions/{id}/complete", session.complete)
	mux.HandleFunc("/api/sessions", httpx.MethodNotAllowed("GET, HEAD, POST"))
	mux.HandleFunc("/api/sessions/{id}", httpx.MethodNotAllowed("GET, HEAD"))
	mux.HandleFunc("/api/sessions/{id}/complete", httpx.MethodNotAllowed("POST"))

	reservation := reservationHandlers{container: container}
	mux.HandleFunc("POST /api/reservations", reservation.create)
	mux.HandleFunc("GET /api/reservations", reservation.list)
	mux.HandleFunc("GET /api/reservations/{id}", reservation.get)
	mux.HandleFunc("PATCH /api/reservations/{id}", reservation.update)
	mux.HandleFunc("POST /api/reservations/{id}/confirm", reservation.confirm)
	mux.HandleFunc("POST /api/reservations/{id}/cancel", reservation.cancel)
	mux.HandleFunc("/api/reservations", httpx.MethodNotAllowed("GET, HEAD, POST"))
	mux.HandleFunc("/api/reservations/{id}", httpx.MethodNotAllowed("GET, HEAD, PATCH"))
	mux.HandleFunc("/api/reservations/{id}/confirm", httpx.MethodNotAllowed("POST"))
	mux.HandleFunc("/api/reservations/{id}/cancel", httpx.MethodNotAllowed("POST"))
}

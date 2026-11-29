package club

import (
	"net/http"

	"myproject/internal/api/httpx"
	"myproject/internal/di"
)

func Register(mux httpx.Routes, container *di.Container) {
	zone := zoneHandlers{container: container}
	mux.HandleFunc("POST /api/zones", zone.create)
	mux.HandleFunc("GET /api/zones", zone.list)
	mux.HandleFunc("GET /api/zones/{id}", zone.get)
	mux.HandleFunc("PATCH /api/zones/{id}", zone.update)
	mux.HandleFunc("DELETE /api/zones/{id}", zone.delete)
	mux.HandleFunc("/api/zones", httpx.MethodNotAllowed("GET, HEAD, POST"))
	mux.HandleFunc("/api/zones/{id}", httpx.MethodNotAllowed("DELETE, GET, HEAD, PATCH"))

	device := deviceHandlers{container: container}
	mux.HandleFunc("POST /api/devices", device.create)
	mux.HandleFunc("GET /api/devices", device.list)
	mux.HandleFunc("GET /api/devices/{id}", device.get)
	mux.HandleFunc("PATCH /api/devices/{id}", device.update)
	mux.HandleFunc("DELETE /api/devices/{id}", device.delete)
	mux.HandleFunc("/api/devices", httpx.MethodNotAllowed("GET, HEAD, POST"))
	mux.HandleFunc("/api/devices/{id}", httpx.MethodNotAllowed("DELETE, GET, HEAD, PATCH"))

	availability := availabilityHandlers{container: container}
	mux.HandleFunc("GET /api/places/available", availability.find)

	place := placeHandlers{container: container}
	mux.HandleFunc("POST /api/places", place.create)
	mux.HandleFunc("GET /api/places", place.list)
	mux.HandleFunc("GET /api/places/{id}", place.get)
	mux.HandleFunc("PATCH /api/places/{id}", place.update)
	mux.HandleFunc("DELETE /api/places/{id}", place.delete)
	mux.HandleFunc("/api/places", httpx.MethodNotAllowed("GET, HEAD, POST"))
	mux.HandleFunc("/api/places/{id}", func(w http.ResponseWriter, r *http.Request) {
		allow := "DELETE, GET, HEAD, PATCH"
		if r.PathValue("id") == "available" {
			allow = "GET, HEAD"
		}
		httpx.MethodNotAllowed(allow)(w, r)
	})
}

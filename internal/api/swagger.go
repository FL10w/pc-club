package api

import (
	"bytes"
	"embed"
	"net/http"
	"time"
)

//go:embed swagger/openapi.json swagger/index.html swagger/swagger-initializer.js swagger/swagger-ui/*
var docsFiles embed.FS

// registerDocsRoutes serves an offline-capable Swagger UI and its same-origin
// OpenAPI document from the executable, independently of the working directory.
func registerDocsRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /swagger", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/swagger/", http.StatusMovedPermanently)
	})
	mux.HandleFunc("GET /swagger/{$}", func(w http.ResponseWriter, r *http.Request) {
		serveDocsFile(w, r, "index.html", "text/html; charset=utf-8")
	})
	for route, contentType := range map[string]string{
		"openapi.json":                                "application/json; charset=utf-8",
		"swagger-initializer.js":                      "text/javascript; charset=utf-8",
		"swagger-ui/swagger-ui-bundle.js":             "text/javascript; charset=utf-8",
		"swagger-ui/swagger-ui.css":                   "text/css; charset=utf-8",
		"swagger-ui/LICENSE":                          "text/plain; charset=utf-8",
		"swagger-ui/swagger-ui-bundle.js.LICENSE.txt": "text/plain; charset=utf-8",
	} {
		mux.HandleFunc("GET /swagger/"+route, func(w http.ResponseWriter, r *http.Request) {
			serveDocsFile(w, r, route, contentType)
		})
	}
}

func serveDocsFile(w http.ResponseWriter, r *http.Request, name, contentType string) {
	data, err := docsFiles.ReadFile("swagger/" + name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'")
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
}

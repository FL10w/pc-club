package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"
)

// This optional browser check uses an installed Chrome/Edge executable and an
// isolated temporary browser profile. Ordinary go test needs no browser.
func TestSwaggerBrowserSmoke(t *testing.T) {
	browser := os.Getenv("B12_BROWSER_EXECUTABLE")
	if browser == "" {
		t.Skip("set B12_BROWSER_EXECUTABLE to an installed Chrome/Edge executable for the headless Swagger UI check")
	}
	mux := http.NewServeMux()
	registerDocsRoutes(mux)
	server := httptest.NewServer(mux)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	// Deep-link one operation to expose its Try it out button as well as the
	// complete list of documented operations. No API requests are submitted.
	cmd := exec.CommandContext(ctx, browser,
		"--headless", "--disable-gpu", "--no-first-run", "--no-default-browser-check",
		"--disable-extensions", "--disable-background-networking",
		"--user-data-dir="+t.TempDir(), "--dump-dom", "--virtual-time-budget=15000",
		server.URL+"/swagger/#/Sessions/startSession")
	dom, err := cmd.Output()
	if ctx.Err() != nil {
		t.Fatalf("headless browser timed out: %v", ctx.Err())
	}
	if err != nil {
		t.Fatalf("headless browser failed: %v", err)
	}
	operations := regexp.MustCompile(`class="opblock opblock-(get|post|patch|delete)`).FindAll(dom, -1)
	expectedOperations := 0
	for _, item := range docsTestDocument(t)["paths"].(map[string]any) {
		for method := range item.(map[string]any) {
			switch method {
			case "get", "post", "patch", "delete":
				expectedOperations++
			}
		}
	}
	if len(operations) != expectedOperations || !strings.Contains(string(dom), "Try it out") ||
		!strings.Contains(string(dom), "/api/zones") || !strings.Contains(string(dom), "/api/places") ||
		!strings.Contains(string(dom), "/api/devices") || !strings.Contains(string(dom), "/api/tariffs") ||
		!strings.Contains(string(dom), "/api/discounts") || !strings.Contains(string(dom), "/api/places/available") ||
		!strings.Contains(string(dom), "/api/reservations") || !strings.Contains(string(dom), "/api/sessions/{id}/complete") {
		t.Fatalf("Swagger UI did not render all operations/Try it out: operations=%d, DOM bytes=%d", len(operations), len(dom))
	}
	if strings.Contains(string(dom), "Failed to load API definition") || strings.Contains(string(dom), "Unable to render this definition") {
		t.Fatal("Swagger UI reported a specification/rendering error")
	}
}

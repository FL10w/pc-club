package api_test

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"myproject/internal/api"
)

type routeSet map[string]bool

func (routes routeSet) HandleFunc(pattern string, _ func(http.ResponseWriter, *http.Request)) {
	if _, _, ok := strings.Cut(pattern, " "); ok { // Ignore methodless 405 fallbacks.
		routes[pattern] = true
	}
}

func documentedRoutes(t *testing.T) routeSet {
	t.Helper()
	w := request(api.New(nil), "GET", "/swagger/openapi.json", "")
	var doc struct {
		Paths map[string]map[string]json.RawMessage
	}
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil || w.Code != 200 || len(doc.Paths) == 0 {
		t.Fatalf("GET openapi.json: status=%d paths=%d err=%v", w.Code, len(doc.Paths), err)
	}
	routes := routeSet{}
	for path, item := range doc.Paths {
		for method := range item {
			switch method { // Path items can also contain shared parameters and metadata.
			case "get", "put", "post", "delete", "options", "head", "patch", "trace":
				routes[strings.ToUpper(method)+" "+path] = true
			}
		}
	}
	return routes
}

func TestOpenAPIMatchesRegisteredRoutes(t *testing.T) {
	registered := routeSet{}
	api.RegisterAPI(registered, nil)
	documented := documentedRoutes(t)
	for route := range registered {
		if !documented[route] {
			t.Errorf("undocumented route: %s", route)
		}
	}
	for route := range documented {
		if !registered[route] {
			t.Errorf("unregistered operation: %s", route)
		}
	}
}

func TestSwaggerOfflineAssets(t *testing.T) {
	t.Chdir(t.TempDir())
	mux := api.New(nil)
	externalURL := regexp.MustCompile(`(?i)["'](?:https?:)?//`)
	for _, tc := range []struct{ file, mime string }{
		{"", "text/html"}, {"swagger-initializer.js", "text/javascript"},
		{"swagger-ui/swagger-ui.css", "text/css"}, {"swagger-ui/swagger-ui-bundle.js", "text/javascript"},
		{"openapi.json", "application/json"}, {"swagger-ui/LICENSE", "text/plain"},
		{"swagger-ui/swagger-ui-bundle.js.LICENSE.txt", "text/plain"},
	} {
		w := request(mux, "GET", "/swagger/"+tc.file, "")
		if w.Code != 200 || w.Body.Len() == 0 || !strings.HasPrefix(w.Header().Get("Content-Type"), tc.mime) {
			t.Fatalf("asset %q: status=%d content-type=%s bytes=%d", tc.file, w.Code, w.Header().Get("Content-Type"), w.Body.Len())
		}
		if !strings.Contains(w.Header().Get("Content-Security-Policy"), "connect-src 'self'") || w.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("asset %q lacks expected resource policy", tc.file)
		}
		if (tc.file == "" || tc.file == "swagger-initializer.js") && externalURL.Match(w.Body.Bytes()) {
			t.Errorf("external URL in %q", tc.file)
		}
		if tc.file == "swagger-initializer.js" {
			for _, setting := range []string{`url: "./openapi.json"`, "validatorUrl: null", "persistAuthorization: false"} {
				if !strings.Contains(w.Body.String(), setting) {
					t.Errorf("missing Swagger setting %q", setting)
				}
			}
		}
	}
	if w := request(mux, "GET", "/swagger", ""); w.Code != 301 || w.Header().Get("Location") != "/swagger/" {
		t.Errorf("swagger redirect: %d %v", w.Code, w.Header())
	}
}

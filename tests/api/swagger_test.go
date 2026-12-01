package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"myproject/internal/api"
)

func TestOpenAPIPathsResolve(t *testing.T) {
	mux := api.New(nil).(*http.ServeMux)
	w := request(mux, "GET", "/swagger/openapi.json", "")
	var doc struct {
		Paths map[string]map[string]json.RawMessage
	}
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil || w.Code != 200 || len(doc.Paths) == 0 {
		t.Fatalf("GET openapi.json: status=%d paths=%d err=%v", w.Code, len(doc.Paths), err)
	}
	for path, item := range doc.Paths {
		for method := range item {
			switch method { // Path items can also contain shared parameters and metadata.
			case "get", "put", "post", "delete", "options", "head", "patch", "trace":
				verb := strings.ToUpper(method)
				r := httptest.NewRequest(verb, strings.ReplaceAll(path, "{id}", "1"), nil)
				if _, pattern := mux.Handler(r); pattern != verb+" "+path {
					t.Errorf("documented operation %s %s resolves to %q", verb, path, pattern)
				}
			}
		}
	}
}

package api_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"myproject/internal/api"
	"myproject/internal/di"
	"myproject/internal/service"
)

func TestCollectionListsRejectInvalidFiltersBeforeStorage(t *testing.T) {
	mux := api.New(&di.Container{
		Users:    service.NewUserService(nil, 4),
		Zones:    service.NewZoneService(nil),
		Products: service.NewProductService(nil),
	})
	for _, tc := range []struct {
		path    string
		queries []string
	}{
		{"/api/users", []string{
			"status=", "status=ACTIVE", "status=suspended", "status=active&status=blocked", "status=%ZZ",
			"search=", "search=+%20", "search=%00", "search=%FF", "search=" + strings.Repeat("x", 51),
			"search=a&search=b", "search=%ZZ",
		}},
		{"/api/zones", []string{"is_active=", "is_active=True", "is_active=1", "is_active=true&is_active=false", "is_active=%ZZ"}},
		{"/api/products", []string{
			"category=", "category=+%20", "category=%00", "category=%FF", "category=" + strings.Repeat("x", 61),
			"category=a&category=b", "category=%ZZ", "is_active=", "is_active=no", "is_active=false&is_active=false", "is_active=%ZZ",
		}},
	} {
		for _, query := range tc.queries {
			path := tc.path + "?" + query
			t.Run(path, func(t *testing.T) {
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
				if w.Code != http.StatusBadRequest {
					t.Fatalf("expected 400: got %d %s", w.Code, w.Body.String())
				}
			})
		}
	}
}

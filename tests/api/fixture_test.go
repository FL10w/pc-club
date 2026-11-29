//go:build integration

package api_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"

	"strings"
	"testing"

	"myproject/internal/api"
	"myproject/internal/config"
	"myproject/internal/di"
	"myproject/tests/testdb"
)

func setupAPI(t *testing.T) (*di.Container, *httptest.Server) {
	t.Helper()
	ctx, dsn := testdb.New(t)
	c, err := di.NewContainer(ctx, &config.Config{PostgresURL: dsn, BcryptCost: 4})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Pool.Close)
	return c, newHTTPTestServer(t, c)
}

func newHTTPTestServer(t *testing.T, c *di.Container) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(api.New(c))
	t.Cleanup(server.Close)
	return server
}

func requestJSON(t *testing.T, server *httptest.Server, method, path, body string, headers map[string]string, want int, result any) {
	t.Helper()
	request, err := http.NewRequest(method, server.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != want {
		t.Fatalf("%s %s: got %d, want %d: %s", method, path, response.StatusCode, want, payload)
	}
	if result != nil {
		if err := json.Unmarshal(payload, result); err != nil {
			t.Fatalf("decode %s: %v: %s", path, err, payload)
		}
	}
}

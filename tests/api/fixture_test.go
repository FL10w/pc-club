//go:build integration

package api_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"myproject/internal/api"
	"myproject/internal/config"
	"myproject/internal/di"
	"myproject/internal/testdb"
)

// This fixture installs the same scripts as install.sql in a generated DB.
// It never installs tables into the database named by TEST_POSTGRES_URL.
func setupAPI(t *testing.T) (*di.Container, *httptest.Server) {
	t.Helper()
	dsn := os.Getenv("TEST_POSTGRES_URL")
	if dsn == "" {
		t.Skip("set TEST_POSTGRES_URL to a test PostgreSQL role with CREATEDB")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close(context.Background()) })
	var entropy [12]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		t.Fatal(err)
	}
	name := "pcclub_b12_http_" + hex.EncodeToString(entropy[:])
	quoted := pgx.Identifier{name}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+quoted); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if !strings.HasPrefix(name, "pcclub_b12_http_") || len(name) != len("pcclub_b12_http_")+24 {
			t.Error("refusing to drop unowned database")
			return
		}
		cleanupCtx, done := context.WithTimeout(context.Background(), 15*time.Second)
		defer done()
		if _, err := admin.Exec(cleanupCtx, "DROP DATABASE "+quoted+" WITH (FORCE)"); err != nil {
			t.Errorf("drop isolated HTTP database: %v", err)
		}
	})
	pgConfig, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	pgConfig.Database = name
	conn, err := pgx.ConnectConfig(ctx, pgConfig)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	testdb.Install(t, ctx, conn)
	// ConnConfig.ConnString retains the original DSN even after Database changes.
	// Explicitly point DI at the generated database as well as the setup connection.
	isolatedDSN := dsn + " dbname=" + name
	if parsed, err := url.Parse(dsn); err == nil && (parsed.Scheme == "postgres" || parsed.Scheme == "postgresql") {
		parsed.Path, parsed.RawPath = "/"+name, ""
		query := parsed.Query()
		query.Del("dbname")
		parsed.RawQuery = query.Encode()
		isolatedDSN = parsed.String()
	}
	c, err := di.NewContainer(ctx, &config.Config{PostgresURL: isolatedDSN, BcryptCost: 4})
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

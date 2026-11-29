package config_test

import (
	"net/url"
	"os"
	"testing"

	"myproject/internal/config"
)

func TestPostgresURLUsesSeparatedCredentialsWithoutChangingPassword(t *testing.T) {
	t.Setenv("POSTGRES_URL", "")
	t.Setenv("PGHOST", "db")
	t.Setenv("PGPORT", "5432")
	t.Setenv("PGDATABASE", "pcclub")
	t.Setenv("PGUSER", "pcclub_app")
	password := "a@:/'?&#%$ punctuation"
	t.Setenv("PGPASSWORD", password)
	parsed, err := url.Parse(config.MustLoad().PostgresURL)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := parsed.User.Password()
	if !ok || got != password || parsed.Host != "db:5432" || parsed.Path != "/pcclub" {
		t.Fatal("database credentials were changed while constructing URI")
	}
	t.Setenv("POSTGRES_URL", "postgres://explicit@localhost/another?sslmode=require")
	if config.MustLoad().PostgresURL != os.Getenv("POSTGRES_URL") {
		t.Fatal("explicit POSTGRES_URL must take precedence")
	}
}

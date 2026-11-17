package config

import (
	"net/url"
	"os"
	"strings"
	"testing"
)

func TestPostgresURLUsesSeparatedCredentialsWithoutChangingPassword(t *testing.T) {
	t.Setenv("POSTGRES_URL", "")
	t.Setenv("PGHOST", "db")
	t.Setenv("PGPORT", "5432")
	t.Setenv("PGDATABASE", "pcclub")
	t.Setenv("PGUSER", "pcclub_app")
	password := "a@:/'?&#%$ punctuation"
	t.Setenv("PGPASSWORD", password)
	parsed, err := url.Parse(postgresURL())
	if err != nil {
		t.Fatal(err)
	}
	got, ok := parsed.User.Password()
	if !ok || got != password || parsed.Host != "db:5432" || parsed.Path != "/pcclub" {
		t.Fatal("database credentials were changed while constructing URI")
	}
	t.Setenv("POSTGRES_URL", "postgres://explicit@localhost/another?sslmode=require")
	if postgresURL() != os.Getenv("POSTGRES_URL") {
		t.Fatal("explicit POSTGRES_URL must take precedence")
	}
}

func TestAuditReadTokenDefaultsToDisabledAndAcceptsConfiguredToken(t *testing.T) {
	t.Setenv("BCRYPT_COST", "10")
	for _, token := range []string{"", strings.Repeat("a", 32)} {
		t.Setenv("AUDIT_READ_TOKEN", token)
		if got := MustLoad().AuditReadToken; got != token {
			t.Fatal("configured audit token changed")
		}
	}
}

func TestAuditReadTokenRejectsWeakOrUnusableConfiguration(t *testing.T) {
	t.Setenv("BCRYPT_COST", "10")
	for _, token := range []string{"short", strings.Repeat(" ", 32), strings.Repeat("a", 32) + "\n", strings.Repeat("я", 32)} {
		t.Run("invalid configuration", func(t *testing.T) {
			t.Setenv("AUDIT_READ_TOKEN", token)
			defer func() {
				if recover() == nil {
					t.Fatal("invalid audit token was accepted")
				}
			}()
			MustLoad()
		})
	}
}

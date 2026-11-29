//go:build integration

package testdb

import (
	"context"
	"crypto/rand"
	"encoding/hex"

	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// New installs the schema in a fresh database and drops it after the test closes its pools.
func New(t *testing.T) (context.Context, string) {
	t.Helper()
	dsn := os.Getenv("TEST_POSTGRES_URL")
	if dsn == "" {
		t.Skip("set TEST_POSTGRES_URL to a test PostgreSQL role with CREATEDB")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	t.Cleanup(cancel)
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = admin.Close(ctx)
	})

	var entropy [12]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		t.Fatal(err)
	}
	name := "pcclub_test_" + hex.EncodeToString(entropy[:])
	quoted := pgx.Identifier{name}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+quoted); err != nil {
		t.Fatal(err)
	}
	// Only the newly created name, never a name from the DSN, can reach DROP.
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if _, err := admin.Exec(ctx, "DROP DATABASE "+quoted+" WITH (FORCE)"); err != nil {
			t.Errorf("drop isolated test database: %v", err)
		}
	})

	isolatedDSN := withDatabase(dsn, name)
	conn, err := pgx.Connect(ctx, isolatedDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var connected string
	if err := conn.QueryRow(ctx, "SELECT current_database()").Scan(&connected); err != nil {
		t.Fatal(err)
	}
	if connected != name {
		t.Fatal("refusing to install schema outside the new test database")
	}
	install(t, ctx, conn)
	return ctx, isolatedDSN
}

func withDatabase(dsn, name string) string {
	if !strings.HasPrefix(dsn, "postgres://") && !strings.HasPrefix(dsn, "postgresql://") {
		return dsn + " dbname=" + name
	}
	// pgx uses the last dbname parameter. Append it without re-encoding the URI.
	_, rest, _ := strings.Cut(dsn, "://")
	if i := strings.IndexAny(rest, "@/"); i >= 0 && rest[i] == '@' {
		rest = rest[i+1:]
	}
	separator := "?"
	if strings.Contains(rest, "?") {
		separator = "&"
		if strings.HasSuffix(rest, "?") || strings.HasSuffix(rest, "&") {
			separator = ""
		}
	}
	return dsn + separator + "dbname=" + name
}

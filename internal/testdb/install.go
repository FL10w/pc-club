//go:build integration

package testdb

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// Install applies the schema to an empty test database. Both internal/service
// and tests/api run with their working directory two levels below the module root.
func Install(t *testing.T, ctx context.Context, conn *pgx.Conn) {
	t.Helper()
	manifest := filepath.Join("..", "..", "SQL_Scripts", "install.sql")
	data, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "--") || line == `\set ON_ERROR_STOP on` {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 || fields[0] != `\ir` {
			t.Fatalf("%s:%d: unsupported install directive: %s", manifest, i+1, line)
		}
		path := filepath.Join(filepath.Dir(manifest), fields[1])
		script, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Exec(ctx, string(script), pgx.QueryExecModeSimpleProtocol); err != nil {
			t.Fatalf("install %s: %v", path, err)
		}
	}
}

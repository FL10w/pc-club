package repository_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"myproject/internal/database"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5"
)

type auditReadinessUnitDB struct {
	database.DB
	ready   bool
	err     error
	queries int
}

func (db *auditReadinessUnitDB) QueryRow(_ context.Context, _ string, _ ...any) pgx.Row {
	db.queries++
	return auditReadinessUnitRow{ready: db.ready, err: db.err}
}

type auditReadinessUnitRow struct {
	ready bool
	err   error
}

func (row auditReadinessUnitRow) Scan(dest ...any) error {
	if row.err != nil {
		return row.err
	}
	*dest[0].(*bool) = row.ready
	return nil
}

func TestVerifyRowAuditReadiness(t *testing.T) {
	for _, ready := range []bool{true, false} {
		db := &auditReadinessUnitDB{ready: ready}
		err := repository.NewAuditRepository().VerifyRowAudit(t.Context(), db)
		if ready && err != nil {
			t.Fatal(err)
		}
		if !ready && (err == nil || !strings.Contains(err.Error(), "SQL_Scripts/upgrade.sql")) {
			t.Fatalf("missing audit must explain repair: %v", err)
		}
		if db.queries != 1 {
			t.Fatalf("readiness must perform one metadata read, got %d", db.queries)
		}
	}
}

func TestVerifyRowAuditPreservesDatabaseErrors(t *testing.T) {
	failure := errors.New("metadata connection unavailable")
	db := &auditReadinessUnitDB{err: failure}
	if err := repository.NewAuditRepository().VerifyRowAudit(t.Context(), db); !errors.Is(err, failure) {
		t.Fatalf("database error lost: %v", err)
	}
}

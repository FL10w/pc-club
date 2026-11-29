//go:build integration

package api_test

import (
	"strings"
	"testing"

	"myproject/internal/di"
)

func TestReservationAuditHTTPStartupRejectsMissingMandatoryWriter(t *testing.T) {
	c, _ := setupAPI(t)
	if _, err := c.DB.Exec(t.Context(), "ALTER TABLE reservations DISABLE TRIGGER trg_audit_reservations"); err != nil {
		t.Fatal(err)
	}
	broken, err := di.NewContainer(t.Context(), c.Config)
	if broken != nil {
		broken.Pool.Close()
		t.Fatal("startup accepted disabled reservation audit")
	}
	if err == nil || !strings.Contains(err.Error(), "row audit is not ready") || !strings.Contains(err.Error(), "SQL_Scripts/upgrade.sql") {
		t.Fatalf("unexpected startup error: %v", err)
	}
	if _, err := c.DB.Exec(t.Context(), "ALTER TABLE reservations ENABLE TRIGGER trg_audit_reservations"); err != nil {
		t.Fatal(err)
	}
	repaired, err := di.NewContainer(t.Context(), c.Config)
	if err != nil {
		t.Fatal(err)
	}
	repaired.Pool.Close()
}

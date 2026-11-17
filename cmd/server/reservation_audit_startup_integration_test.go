//go:build integration

package main

import (
	"strings"
	"testing"

	"myproject/internal/di"
)

func TestReservationAuditHTTPStartupRejectsMissingMandatoryWriter(t *testing.T) {
	c, _ := financialHTTPFixture(t)
	if _, err := c.DB.Exec(t.Context(), "ALTER TABLE reservations DISABLE TRIGGER trg_audit_reservations"); err != nil {
		t.Fatal(err)
	}
	broken, err := di.NewContainer(t.Context(), c.Config)
	if broken != nil {
		broken.Pool.Close()
		t.Fatal("startup accepted disabled reservation audit")
	}
	if err == nil || !strings.Contains(err.Error(), "reservation audit is not ready") {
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

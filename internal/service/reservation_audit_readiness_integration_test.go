//go:build integration

package service

import (
	"testing"

	"myproject/internal/repository"
)

func TestReservationAuditPGReadinessRejectsBrokenTriggerAndRepairs(t *testing.T) {
	f, _ := newReservationPGFixture(t)
	audit := repository.NewAuditRepository()
	if err := audit.VerifyReservationAudit(f.ctx, f.db); err != nil {
		t.Fatal(err)
	}
	for _, change := range []string{
		"ALTER TABLE reservations DISABLE TRIGGER trg_audit_reservations",
		"CREATE OR REPLACE TRIGGER trg_audit_reservations AFTER INSERT ON reservations FOR EACH ROW EXECUTE FUNCTION write_audit_log('reservation_id')",
		"CREATE OR REPLACE TRIGGER trg_audit_reservations AFTER INSERT OR UPDATE OR DELETE ON reservations FOR EACH ROW WHEN (false) EXECUTE FUNCTION write_audit_log('reservation_id')",
		"CREATE OR REPLACE TRIGGER trg_audit_reservations AFTER INSERT OR UPDATE OR DELETE ON reservations FOR EACH ROW EXECUTE FUNCTION write_audit_log('place_id')",
	} {
		f.exec(change)
		if err := audit.VerifyReservationAudit(f.ctx, f.db); err == nil {
			t.Fatalf("readiness accepted broken reservation audit: %s", change)
		}
		f.exec("CREATE OR REPLACE TRIGGER trg_audit_reservations AFTER INSERT OR UPDATE OR DELETE ON reservations FOR EACH ROW EXECUTE FUNCTION write_audit_log('reservation_id'); ALTER TABLE reservations ENABLE TRIGGER trg_audit_reservations")
		if err := audit.VerifyReservationAudit(f.ctx, f.db); err != nil {
			t.Fatal(err)
		}
	}
}

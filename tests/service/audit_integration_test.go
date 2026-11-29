//go:build integration

package service_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"myproject/internal/repository"
	"myproject/internal/service"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

func financialAuditCount(t *testing.T, f *sessionPGFixture, entity string, id int64) int {
	t.Helper()
	var count int
	if err := f.pool.QueryRow(f.ctx, `SELECT COUNT(*) FROM audit_log WHERE entity_name=$1 AND entity_id=$2`, entity, id).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestAuditPGPendingStatusAndDeleteHaveBeforeAfterData(t *testing.T) {
	f := newSessionPGFixture(t, "100", "0")
	id := f.insertID(`INSERT INTO payments(user_id,amount,purpose,method,status) VALUES ($1,1,'topup','cash','pending') RETURNING payment_id`, f.userID)
	f.exec(`UPDATE payments SET status='failed' WHERE payment_id=$1`, id)
	var oldStatus, newStatus string
	var unknownActor bool
	if err := f.pool.QueryRow(f.ctx, `SELECT old_data->>'status',new_data->>'status',actor_user_id IS NULL
		FROM audit_log WHERE entity_name='payments' AND entity_id=$1 AND operation='UPDATE'`, id).Scan(&oldStatus, &newStatus, &unknownActor); err != nil {
		t.Fatal(err)
	}
	if oldStatus != "pending" || newStatus != "failed" || !unknownActor {
		t.Fatal("pending transition snapshots or unknown actor incorrect")
	}
	pending := f.insertID(`INSERT INTO payments(user_id,amount,purpose,method,status) VALUES ($1,1,'topup','cash','pending') RETURNING payment_id`, f.userID)
	f.exec(`DELETE FROM payments WHERE payment_id=$1`, pending)
	var newNull bool
	if err := f.pool.QueryRow(f.ctx, `SELECT old_data->>'status',new_data IS NULL FROM audit_log
		WHERE entity_name='payments' AND entity_id=$1 AND operation='DELETE'`, pending).Scan(&oldStatus, &newNull); err != nil {
		t.Fatal(err)
	}
	if oldStatus != "pending" || !newNull || financialAuditCount(t, f, "payments", pending) != 2 {
		t.Fatal("pending deletion audit incorrect")
	}
}

func TestRowAuditPGUserSnapshotsRedactCredentialsAndSkipNoops(t *testing.T) {
	f := newSessionPGFixture(t, "75", "0")
	users := service.NewUserService(repository.NewUserRepository(), 4)
	user, err := users.CreateUser(f.ctx, f.db, "before", "before@example.test", "initial-private-password")
	if err != nil {
		t.Fatal(err)
	}
	name, password := "after", "rotated-private-password"
	updated, err := users.UpdateUser(f.ctx, f.db, user.UserID, service.UpdateUserInput{Username: &name})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := users.UpdateUser(f.ctx, f.db, user.UserID, service.UpdateUserInput{Username: &name}); err != nil {
		t.Fatal(err)
	}
	rotated, err := users.UpdateUser(f.ctx, f.db, user.UserID, service.UpdateUserInput{Password: &password})
	if err != nil {
		t.Fatal(err)
	}
	if bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte("initial-private-password")) != nil || bcrypt.CompareHashAndPassword([]byte(rotated.PasswordHash), []byte(password)) != nil {
		t.Fatal("user creation or password change did not store a bcrypt hash")
	}
	if err := users.DeleteUser(f.ctx, f.db, user.UserID); err != nil {
		t.Fatal(err)
	}
	rows, err := f.pool.Query(f.ctx, `SELECT operation, old_data->>'username', new_data->>'username',
		actor_user_id IS NULL AND changed_at IS NOT NULL
		AND NOT (COALESCE(old_data,'{}') ? 'password_hash' OR COALESCE(new_data,'{}') ? 'password_hash')
		AND strpos(COALESCE(old_data::text,'') || COALESCE(new_data::text,''), $2) = 0
		AND strpos(COALESCE(old_data::text,'') || COALESCE(new_data::text,''), $3) = 0
		FROM audit_log WHERE entity_name='users' AND entity_id=$1 ORDER BY audit_id`, user.UserID, updated.PasswordHash, rotated.PasswordHash)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	want := []struct{ op, old, new string }{
		{"INSERT", "", "before"}, {"UPDATE", "before", "after"},
		{"UPDATE", "after", "after"}, {"DELETE", "after", ""},
	}
	for _, event := range want {
		var op string
		var old, new *string
		var safe bool
		if !rows.Next() {
			t.Fatalf("missing user audit %s: %v", event.op, rows.Err())
		}
		if err := rows.Scan(&op, &old, &new, &safe); err != nil {
			t.Fatal(err)
		}
		matches := func(got *string, want string) bool {
			return (got == nil && want == "") || (got != nil && *got == want)
		}
		if op != event.op || !matches(old, event.old) || !matches(new, event.new) || !safe {
			t.Fatalf("incorrect or unredacted user audit for %s", event.op)
		}
	}
	if rows.Next() || rows.Err() != nil {
		t.Fatalf("unexpected extra user audit or query failure: %v", rows.Err())
	}
}

func TestRowAuditPGAppCannotSupplyActorOrExecuteWriters(t *testing.T) {
	f := newSessionPGFixture(t, "75", "0")
	var superuser bool
	if err := f.pool.QueryRow(f.ctx, `SELECT rolsuper FROM pg_catalog.pg_roles WHERE rolname=session_user`).Scan(&superuser); err != nil {
		t.Fatal(err)
	}
	if !superuser {
		t.Skip("role regression requires superuser to simulate the application login")
	}
	tx, err := f.pool.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(f.ctx)
	// Provision only the rights necessary for the test; role creation and grants
	// are rolled back and do not depend on the production grant script.
	if _, err := tx.Exec(f.ctx, `DO $$ BEGIN
		IF NOT EXISTS (SELECT FROM pg_catalog.pg_roles WHERE rolname='pcclub_app') THEN CREATE ROLE pcclub_app; END IF;
		END $$;
		GRANT USAGE ON SCHEMA public TO pcclub_app;
		GRANT SELECT, INSERT ON users, payments TO pcclub_app;
		SET LOCAL SESSION AUTHORIZATION pcclub_app`); err != nil {
		t.Fatal(err)
	}
	var restricted bool
	if err := tx.QueryRow(f.ctx, `SELECT current_user='pcclub_app' AND session_user='pcclub_app'
		AND NOT has_table_privilege('public.audit_log','INSERT')
		AND NOT has_function_privilege('public.write_audit_log()','EXECUTE')
		AND NOT has_function_privilege('public.write_financial_audit()','EXECUTE')`).Scan(&restricted); err != nil || !restricted {
		t.Fatalf("app can write audit directly or invoke a writer: %v", err)
	}
	if _, err := tx.Exec(f.ctx, `SELECT set_config('app.user_id',$1,true)`, fmt.Sprint(f.userID)); err != nil {
		t.Fatal(err)
	}
	var userID, paymentID int64
	if err := tx.QueryRow(f.ctx, `INSERT INTO users(username,email,password_hash)
		VALUES ('audit-app','audit-app@example.test','private') RETURNING user_id`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	// A malformed setting must not poison other writes, either.
	if _, err := tx.Exec(f.ctx, `SELECT set_config('app.user_id','not-a-user-id',true)`); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(f.ctx, `INSERT INTO payments(user_id,amount,purpose,method,status)
		VALUES ($1,1,'topup','cash','pending') RETURNING payment_id`, userID).Scan(&paymentID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(f.ctx, `RESET SESSION AUTHORIZATION`); err != nil {
		t.Fatal(err)
	}
	var total, attributed int
	if err := tx.QueryRow(f.ctx, `SELECT count(*), count(actor_user_id) FROM audit_log
		WHERE (entity_name='users' AND entity_id=$1) OR (entity_name='payments' AND entity_id=$2)`, userID, paymentID).
		Scan(&total, &attributed); err != nil || total != 2 || attributed != 0 {
		t.Fatalf("expected two unattributed trigger events, got %d (%d attributed): %v", total, attributed, err)
	}
}

func TestB10SQLFinancialRegression(t *testing.T) {
	f := newSessionPGFixture(t, "100", "0")
	script, err := os.ReadFile(filepath.Join("..", "..", "tests", "sql", "b10_financial_tests.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, string(script), pgx.QueryExecModeSimpleProtocol); err != nil {
		t.Fatalf("B10 SQL regression script: %v", err)
	}
	var count int
	if err := f.pool.QueryRow(f.ctx, `SELECT COUNT(*) FROM users WHERE username IN ('b10-sql-tests','b10-poor-tests')`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("SQL test fixtures survived ROLLBACK: %d", count)
	}
}

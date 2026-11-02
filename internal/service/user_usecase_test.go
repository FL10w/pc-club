package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/bcrypt"
)

// Embedded interfaces keep these fakes limited to the operations under test.
// Calling an unexpected operation fails the test instead of touching a real DB.
type crudTestTx struct {
	pgx.Tx
	commits   int
	rollbacks int
}

func (tx *crudTestTx) Commit(context.Context) error {
	tx.commits++
	return nil
}

func (tx *crudTestTx) Rollback(context.Context) error {
	tx.rollbacks++
	return nil
}

type crudTestDB struct {
	database.DB
	tx     *crudTestTx
	begins int
}

func (db *crudTestDB) Begin(context.Context) (pgx.Tx, error) {
	db.begins++
	return db.tx, nil
}

type crudTestUserRepo struct {
	repository.UserRepository
	user      model.User
	getErr    error
	updateErr error
	deleteErr error
	reads     []database.DB
	updates   []database.DB
	deletes   []database.DB
}

func (r *crudTestUserRepo) GetByID(_ context.Context, db database.DB, _ int64) (*model.User, error) {
	r.reads = append(r.reads, db)
	if r.getErr != nil {
		return nil, r.getErr
	}
	u := r.user
	return &u, nil
}

func (r *crudTestUserRepo) GetByIDForUpdate(ctx context.Context, db database.DB, id int64) (*model.User, error) {
	return r.GetByID(ctx, db, id)
}

func (r *crudTestUserRepo) Update(_ context.Context, db database.DB, user *model.User) error {
	r.updates = append(r.updates, db)
	if r.updateErr != nil {
		return r.updateErr
	}
	r.user = *user
	return nil
}

func (r *crudTestUserRepo) Delete(_ context.Context, db database.DB, _ int64) error {
	r.deletes = append(r.deletes, db)
	return r.deleteErr
}

type crudTestAuditRepo struct {
	err  error
	dbs  []database.DB
	logs []model.AuditLog
}

func (r *crudTestAuditRepo) Log(_ context.Context, db database.DB, entry *model.AuditLog) error {
	r.dbs = append(r.dbs, db)
	r.logs = append(r.logs, *entry)
	return r.err
}

func newCRUDTestService() (UserUseCase, *crudTestUserRepo, *crudTestAuditRepo, *crudTestDB) {
	repo := &crudTestUserRepo{user: model.User{
		UserID:       5,
		Username:     "ivan",
		Email:        "ivan@example.com",
		PasswordHash: "old-private-hash",
		Balance:      125.50,
		Status:       "active",
	}}
	audit := &crudTestAuditRepo{}
	db := &crudTestDB{tx: &crudTestTx{}}
	return NewUserUseCase(repo, audit, bcrypt.MinCost), repo, audit, db
}

func crudString(value string) *string { return &value }

func auditObject(t *testing.T, data string) map[string]any {
	t.Helper()
	var result map[string]any
	if err := json.Unmarshal([]byte(data), &result); err != nil {
		t.Fatalf("invalid audit JSON %q: %v", data, err)
	}
	return result
}

func assertAuditHasNoSecrets(t *testing.T, entry model.AuditLog, secrets ...string) {
	t.Helper()
	for _, data := range []string{entry.OldData, entry.NewData} {
		if data == "" {
			continue
		}
		fields := auditObject(t, data)
		for key := range fields {
			if strings.Contains(strings.ToLower(key), "password") {
				t.Errorf("audit contains password field %q", key)
			}
		}
		for _, secret := range secrets {
			if secret != "" && strings.Contains(data, secret) {
				t.Error("audit contains a plaintext password or password hash")
			}
		}
	}
}

func TestUpdateUserCommitsProfileAndAuditTogether(t *testing.T) {
	svc, repo, audit, db := newCRUDTestService()
	oldHash := repo.user.PasswordHash
	const password = "new-private-password"
	user, err := svc.UpdateUser(context.Background(), db, 5, UpdateUserInput{
		Username: crudString("  petr  "),
		Email:    crudString("  petr@example.com  "),
		Password: crudString(password),
		Status:   crudString("blocked"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if user.Username != "petr" || user.Email != "petr@example.com" || user.Status != "blocked" {
		t.Fatalf("unexpected updated profile: %+v", user)
	}
	if user.Balance != 125.50 {
		t.Fatalf("profile update changed balance to %v", user.Balance)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(repo.user.PasswordHash), []byte(password)); err != nil {
		t.Fatalf("new password was not hashed correctly: %v", err)
	}
	if db.tx.commits != 1 {
		t.Fatalf("want one commit, got %d", db.tx.commits)
	}
	if len(repo.reads) != 1 || repo.reads[0] != db.tx || len(repo.updates) != 1 || repo.updates[0] != db.tx {
		t.Fatal("reading and updating the profile must use the same transaction")
	}
	if len(audit.logs) != 1 || len(audit.dbs) != 1 || audit.dbs[0] != db.tx {
		t.Fatal("profile audit must use the profile transaction")
	}
	entry := audit.logs[0]
	if entry.EntityName != "users" || entry.EntityID != 5 || entry.Operation != "UPDATE" {
		t.Fatalf("unexpected audit event: %+v", entry)
	}
	if auditObject(t, entry.OldData)["username"] != "ivan" || auditObject(t, entry.NewData)["username"] != "petr" {
		t.Fatal("audit must preserve the original and updated profile")
	}
	assertAuditHasNoSecrets(t, entry, password, oldHash, repo.user.PasswordHash)
}

func TestUpdateUserKeepsOmittedFields(t *testing.T) {
	svc, repo, _, db := newCRUDTestService()
	original := repo.user
	user, err := svc.UpdateUser(context.Background(), db, 5, UpdateUserInput{Username: crudString("petr")})
	if err != nil {
		t.Fatal(err)
	}
	if user.Email != original.Email || user.PasswordHash != original.PasswordHash || user.Status != original.Status || user.Balance != original.Balance {
		t.Fatalf("PATCH changed omitted profile fields: %+v", user)
	}
}

func TestDeleteUserCommitsDeletionAndAuditTogether(t *testing.T) {
	svc, repo, audit, db := newCRUDTestService()
	if err := svc.DeleteUser(context.Background(), db, 5); err != nil {
		t.Fatal(err)
	}
	if db.tx.commits != 1 {
		t.Fatalf("want one commit, got %d", db.tx.commits)
	}
	if len(repo.reads) != 1 || repo.reads[0] != db.tx || len(repo.deletes) != 1 || repo.deletes[0] != db.tx {
		t.Fatal("reading and deleting the user must use the same transaction")
	}
	if len(audit.logs) != 1 || audit.dbs[0] != db.tx {
		t.Fatal("deletion audit must use the deletion transaction")
	}
	entry := audit.logs[0]
	if entry.EntityName != "users" || entry.EntityID != 5 || entry.Operation != "DELETE" {
		t.Fatalf("unexpected audit event: %+v", entry)
	}
	if auditObject(t, entry.OldData)["username"] != "ivan" {
		t.Fatal("deletion audit must keep the deleted profile")
	}
	assertAuditHasNoSecrets(t, entry, repo.user.PasswordHash)
}

func TestUserMutationRollsBackWhenAuditFails(t *testing.T) {
	for _, operation := range []string{"update", "delete"} {
		t.Run(operation, func(t *testing.T) {
			svc, _, audit, db := newCRUDTestService()
			failure := errors.New("audit storage unavailable")
			audit.err = failure
			var err error
			if operation == "update" {
				_, err = svc.UpdateUser(context.Background(), db, 5, UpdateUserInput{Username: crudString("petr")})
			} else {
				err = svc.DeleteUser(context.Background(), db, 5)
			}
			if !errors.Is(err, failure) {
				t.Fatalf("want audit error, got %v", err)
			}
			if db.tx.commits != 0 || db.tx.rollbacks == 0 {
				t.Fatalf("failed audit must roll back without commit; commits=%d rollbacks=%d", db.tx.commits, db.tx.rollbacks)
			}
		})
	}
}

func TestUserMethodsMapMissingUser(t *testing.T) {
	for _, operation := range []string{"get", "balance", "update", "delete"} {
		t.Run(operation, func(t *testing.T) {
			svc, repo, audit, db := newCRUDTestService()
			repo.getErr = pgx.ErrNoRows
			var err error
			switch operation {
			case "get":
				_, err = svc.GetUser(context.Background(), db, 5)
			case "balance":
				_, err = svc.GetBalance(context.Background(), db, 5)
			case "update":
				_, err = svc.UpdateUser(context.Background(), db, 5, UpdateUserInput{Username: crudString("petr")})
			case "delete":
				err = svc.DeleteUser(context.Background(), db, 5)
			}
			if !errors.Is(err, ErrUserNotFound) {
				t.Fatalf("want ErrUserNotFound, got %v", err)
			}
			if len(audit.logs) != 0 || db.tx.commits != 0 {
				t.Fatal("missing user must not produce an audit event or commit")
			}
		})
	}
}

func TestUpdateUserMapsUniqueConstraintErrors(t *testing.T) {
	for _, tc := range []struct {
		constraint string
		want       error
	}{
		{"uq_users_username_ci", ErrUsernameTaken},
		{"uq_users_email_ci", ErrEmailTaken},
	} {
		t.Run(tc.constraint, func(t *testing.T) {
			svc, repo, audit, db := newCRUDTestService()
			repo.updateErr = &pgconn.PgError{Code: "23505", ConstraintName: tc.constraint}
			_, err := svc.UpdateUser(context.Background(), db, 5, UpdateUserInput{Username: crudString("petr")})
			if !errors.Is(err, tc.want) {
				t.Fatalf("want %v, got %v", tc.want, err)
			}
			if db.tx.commits != 0 || len(audit.logs) != 0 {
				t.Fatal("conflicting update must not commit or write a success audit event")
			}
		})
	}
}

func TestDeleteUserMapsRelatedRecordsToConflict(t *testing.T) {
	svc, repo, audit, db := newCRUDTestService()
	repo.deleteErr = &pgconn.PgError{Code: "23503", ConstraintName: "payments_user_id_fkey"}
	err := svc.DeleteUser(context.Background(), db, 5)
	if !errors.Is(err, ErrUserHasRelations) {
		t.Fatalf("want ErrUserHasRelations, got %v", err)
	}
	if db.tx.commits != 0 || db.tx.rollbacks == 0 || len(audit.logs) != 0 {
		t.Fatal("rejected deletion must roll back without a success audit event")
	}
}

func TestUserMethodsRejectInvalidIDs(t *testing.T) {
	for _, id := range []int64{0, -5} {
		svc, repo, _, db := newCRUDTestService()
		_, getErr := svc.GetUser(context.Background(), db, id)
		_, balanceErr := svc.GetBalance(context.Background(), db, id)
		_, updateErr := svc.UpdateUser(context.Background(), db, id, UpdateUserInput{Username: crudString("petr")})
		deleteErr := svc.DeleteUser(context.Background(), db, id)
		for _, err := range []error{getErr, balanceErr, updateErr, deleteErr} {
			if !errors.Is(err, ErrInvalidUserID) {
				t.Errorf("id %d: want ErrInvalidUserID, got %v", id, err)
			}
		}
		if len(repo.reads) != 0 || db.begins != 0 {
			t.Error("invalid ID should be rejected before using the database")
		}
	}
}

func TestUpdateUserRejectsInvalidProfileFields(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input UpdateUserInput
	}{
		{"empty patch", UpdateUserInput{}},
		{"blank username", UpdateUserInput{Username: crudString("   ")}},
		{"long username", UpdateUserInput{Username: crudString(strings.Repeat("я", 51))}},
		{"invalid email", UpdateUserInput{Email: crudString("not-an-email")}},
		{"long email", UpdateUserInput{Email: crudString(strings.Repeat("a", 250) + "@example.com")}},
		{"unsupported status", UpdateUserInput{Status: crudString("admin")}},
		{"empty password", UpdateUserInput{Password: crudString("")}},
		{"bcrypt password limit", UpdateUserInput{Password: crudString(strings.Repeat("a", 73))}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, repo, _, db := newCRUDTestService()
			_, err := svc.UpdateUser(context.Background(), db, 5, tc.input)
			if !errors.Is(err, ErrInvalidCredentials) {
				t.Fatalf("want ErrInvalidCredentials, got %v", err)
			}
			if len(repo.updates) != 0 || db.tx.commits != 0 {
				t.Fatal("invalid input must not update or commit")
			}
		})
	}
}

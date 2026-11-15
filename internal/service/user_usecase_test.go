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

// Expose only transaction boundaries: unexpected SQL or direct balance writes
// panic instead of passing a test through an overly permissive mock.
type accountUnitTx struct {
	pgx.Tx
	commits, rollbacks int
	commitErr          error
}

func (tx *accountUnitTx) Commit(context.Context) error   { tx.commits++; return tx.commitErr }
func (tx *accountUnitTx) Rollback(context.Context) error { tx.rollbacks++; return nil }

type accountUnitDB struct {
	database.DB
	tx       *accountUnitTx
	begins   int
	beginErr error
}

func (db *accountUnitDB) Begin(context.Context) (pgx.Tx, error) {
	db.begins++
	return db.tx, db.beginErr
}

type accountUserRepo struct {
	repository.UserRepository
	h *accountUnitHarness
}

func (r accountUserRepo) Create(_ context.Context, db database.DB, user *model.User) (int64, error) {
	r.h.record(db, "create")
	r.h.written = *user
	return 7, r.h.writeErr
}
func (r accountUserRepo) GetByIDForUpdate(_ context.Context, db database.DB, id int64) (*model.User, error) {
	r.h.record(db, "lock")
	if id != 7 {
		r.h.t.Fatalf("wrong user lock: %d", id)
	}
	u := r.h.existing
	return &u, r.h.getErr
}
func (r accountUserRepo) Update(_ context.Context, db database.DB, user *model.User) error {
	r.h.record(db, "update")
	r.h.written = *user
	return r.h.writeErr
}
func (r accountUserRepo) Delete(_ context.Context, db database.DB, id int64) error {
	r.h.record(db, "delete")
	if id != 7 {
		r.h.t.Fatal("deleted a different user")
	}
	return r.h.writeErr
}

type accountAuditRepo struct {
	repository.AuditRepository
	h *accountUnitHarness
}

func (r accountAuditRepo) Log(_ context.Context, db database.DB, entry *model.AuditLog) error {
	r.h.record(db, "audit")
	r.h.audits = append(r.h.audits, *entry)
	return r.h.auditErr
}

type accountUnitHarness struct {
	t                          *testing.T
	db                         *accountUnitDB
	tx                         *accountUnitTx
	svc                        UserUseCase
	existing, written          model.User
	events                     []string
	audits                     []model.AuditLog
	getErr, writeErr, auditErr error
}

func newAccountUnitHarness(t *testing.T) *accountUnitHarness {
	t.Helper()
	h := &accountUnitHarness{t: t, tx: &accountUnitTx{}, existing: model.User{UserID: 7, Username: "before", Email: "before@example.test", PasswordHash: "old-private-hash", Balance: 42.29, Status: "active"}}
	h.db = &accountUnitDB{tx: h.tx}
	h.svc = NewUserUseCase(accountUserRepo{h: h}, accountAuditRepo{h: h}, bcrypt.MinCost)
	return h
}
func (h *accountUnitHarness) record(db database.DB, event string) {
	h.t.Helper()
	if db != h.tx {
		h.t.Fatalf("%s happened outside the transaction", event)
	}
	h.events = append(h.events, event)
}
func assertAccountAuditHasNoSecrets(t *testing.T, entry model.AuditLog, secrets ...string) {
	t.Helper()
	for _, data := range []string{entry.OldData, entry.NewData} {
		if data == "" {
			continue
		}
		var snapshot map[string]json.RawMessage
		if err := json.Unmarshal([]byte(data), &snapshot); err != nil {
			t.Fatal(err)
		}
		for key := range snapshot {
			if strings.Contains(strings.ToLower(key), "password") || strings.Contains(strings.ToLower(key), "hash") {
				t.Fatalf("secret key in audit: %s", key)
			}
		}
		for _, secret := range secrets {
			if secret != "" && strings.Contains(data, secret) {
				t.Fatal("password or hash value leaked to audit")
			}
		}
	}
}

func TestUserCreateHashesPasswordAndAuditsAtomically(t *testing.T) {
	h := newAccountUnitHarness(t)
	user, err := h.svc.CreateUser(context.Background(), h.db, "  student  ", "  student@example.test  ", "user-private-password")
	if err != nil {
		t.Fatal(err)
	}
	if user.UserID != 7 || user.Username != "student" || user.Email != "student@example.test" || user.Balance != 0 || user.Status != "active" {
		t.Fatalf("wrong created user: %+v", user)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(h.written.PasswordHash), []byte("user-private-password")); err != nil {
		t.Fatal("repository did not receive a bcrypt hash")
	}
	if h.tx.commits != 1 || len(h.audits) != 1 {
		t.Fatal("creation and audit were not committed together")
	}
	audit := h.audits[0]
	if audit.EntityName != "users" || audit.EntityID != 7 || audit.Operation != "INSERT" || audit.OldData != "" || audit.ChangedAt.IsZero() {
		t.Fatalf("wrong create audit: %+v", audit)
	}
	assertAccountAuditHasNoSecrets(t, audit, "user-private-password", h.written.PasswordHash)
}

func TestUserPartialUpdatePreservesBalanceAndAuditsOldAndNew(t *testing.T) {
	h := newAccountUnitHarness(t)
	name, status, password := "  after  ", "blocked", "replacement-private-password"
	user, err := h.svc.UpdateUser(context.Background(), h.db, 7, UpdateUserInput{Username: &name, Status: &status, Password: &password})
	if err != nil {
		t.Fatal(err)
	}
	if user.Username != "after" || user.Email != h.existing.Email || user.Balance != h.existing.Balance || user.Status != "blocked" || user.PasswordHash == h.existing.PasswordHash {
		t.Fatal("partial update changed an omitted field, lost balance or did not hash password")
	}
	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password)); err != nil {
		t.Fatal(err)
	}
	if h.tx.commits != 1 || len(h.audits) != 1 {
		t.Fatal("update audit not atomic")
	}
	var before, after map[string]any
	if err := json.Unmarshal([]byte(h.audits[0].OldData), &before); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(h.audits[0].NewData), &after); err != nil {
		t.Fatal(err)
	}
	if before["username"] != "before" || after["username"] != "after" || before["balance"] != 42.29 || after["balance"] != 42.29 {
		t.Fatal("audit old/new snapshots did not capture the actual profile change")
	}
	assertAccountAuditHasNoSecrets(t, h.audits[0], password, user.PasswordHash, h.existing.PasswordHash)
}

func TestUserDeleteCapturesPreviousDataWithoutSecrets(t *testing.T) {
	h := newAccountUnitHarness(t)
	if err := h.svc.DeleteUser(context.Background(), h.db, 7); err != nil {
		t.Fatal(err)
	}
	if h.tx.commits != 1 || len(h.audits) != 1 || h.audits[0].Operation != "DELETE" || h.audits[0].OldData == "" || h.audits[0].NewData != "" {
		t.Fatal("delete audit is missing the previous state")
	}
	assertAccountAuditHasNoSecrets(t, h.audits[0], h.existing.PasswordHash)
}

func TestUserWritesDoNotCommitAfterStorageOrAuditFailures(t *testing.T) {
	for _, operation := range []string{"create", "update", "delete"} {
		for _, stage := range []string{"begin", "write", "audit", "commit"} {
			t.Run(operation+"/"+stage, func(t *testing.T) {
				h := newAccountUnitHarness(t)
				failure := errors.New("injected user failure")
				switch stage {
				case "begin":
					h.db.beginErr = failure
				case "write":
					h.writeErr = failure
				case "audit":
					h.auditErr = failure
				case "commit":
					h.tx.commitErr = failure
				}
				var err error
				switch operation {
				case "create":
					_, err = h.svc.CreateUser(context.Background(), h.db, "new", "new@example.test", "private")
				case "update":
					status := "blocked"
					_, err = h.svc.UpdateUser(context.Background(), h.db, 7, UpdateUserInput{Status: &status})
				case "delete":
					err = h.svc.DeleteUser(context.Background(), h.db, 7)
				}
				if !errors.Is(err, failure) {
					t.Fatalf("error lost: %v", err)
				}
				if stage != "commit" && h.tx.commits != 0 {
					t.Fatal("failed write attempted commit")
				}
				if stage != "begin" && h.tx.rollbacks == 0 {
					t.Fatal("failed transaction was not rolled back")
				}
				if stage == "write" && len(h.audits) != 0 {
					t.Fatal("failed write produced an audit")
				}
			})
		}
	}
}

func TestUserValidationStopsBeforeStartingTransaction(t *testing.T) {
	for _, tc := range []struct{ username, email, password string }{
		{"", "ok@example.test", "private"}, {strings.Repeat("я", 51), "ok@example.test", "private"},
		{"ok", "not-an-email", "private"}, {"ok", "ok@example.test", ""}, {"ok", "ok@example.test", strings.Repeat("я", 37)},
	} {
		h := newAccountUnitHarness(t)
		if _, err := h.svc.CreateUser(context.Background(), h.db, tc.username, tc.email, tc.password); !errors.Is(err, ErrInvalidCredentials) || h.db.begins != 0 {
			t.Fatalf("invalid user reached storage: %v", err)
		}
	}
	h := newAccountUnitHarness(t)
	if _, err := h.svc.UpdateUser(context.Background(), h.db, 7, UpdateUserInput{}); !errors.Is(err, ErrInvalidCredentials) || h.db.begins != 0 {
		t.Fatal("empty PATCH started a transaction")
	}
	if err := h.svc.DeleteUser(context.Background(), h.db, 0); !errors.Is(err, ErrInvalidUserID) || h.db.begins != 0 {
		t.Fatal("invalid delete started a transaction")
	}
}

func TestUserDatabaseErrorsKeepExpectedDomainMeaning(t *testing.T) {
	for _, tc := range []struct {
		name               string
		failure, errorWant error
		create             bool
	}{
		{"missing", pgx.ErrNoRows, ErrUserNotFound, false},
		{"username conflict", &pgconn.PgError{Code: "23505", ConstraintName: "uq_users_username_ci"}, ErrUsernameTaken, true},
		{"email conflict", &pgconn.PgError{Code: "23505", ConstraintName: "uq_users_email_ci"}, ErrEmailTaken, true},
		{"related rows", &pgconn.PgError{Code: "23503"}, ErrUserHasRelations, false},
		{"restricted rows", &pgconn.PgError{Code: "23001"}, ErrUserHasRelations, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newAccountUnitHarness(t)
			h.writeErr = tc.failure
			var err error
			if tc.create {
				_, err = h.svc.CreateUser(context.Background(), h.db, "duplicate", "duplicate@example.test", "private")
			} else {
				if errors.Is(tc.failure, pgx.ErrNoRows) {
					h.getErr, h.writeErr = tc.failure, nil
				}
				err = h.svc.DeleteUser(context.Background(), h.db, 7)
			}
			if !errors.Is(err, tc.errorWant) || h.tx.commits != 0 {
				t.Fatalf("wrong domain error: %v", err)
			}
		})
	}
}

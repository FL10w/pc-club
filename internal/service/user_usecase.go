package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/bcrypt"
)

var (
	ErrInvalidCredentials = errors.New("некорректные данные пользователя")
	ErrUserNotFound       = errors.New("пользователь не найден")
	ErrUsernameTaken      = errors.New("имя пользователя уже занято")
	ErrEmailTaken         = errors.New("email уже зарегистрирован")
)

// UserUseCase defines user business logic.
type UserUseCase interface {
	CreateUser(ctx context.Context, db database.DB, username, email, password string) (*model.User, error)
	Login(ctx context.Context, db database.DB, username, password string) (*model.User, error)
}

type userService struct {
	userRepo   repository.UserRepository
	auditRepo  repository.AuditRepository
	bcryptCost int
}

func NewUserUseCase(userRepo repository.UserRepository, auditRepo repository.AuditRepository, bcryptCost int) UserUseCase {
	return &userService{userRepo: userRepo, auditRepo: auditRepo, bcryptCost: bcryptCost}
}

// CreateUser registers a user and writes an audit entry in the same
// transaction, mirroring the entity_name/operation conventions of the
// database write_audit_log triggers.
func (s *userService) CreateUser(ctx context.Context, db database.DB, username, email, password string) (*model.User, error) {
	username = strings.TrimSpace(username)
	email = strings.TrimSpace(email)

	if username == "" || email == "" || len(password) < 1 {
		return nil, ErrInvalidCredentials
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(password), s.bcryptCost)
	if err != nil {
		return nil, err
	}

	user := &model.User{
		Username:     username,
		Email:        email,
		PasswordHash: string(hash),
		Status:       "active",
	}

	tx, err := db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	id, err := s.userRepo.Create(ctx, tx, user)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			switch pgErr.ConstraintName {
			case "uq_users_username_ci":
				return nil, ErrUsernameTaken
			case "uq_users_email_ci":
				return nil, ErrEmailTaken
			}
		}
		return nil, err
	}
	user.UserID = id

	// The password hash is deliberately excluded from the audit payload.
	if err := s.auditRepo.Log(ctx, tx, &model.AuditLog{
		EntityName: "users",
		EntityID:   id,
		Operation:  "INSERT",
		NewData: marshalAuditData(map[string]any{
			"user_id":  id,
			"username": user.Username,
			"email":    user.Email,
			"status":   user.Status,
		}),
		ChangedAt: time.Now().UTC(),
	}); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return user, nil
}

func (s *userService) Login(ctx context.Context, db database.DB, username, password string) (*model.User, error) {
	user, err := s.userRepo.GetByUsername(ctx, db, username)
	if err != nil {
		return nil, ErrInvalidCredentials
	}
	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password)); err != nil {
		return nil, ErrInvalidCredentials
	}
	return user, nil
}

// marshalAuditData serialises an audit payload; on failure (not expected
// for maps of primitives) an empty string is stored as NULL.
func marshalAuditData(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

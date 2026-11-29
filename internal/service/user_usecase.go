package service

import (
	"context"
	"errors"
	"net/mail"
	"strings"
	"unicode/utf8"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/bcrypt"
)

var (
	ErrInvalidCredentials = errors.New("некорректные данные пользователя")
	ErrUserNotFound       = errors.New("пользователь не найден")
	ErrUsernameTaken      = errors.New("имя пользователя уже занято")
	ErrEmailTaken         = errors.New("email уже зарегистрирован")
	ErrInvalidUserID      = errors.New("ID пользователя должен быть положительным числом")
	ErrInvalidUserStatus  = errors.New("status must be active or blocked")
	ErrInvalidUserSearch  = errors.New("search must contain 1 to 50 characters of valid UTF-8 without NUL")
	ErrUserHasRelations   = errors.New("нельзя удалить пользователя со связанными записями; его можно заблокировать")
)

// UpdateUserInput describes a partial profile update: nil leaves a field unchanged.
// Balance is intentionally absent: wallet changes require a ledger entry.
type UpdateUserInput struct {
	Username *string `json:"username"`
	Email    *string `json:"email"`
	Password *string `json:"password"`
	Status   *string `json:"status"`
}

type UserFilter struct {
	Limit, Offset int
	Status        *string
	Search        *string
}

type UserService struct {
	userRepo   repository.UserRepository
	bcryptCost int
}

func NewUserService(userRepo repository.UserRepository, bcryptCost int) *UserService {
	return &UserService{userRepo: userRepo, bcryptCost: bcryptCost}
}

func (s *UserService) CreateUser(ctx context.Context, db database.DB, username, email, password string) (*model.User, error) {
	username = strings.TrimSpace(username)
	email = strings.TrimSpace(email)

	if !validUsername(username) || !validEmail(email) || !validPassword(password) {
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
		return nil, userError(err)
	}
	user.UserID = id

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return user, nil
}

func (s *UserService) GetUser(ctx context.Context, db database.DB, id int64) (*model.User, error) {
	if id <= 0 {
		return nil, ErrInvalidUserID
	}
	user, err := s.userRepo.GetByID(ctx, db, id)
	return user, userError(err)
}

func (s *UserService) ListUsers(ctx context.Context, db database.DB, filter UserFilter) ([]model.User, error) {
	if filter.Limit < 1 || filter.Limit > 100 || filter.Offset < 0 {
		return nil, ErrInvalidCredentials
	}
	if filter.Status != nil && *filter.Status != "active" && *filter.Status != "blocked" {
		return nil, ErrInvalidUserStatus
	}
	if filter.Search != nil {
		search := strings.TrimSpace(*filter.Search)
		if !validUsername(*filter.Search) || search == "" {
			return nil, ErrInvalidUserSearch
		}
		filter.Search = &search
	}
	return s.userRepo.List(ctx, db, repository.UserFilter(filter))
}

func (s *UserService) GetBalance(ctx context.Context, db database.DB, id int64) (float64, error) {
	user, err := s.GetUser(ctx, db, id)
	if err != nil {
		return 0, err
	}
	return user.Balance, nil
}

func (s *UserService) UpdateUser(ctx context.Context, db database.DB, id int64, input UpdateUserInput) (*model.User, error) {
	if id <= 0 {
		return nil, ErrInvalidUserID
	}
	if input.Username == nil && input.Email == nil && input.Password == nil && input.Status == nil {
		return nil, ErrInvalidCredentials
	}
	if input.Username != nil && !validUsername(strings.TrimSpace(*input.Username)) {
		return nil, ErrInvalidCredentials
	}
	if input.Email != nil && !validEmail(strings.TrimSpace(*input.Email)) {
		return nil, ErrInvalidCredentials
	}
	if input.Status != nil && *input.Status != "active" && *input.Status != "blocked" {
		return nil, ErrInvalidCredentials
	}

	// Hash before locking the row: bcrypt is intentionally slow.
	var passwordHash []byte
	if input.Password != nil {
		if !validPassword(*input.Password) {
			return nil, ErrInvalidCredentials
		}
		var err error
		passwordHash, err = bcrypt.GenerateFromPassword([]byte(*input.Password), s.bcryptCost)
		if err != nil {
			return nil, err
		}
	}

	tx, err := db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	user, err := s.userRepo.GetByIDForUpdate(ctx, tx, id)
	if err != nil {
		return nil, userError(err)
	}

	if input.Username != nil {
		user.Username = strings.TrimSpace(*input.Username)
	}
	if input.Email != nil {
		user.Email = strings.TrimSpace(*input.Email)
	}
	if input.Status != nil {
		user.Status = *input.Status
	}
	if input.Password != nil {
		user.PasswordHash = string(passwordHash)
	}
	if err := s.userRepo.Update(ctx, tx, user); err != nil {
		return nil, userError(err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, userError(err)
	}
	return user, nil
}

func (s *UserService) DeleteUser(ctx context.Context, db database.DB, id int64) error {
	if id <= 0 {
		return ErrInvalidUserID
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	if _, err := s.userRepo.GetByIDForUpdate(ctx, tx, id); err != nil {
		return userError(err)
	}
	if err := s.userRepo.Delete(ctx, tx, id); err != nil {
		return userError(err)
	}

	return userError(tx.Commit(ctx))
}

func validUsername(value string) bool {
	return value != "" && utf8.ValidString(value) && utf8.RuneCountInString(value) <= 50 && !strings.ContainsRune(value, '\x00')
}

func validEmail(value string) bool {
	if value == "" || !utf8.ValidString(value) || utf8.RuneCountInString(value) > 255 || strings.ContainsRune(value, '\x00') {
		return false
	}
	address, err := mail.ParseAddress(value)
	return err == nil && address.Address == value
}

func validPassword(value string) bool {
	// bcrypt accepts at most 72 bytes (not 72 Unicode characters).
	return len(value) > 0 && len(value) <= 72
}

func userError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrUserNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			switch pgErr.ConstraintName {
			case "uq_users_username_ci":
				return ErrUsernameTaken
			case "uq_users_email_ci":
				return ErrEmailTaken
			}
		case "23503", "23001":
			return ErrUserHasRelations
		}
	}
	return err
}

func (s *UserService) Login(ctx context.Context, db database.DB, username, password string) (*model.User, error) {
	user, err := s.userRepo.GetByUsername(ctx, db, username)
	if err != nil {
		return nil, ErrInvalidCredentials
	}
	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password)); err != nil {
		return nil, ErrInvalidCredentials
	}
	return user, nil
}

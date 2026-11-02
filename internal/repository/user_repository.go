package repository

import (
	"context"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/money"
)

// UserRepository defines the user data access contract.
type UserRepository interface {
	Create(ctx context.Context, db database.DB, u *model.User) (int64, error)
	GetByID(ctx context.Context, db database.DB, id int64) (*model.User, error)
	GetByUsername(ctx context.Context, db database.DB, username string) (*model.User, error)
	GetByEmail(ctx context.Context, db database.DB, email string) (*model.User, error)
	UpdateBalance(ctx context.Context, db database.DB, id int64, balance float64) error
}

const usersInsert = `
	INSERT INTO users (username, email, password_hash, balance, status)
	VALUES ($1, $2, $3, $4, $5)
	RETURNING user_id, username, email, password_hash, balance, status, created_at, updated_at
`

const usersSelectByID = `SELECT user_id, username, email, password_hash, balance, status, created_at, updated_at
	FROM users WHERE user_id = $1`

const usersSelectByUsername = `SELECT user_id, username, email, password_hash, balance, status, created_at, updated_at
	FROM users WHERE username = $1`

const usersSelectByEmail = `SELECT user_id, username, email, password_hash, balance, status, created_at, updated_at
	FROM users WHERE email = $1`

const usersUpdateBalance = `UPDATE users SET balance = $1 WHERE user_id = $2`

// pgUserRepository implements UserRepository using pgx.
type pgUserRepository struct{}

// NewUserRepository returns a new pgUserRepository.
func NewUserRepository() UserRepository {
	return &pgUserRepository{}
}

func (r *pgUserRepository) Create(ctx context.Context, db database.DB, u *model.User) (int64, error) {
	var id int64
	err := db.QueryRow(ctx, usersInsert,
		u.Username, u.Email, u.PasswordHash, u.Balance, u.Status).Scan(
		&id, &u.Username, &u.Email, &u.PasswordHash, &u.Balance,
		&u.Status, &u.CreatedAt, &u.UpdatedAt,
	)
	if err != nil {
		return 0, err
	}
	return id, nil
}

func (r *pgUserRepository) GetByID(ctx context.Context, db database.DB, id int64) (*model.User, error) {
	u := &model.User{}
	err := db.QueryRow(ctx, usersSelectByID, id).Scan(
		&u.UserID, &u.Username, &u.Email, &u.PasswordHash, &u.Balance,
		&u.Status, &u.CreatedAt, &u.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return u, nil
}

func (r *pgUserRepository) GetByUsername(ctx context.Context, db database.DB, username string) (*model.User, error) {
	return r.get(ctx, db, username)
}

func (r *pgUserRepository) GetByEmail(ctx context.Context, db database.DB, email string) (*model.User, error) {
	return r.getByColumn(ctx, db, usersSelectByEmail, email)
}

func (r *pgUserRepository) get(ctx context.Context, db database.DB, value string) (*model.User, error) {
	return r.getByColumn(ctx, db, usersSelectByUsername, value)
}

func (r *pgUserRepository) getByColumn(ctx context.Context, db database.DB, query, value string) (*model.User, error) {
	u := &model.User{}
	err := db.QueryRow(ctx, query, value).Scan(
		&u.UserID, &u.Username, &u.Email, &u.PasswordHash, &u.Balance,
		&u.Status, &u.CreatedAt, &u.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return u, nil
}

func (r *pgUserRepository) UpdateBalance(ctx context.Context, db database.DB, id int64, balance float64) error {
	_, err := db.Exec(ctx, usersUpdateBalance, money.Format(balance), id)
	return err
}

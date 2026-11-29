package repository

import (
	"context"

	"myproject/internal/database"
	"myproject/internal/model"

	"github.com/jackc/pgx/v5"
)

// UserRepository defines the user data access contract.
type UserRepository interface {
	Create(ctx context.Context, db database.DB, u *model.User) (int64, error)
	GetByID(ctx context.Context, db database.DB, id int64) (*model.User, error)
	GetByIDForUpdate(ctx context.Context, db database.DB, id int64) (*model.User, error)
	List(ctx context.Context, db database.DB, filter UserFilter) ([]model.User, error)
	GetByUsername(ctx context.Context, db database.DB, username string) (*model.User, error)

	Update(ctx context.Context, db database.DB, u *model.User) error
	Delete(ctx context.Context, db database.DB, id int64) error
}

type UserFilter struct {
	Limit, Offset int
	Status        *string
	Search        *string
}

const usersInsert = `
	INSERT INTO users (username, email, password_hash, status)
	VALUES ($1, $2, $3, $4)
	RETURNING user_id, username, email, password_hash, balance, status, created_at, updated_at
`

const usersSelectByID = `SELECT user_id, username, email, password_hash, balance, status, created_at, updated_at
	FROM users WHERE user_id = $1`

const usersSelectByUsername = `SELECT user_id, username, email, password_hash, balance, status, created_at, updated_at
	FROM users WHERE username = $1`

const usersList = `SELECT user_id, username, email, password_hash, balance, status, created_at, updated_at
	FROM users WHERE ($1::text IS NULL OR status = $1)
	AND ($2::text IS NULL OR strpos(lower(username), lower($2)) > 0)
	ORDER BY user_id LIMIT $3 OFFSET $4`

// Profile updates deliberately leave balance unchanged. Balance is maintained
// by the balance_transactions trigger, not by user CRUD.
const usersUpdate = `UPDATE users
	SET username = $1, email = $2, password_hash = $3, status = $4
	WHERE user_id = $5
	RETURNING user_id, username, email, password_hash, balance, status, created_at, updated_at`

// pgUserRepository implements UserRepository using pgx.
type pgUserRepository struct{}

// NewUserRepository returns a new pgUserRepository.
func NewUserRepository() UserRepository {
	return &pgUserRepository{}
}

func (r *pgUserRepository) Create(ctx context.Context, db database.DB, u *model.User) (int64, error) {
	var id int64
	err := db.QueryRow(ctx, usersInsert,
		u.Username, u.Email, u.PasswordHash, u.Status).Scan(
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

// GetByIDForUpdate must be called inside a transaction. It locks the user so
// an audit snapshot and the subsequent change refer to the same row version.
func (r *pgUserRepository) GetByIDForUpdate(ctx context.Context, db database.DB, id int64) (*model.User, error) {
	u := &model.User{}
	err := scanUser(db.QueryRow(ctx, usersSelectByID+" FOR UPDATE", id), u)
	return u, err
}

func (r *pgUserRepository) List(ctx context.Context, db database.DB, filter UserFilter) ([]model.User, error) {
	rows, err := db.Query(ctx, usersList, filter.Status, filter.Search, filter.Limit, filter.Offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	users := make([]model.User, 0)
	for rows.Next() {
		var u model.User
		if err := scanUser(rows, &u); err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

func (r *pgUserRepository) Update(ctx context.Context, db database.DB, u *model.User) error {
	return scanUser(db.QueryRow(ctx, usersUpdate,
		u.Username, u.Email, u.PasswordHash, u.Status, u.UserID), u)
}

func (r *pgUserRepository) Delete(ctx context.Context, db database.DB, id int64) error {
	result, err := db.Exec(ctx, "DELETE FROM users WHERE user_id = $1", id)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return nil
}

func scanUser(row pgx.Row, u *model.User) error {
	return row.Scan(&u.UserID, &u.Username, &u.Email, &u.PasswordHash,
		&u.Balance, &u.Status, &u.CreatedAt, &u.UpdatedAt)
}

func (r *pgUserRepository) GetByUsername(ctx context.Context, db database.DB, username string) (*model.User, error) {
	u := &model.User{}
	if err := scanUser(db.QueryRow(ctx, usersSelectByUsername, username), u); err != nil {
		return nil, err
	}
	return u, nil
}

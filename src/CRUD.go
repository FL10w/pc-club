package users

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
)

func CreateUser(
	ctx context.Context,
	db *pgxpool.Pool,
	username string,
	email string,
	password string,
) (int64, error) {

	username = strings.TrimSpace(username)
	email = strings.TrimSpace(email)

	if username == "" || email == "" || len(password) < 1 {
		return 0, errors.New("некорректные данные пользователя")
	}

	hash, err := bcrypt.GenerateFromPassword(
		[]byte(password),
		bcrypt.DefaultCost,
	)
	if err != nil {
		return 0, err
	}

	query := `
        INSERT INTO users (username, email, password_hash)
        VALUES ($1, $2, $3)
        RETURNING user_id
    `

	var userID int64

	err = db.QueryRow(
		ctx,
		query,
		username,
		email,
		string(hash),
	).Scan(&userID)

	if err != nil {
		return 0, err
	}

	return userID, nil
}

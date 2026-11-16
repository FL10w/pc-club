package repository

import (
	"context"
	"time"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/money"
)

// SessionRepository abstracts sessions and reservations access.
type SessionRepository interface {
	CreateReservation(ctx context.Context, db database.DB, r *model.Reservation) (int64, error)
	GetActiveSessionByUser(ctx context.Context, db database.DB, userID int64) (*model.Session, error)
	GetSessionByID(ctx context.Context, db database.DB, sessionID int64) (*model.Session, error)
	GetSessionByIDForUpdate(ctx context.Context, db database.DB, sessionID int64) (*model.Session, error)
	ListSessions(ctx context.Context, db database.DB, filter SessionFilter) ([]model.Session, error)
	StartSession(ctx context.Context, db database.DB, s *model.Session) (int64, error)
	CompleteSession(ctx context.Context, db database.DB, sessionID int64, endedAt time.Time) (int64, error)
}

type SessionFilter struct {
	Limit, Offset                            int
	UserID, PlaceID, TariffID, ReservationID *int64
	Status                                   *string
}

const sessionColumns = `session_id, user_id, place_id, tariff_id, reservation_id, discount_id, duration_minutes, started_at, planned_end_at, ended_at, base_price, discount_amount, total_price, status, created_at, updated_at`
const sessionByID = `SELECT ` + sessionColumns + ` FROM sessions WHERE session_id=$1`
const sessionsList = `SELECT ` + sessionColumns + ` FROM sessions
	WHERE ($1::bigint IS NULL OR user_id=$1) AND ($2::bigint IS NULL OR place_id=$2)
	AND ($3::bigint IS NULL OR tariff_id=$3) AND ($4::bigint IS NULL OR reservation_id=$4)
	AND ($5::text IS NULL OR status=$5)
	ORDER BY started_at DESC, session_id DESC LIMIT $6 OFFSET $7`

const (
	reservationsInsert = `
		INSERT INTO reservations (user_id, place_id, starts_at, ends_at, status, note)
		VALUES ($1, $2, $3, $4, $5, $6) RETURNING reservation_id, user_id, place_id, starts_at, ends_at, status, note, created_at, updated_at`

	sessionsSelectActiveByUser = `SELECT session_id, user_id, place_id, tariff_id, reservation_id, discount_id, duration_minutes, started_at, planned_end_at, ended_at, base_price, discount_amount, total_price, status, created_at, updated_at
		FROM sessions WHERE user_id = $1 AND status = 'active' LIMIT 1`

	sessionsStart = `
		INSERT INTO sessions (user_id, place_id, tariff_id, reservation_id, discount_id, duration_minutes, started_at, planned_end_at, base_price, discount_amount, total_price, status)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, 'active') RETURNING ` + sessionColumns

	sessionsComplete = `UPDATE sessions SET status = 'completed', ended_at = $2 WHERE session_id = $1 AND status = 'active' RETURNING user_id`
)

type pgSessionRepository struct{}

func NewSessionRepository() SessionRepository {
	return &pgSessionRepository{}
}

func (r *pgSessionRepository) CreateReservation(ctx context.Context, db database.DB, res *model.Reservation) (int64, error) {
	var id int64
	err := db.QueryRow(ctx, reservationsInsert,
		res.UserID, res.PlaceID, res.StartsAt, res.EndsAt, res.Status, res.Note).Scan(
		&id, &res.UserID, &res.PlaceID, &res.StartsAt, &res.EndsAt, &res.Status, &res.Note, &res.CreatedAt, &res.UpdatedAt,
	)
	return id, err
}

func (r *pgSessionRepository) GetActiveSessionByUser(ctx context.Context, db database.DB, userID int64) (*model.Session, error) {
	return scanSession(db.QueryRow(ctx, sessionsSelectActiveByUser, userID))
}

func scanSession(row interface{ Scan(...any) error }) (*model.Session, error) {
	s := &model.Session{}
	err := row.Scan(
		&s.SessionID, &s.UserID, &s.PlaceID, &s.TariffID, &s.ReservationID, &s.DiscountID,
		&s.DurationMinutes, &s.StartedAt, &s.PlannedEndAt, &s.EndedAt, &s.BasePrice, &s.DiscountAmount,
		&s.TotalPrice, &s.Status, &s.CreatedAt, &s.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return s, nil
}

func (r *pgSessionRepository) GetSessionByID(ctx context.Context, db database.DB, id int64) (*model.Session, error) {
	return scanSession(db.QueryRow(ctx, sessionByID, id))
}

func (r *pgSessionRepository) GetSessionByIDForUpdate(ctx context.Context, db database.DB, id int64) (*model.Session, error) {
	return scanSession(db.QueryRow(ctx, sessionByID+" FOR UPDATE", id))
}

func (r *pgSessionRepository) ListSessions(ctx context.Context, db database.DB, filter SessionFilter) ([]model.Session, error) {
	rows, err := db.Query(ctx, sessionsList, filter.UserID, filter.PlaceID, filter.TariffID, filter.ReservationID, filter.Status, filter.Limit, filter.Offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]model.Session, 0)
	for rows.Next() {
		session, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, *session)
	}
	return result, rows.Err()
}

func (r *pgSessionRepository) StartSession(ctx context.Context, db database.DB, s *model.Session) (int64, error) {
	stored, err := scanSession(db.QueryRow(ctx, sessionsStart,
		s.UserID, s.PlaceID, s.TariffID, s.ReservationID, s.DiscountID, s.DurationMinutes,
		s.StartedAt, s.PlannedEndAt, money.Format(s.BasePrice), money.Format(s.DiscountAmount), money.Format(s.TotalPrice)))
	if err != nil {
		return 0, err
	}
	*s = *stored
	return s.SessionID, nil
}

// CompleteSession marks the session completed and returns the owner's
// user_id (for audit attribution). pgx.ErrNoRows means the session was
// not found or was not active.
func (r *pgSessionRepository) CompleteSession(ctx context.Context, db database.DB, sessionID int64, endedAt time.Time) (int64, error) {
	var userID int64
	err := db.QueryRow(ctx, sessionsComplete, sessionID, endedAt).Scan(&userID)
	if err != nil {
		return 0, err
	}
	return userID, nil
}

package repository

import (
	"context"

	"myproject/internal/database"
	"myproject/internal/model"

	"github.com/jackc/pgx/v5"
)

type ReservationFilter struct {
	Limit, Offset   int
	UserID, PlaceID *int64
	Status          *string
}

type ReservationRepository interface {
	CreateReservation(context.Context, database.DB, *model.Reservation) (int64, error)
	GetReservationByID(context.Context, database.DB, int64) (*model.Reservation, error)
	GetReservationByIDForUpdate(context.Context, database.DB, int64) (*model.Reservation, error)
	ListReservations(context.Context, database.DB, ReservationFilter) ([]model.Reservation, error)
	ReservationHasSession(context.Context, database.DB, int64) (bool, error)
	UpdateReservation(context.Context, database.DB, *model.Reservation) error
}

// Reuse the existing session repository's INSERT instead of maintaining a
// second implementation of reservation creation.
type pgReservationRepository struct{ SessionRepository }

func NewReservationRepository(sessions SessionRepository) ReservationRepository {
	return &pgReservationRepository{SessionRepository: sessions}
}

const reservationColumns = `reservation_id, user_id, place_id, starts_at, ends_at, status, note, created_at, updated_at`
const reservationByID = `SELECT ` + reservationColumns + ` FROM reservations WHERE reservation_id=$1`
const reservationsList = `SELECT ` + reservationColumns + ` FROM reservations
	WHERE ($1::bigint IS NULL OR user_id=$1) AND ($2::bigint IS NULL OR place_id=$2)
	AND ($3::text IS NULL OR status=$3) ORDER BY reservation_id ASC LIMIT $4 OFFSET $5`
const reservationUpdate = `UPDATE reservations SET place_id=$2, starts_at=$3, ends_at=$4, status=$5, note=$6
	WHERE reservation_id=$1 RETURNING ` + reservationColumns

func scanReservation(row pgx.Row) (*model.Reservation, error) {
	r := &model.Reservation{}
	err := row.Scan(&r.ReservationID, &r.UserID, &r.PlaceID, &r.StartsAt, &r.EndsAt, &r.Status, &r.Note, &r.CreatedAt, &r.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return r, nil
}

func (r *pgReservationRepository) GetReservationByID(ctx context.Context, db database.DB, id int64) (*model.Reservation, error) {
	return scanReservation(db.QueryRow(ctx, reservationByID, id))
}

func (r *pgReservationRepository) GetReservationByIDForUpdate(ctx context.Context, db database.DB, id int64) (*model.Reservation, error) {
	return scanReservation(db.QueryRow(ctx, reservationByID+" FOR UPDATE", id))
}

func (r *pgReservationRepository) ListReservations(ctx context.Context, db database.DB, filter ReservationFilter) ([]model.Reservation, error) {
	rows, err := db.Query(ctx, reservationsList, filter.UserID, filter.PlaceID, filter.Status, filter.Limit, filter.Offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]model.Reservation, 0)
	for rows.Next() {
		reservation, err := scanReservation(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, *reservation)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func (r *pgReservationRepository) ReservationHasSession(ctx context.Context, db database.DB, id int64) (bool, error) {
	var used bool
	err := db.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM sessions WHERE reservation_id=$1)", id).Scan(&used)
	return used, err
}

func (r *pgReservationRepository) UpdateReservation(ctx context.Context, db database.DB, reservation *model.Reservation) error {
	updated, err := scanReservation(db.QueryRow(ctx, reservationUpdate, reservation.ReservationID, reservation.PlaceID, reservation.StartsAt, reservation.EndsAt, reservation.Status, reservation.Note))
	if err != nil {
		return err
	}
	*reservation = *updated
	return nil
}

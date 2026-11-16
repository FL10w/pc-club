package service

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrInvalidReservationID       = errors.New("ID бронирования должен быть положительным числом")
	ErrInvalidReservationData     = errors.New("некорректные данные бронирования, примечание или способ изменения статуса")
	ErrInvalidReservationInterval = errors.New("укажите будущий интервал с окончанием позже начала и длительностью не более 30 дней")
	ErrInvalidReservationFilter   = errors.New("некорректные фильтры бронирований")
	ErrReservationNotFound        = errors.New("бронирование не найдено")
	ErrReservationConflict        = errors.New("место уже забронировано или занято сессией на этот интервал")
	ErrReservationStateConflict   = errors.New("изменение конфликтует со статусом, временем или использованием бронирования")
	ErrReservationUnavailable     = errors.New("зона или место неактивны либо на месте нет исправного компьютера")
	ErrReservationUserInactive    = errors.New("пользователь заблокирован")
)

type CreateReservationInput struct {
	UserID, PlaceID  int64
	StartsAt, EndsAt time.Time
	Note             *string
}

type UpdateReservationInput struct {
	PlaceID          *int64
	StartsAt, EndsAt *time.Time
	Note             *string
	NoteSet          bool
	Status           *string
}

type ReservationFilter struct {
	Limit, Offset   int
	UserID, PlaceID *int64
	Status          *string
}

type ReservationUseCase interface {
	CreateReservation(context.Context, database.DB, CreateReservationInput) (*model.Reservation, error)
	GetReservation(context.Context, database.DB, int64) (*model.Reservation, error)
	ListReservations(context.Context, database.DB, ReservationFilter) ([]model.Reservation, error)
	UpdateReservation(context.Context, database.DB, int64, UpdateReservationInput) (*model.Reservation, error)
	ConfirmReservation(context.Context, database.DB, int64) (*model.Reservation, error)
	CancelReservation(context.Context, database.DB, int64) (*model.Reservation, error)
}

type reservationService struct {
	reservationRepo repository.ReservationRepository
	userRepo        repository.UserRepository
	zoneRepo        repository.ZoneRepository
	now             func() time.Time
}

func NewReservationUseCase(reservations repository.ReservationRepository, users repository.UserRepository, zones repository.ZoneRepository, now func() time.Time) ReservationUseCase {
	if now == nil {
		now = time.Now
	}
	return &reservationService{reservationRepo: reservations, userRepo: users, zoneRepo: zones, now: now}
}

func (s *reservationService) CreateReservation(ctx context.Context, db database.DB, input CreateReservationInput) (*model.Reservation, error) {
	return retryTransaction(ctx, func() (*model.Reservation, error) {
		r, err := s.createReservation(ctx, db, input)
		return r, reservationError(err)
	})
}

func (s *reservationService) createReservation(ctx context.Context, db database.DB, input CreateReservationInput) (*model.Reservation, error) {
	if input.UserID <= 0 || input.PlaceID <= 0 || (input.Note != nil && !validReservationNote(*input.Note)) {
		return nil, ErrInvalidReservationData
	}
	r := &model.Reservation{UserID: input.UserID, PlaceID: input.PlaceID, Status: "pending", StartsAt: reservationTime(input.StartsAt), EndsAt: reservationTime(input.EndsAt)}
	if input.Note != nil {
		r.Note = sql.NullString{String: *input.Note, Valid: true}
	}
	if err := validateReservationInterval(r.StartsAt, r.EndsAt, s.now()); err != nil {
		return nil, err
	}
	tx, err := database.BeginReadCommitted(ctx, db)
	if err != nil {
		return nil, reservationError(err)
	}
	defer tx.Rollback(ctx)
	user, err := s.userRepo.GetByIDForUpdate(ctx, tx, r.UserID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, reservationError(err)
	}
	place, err := s.zoneRepo.GetPlaceByIDForUpdate(ctx, tx, r.PlaceID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrPlaceNotFound
		}
		return nil, reservationError(err)
	}
	if err := s.requireBookablePlace(ctx, tx, user, place); err != nil {
		return nil, err
	}
	// Waiting for a row lock may have crossed the requested start time.
	if err := validateReservationInterval(r.StartsAt, r.EndsAt, s.now()); err != nil {
		return nil, err
	}
	id, err := s.reservationRepo.CreateReservation(ctx, tx, r)
	if err != nil {
		return nil, reservationError(err)
	}
	r.ReservationID = id
	// The existing SQL audit trigger runs in this transaction. No Go audit copy.
	return commitReservation(ctx, tx, r)
}

func (s *reservationService) GetReservation(ctx context.Context, db database.DB, id int64) (*model.Reservation, error) {
	if id <= 0 {
		return nil, ErrInvalidReservationID
	}
	r, err := s.reservationRepo.GetReservationByID(ctx, db, id)
	return r, reservationError(err)
}

func (s *reservationService) ListReservations(ctx context.Context, db database.DB, filter ReservationFilter) ([]model.Reservation, error) {
	if filter.Limit < 1 || filter.Limit > 100 || filter.Offset < 0 {
		return nil, ErrInvalidPagination
	}
	if (filter.UserID != nil && *filter.UserID <= 0) || (filter.PlaceID != nil && *filter.PlaceID <= 0) ||
		(filter.Status != nil && !validReservationStatus(*filter.Status)) {
		return nil, ErrInvalidReservationFilter
	}
	rows, err := s.reservationRepo.ListReservations(ctx, db, repository.ReservationFilter{Limit: filter.Limit, Offset: filter.Offset, UserID: filter.UserID, PlaceID: filter.PlaceID, Status: filter.Status})
	if err != nil {
		return nil, err
	}
	result := make([]model.Reservation, 0, len(rows))
	for _, row := range rows {
		result = append(result, *row)
	}
	return result, nil
}

func (s *reservationService) UpdateReservation(ctx context.Context, db database.DB, id int64, input UpdateReservationInput) (*model.Reservation, error) {
	return retryTransaction(ctx, func() (*model.Reservation, error) {
		r, err := s.updateReservation(ctx, db, id, input)
		return r, reservationError(err)
	})
}

func (s *reservationService) updateReservation(ctx context.Context, db database.DB, id int64, input UpdateReservationInput) (*model.Reservation, error) {
	if id <= 0 {
		return nil, ErrInvalidReservationID
	}
	details := input.PlaceID != nil || input.StartsAt != nil || input.EndsAt != nil || input.Note != nil || input.NoteSet
	if input.Status != nil {
		if details || (*input.Status != "completed" && *input.Status != "no_show") {
			return nil, ErrInvalidReservationData
		}
		return s.changeReservationStatusOnce(ctx, db, id, *input.Status)
	}
	if !details || (input.PlaceID != nil && *input.PlaceID <= 0) || (input.Note != nil && !validReservationNote(*input.Note)) {
		return nil, ErrInvalidReservationData
	}
	tx, err := database.BeginReadCommitted(ctx, db)
	if err != nil {
		return nil, reservationError(err)
	}
	defer tx.Rollback(ctx)
	locked, err := s.lockReservation(ctx, tx, id, input.PlaceID)
	if err != nil {
		return nil, err
	}
	r := locked.reservation
	if !openReservation(r.Status) {
		return nil, ErrReservationStateConflict
	}
	old := *r
	if input.PlaceID != nil {
		r.PlaceID = *input.PlaceID
	}
	if input.StartsAt != nil {
		r.StartsAt = reservationTime(*input.StartsAt)
	}
	if input.EndsAt != nil {
		r.EndsAt = reservationTime(*input.EndsAt)
	}
	if input.NoteSet || input.Note != nil {
		r.Note = sql.NullString{}
		if input.Note != nil {
			r.Note = sql.NullString{String: *input.Note, Valid: true}
		}
	}
	rescheduled := r.PlaceID != old.PlaceID || !r.StartsAt.Equal(old.StartsAt) || !r.EndsAt.Equal(old.EndsAt)
	if rescheduled {
		now := s.now()
		if old.StartsAt.Before(reservationTime(now)) {
			return nil, ErrReservationStateConflict
		}
		if err := validateReservationInterval(r.StartsAt, r.EndsAt, now); err != nil {
			return nil, err
		}
		if err := s.requireBookablePlace(ctx, tx, locked.user, locked.place); err != nil {
			return nil, err
		}
	}
	if !sameReservationDetails(&old, r) {
		if err := s.reservationRepo.UpdateReservation(ctx, tx, r); err != nil {
			return nil, reservationError(err)
		}
	}
	return commitReservation(ctx, tx, r)
}

func (s *reservationService) ConfirmReservation(ctx context.Context, db database.DB, id int64) (*model.Reservation, error) {
	return s.changeReservationStatus(ctx, db, id, "confirmed")
}

func (s *reservationService) CancelReservation(ctx context.Context, db database.DB, id int64) (*model.Reservation, error) {
	return s.changeReservationStatus(ctx, db, id, "cancelled")
}

func (s *reservationService) changeReservationStatus(ctx context.Context, db database.DB, id int64, target string) (*model.Reservation, error) {
	return retryTransaction(ctx, func() (*model.Reservation, error) {
		r, err := s.changeReservationStatusOnce(ctx, db, id, target)
		return r, reservationError(err)
	})
}

func (s *reservationService) changeReservationStatusOnce(ctx context.Context, db database.DB, id int64, target string) (*model.Reservation, error) {
	if id <= 0 {
		return nil, ErrInvalidReservationID
	}
	tx, err := database.BeginReadCommitted(ctx, db)
	if err != nil {
		return nil, reservationError(err)
	}
	defer tx.Rollback(ctx)
	locked, err := s.lockReservation(ctx, tx, id, nil)
	if err != nil {
		return nil, err
	}
	r := locked.reservation
	if (target == "confirmed" || target == "cancelled") && r.Status == target {
		return commitReservation(ctx, tx, r)
	}
	if !openReservation(r.Status) {
		return nil, ErrReservationStateConflict
	}
	now := reservationTime(s.now())
	switch target {
	case "confirmed":
		if r.Status != "pending" || r.StartsAt.Before(now) {
			return nil, ErrReservationStateConflict
		}
		if err := validateReservationInterval(r.StartsAt, r.EndsAt, now); err != nil {
			return nil, err
		}
		if err := s.requireBookablePlace(ctx, tx, locked.user, locked.place); err != nil {
			return nil, err
		}
	case "cancelled":
		// Cancellation releases an unused claim even if its owner or hardware
		// has since been disabled. It never deletes history.
	case "completed":
		if r.Status != "confirmed" || r.EndsAt.After(now) {
			return nil, ErrReservationStateConflict
		}
	case "no_show":
		if r.StartsAt.After(now) {
			return nil, ErrReservationStateConflict
		}
	default:
		return nil, ErrInvalidReservationData
	}
	r.Status = target
	if err := s.reservationRepo.UpdateReservation(ctx, tx, r); err != nil {
		return nil, reservationError(err)
	}
	return commitReservation(ctx, tx, r)
}

type lockedReservation struct {
	reservation *model.Reservation
	user        *model.User
	place       *model.Place
}

func (s *reservationService) lockReservation(ctx context.Context, db database.DB, id int64, target *int64) (*lockedReservation, error) {
	snapshot, err := s.reservationRepo.GetReservationByID(ctx, db, id)
	if err != nil {
		return nil, reservationError(err)
	}
	user, err := s.userRepo.GetByIDForUpdate(ctx, db, snapshot.UserID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, reservationError(err)
	}
	placeID := snapshot.PlaceID
	ids := []int64{placeID}
	if target != nil && *target != placeID {
		placeID = *target
		ids = append(ids, placeID)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	var place *model.Place
	for _, id := range ids {
		locked, err := s.zoneRepo.GetPlaceByIDForUpdate(ctx, db, id)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				if id == snapshot.PlaceID {
					return nil, ErrReservationStateConflict
				}
				return nil, ErrPlaceNotFound
			}
			return nil, reservationError(err)
		}
		if id == placeID {
			place = locked
		}
	}
	r, err := s.reservationRepo.GetReservationByIDForUpdate(ctx, db, snapshot.ReservationID)
	if err != nil {
		return nil, reservationError(err)
	}
	if r.UserID != snapshot.UserID || r.PlaceID != snapshot.PlaceID {
		return nil, ErrReservationStateConflict
	}
	used, err := s.reservationRepo.ReservationHasSession(ctx, db, r.ReservationID)
	if err != nil {
		return nil, reservationError(err)
	}
	if used {
		return nil, ErrReservationStateConflict
	}
	return &lockedReservation{reservation: r, user: user, place: place}, nil
}

func (s *reservationService) requireBookablePlace(ctx context.Context, db database.DB, user *model.User, place *model.Place) error {
	if user.Status != "active" {
		return ErrReservationUserInactive
	}
	if place.Status != "active" {
		return ErrReservationUnavailable
	}
	zone, err := s.zoneRepo.GetZoneByID(ctx, db, place.ZoneID)
	if err != nil {
		return zoneError(err)
	}
	if !zone.IsActive {
		return ErrReservationUnavailable
	}
	device, err := s.zoneRepo.GetDeviceByPlace(ctx, db, place.PlaceID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrReservationUnavailable
		}
		return reservationError(err)
	}
	if device.Status != "working" {
		return ErrReservationUnavailable
	}
	return nil
}

func commitReservation(ctx context.Context, tx pgx.Tx, r *model.Reservation) (*model.Reservation, error) {
	if err := tx.Commit(ctx); err != nil {
		return nil, reservationError(err)
	}
	return r, nil
}

func reservationTime(value time.Time) time.Time { return value.UTC().Truncate(time.Microsecond) }

func validateReservationInterval(start, end, now time.Time) error {
	if !validAvailabilityTime(start) || !validAvailabilityTime(end) || !end.After(start) ||
		end.After(start.Add(MaxAvailabilityDuration)) || start.Before(reservationTime(now)) {
		return ErrInvalidReservationInterval
	}
	return nil
}

func validReservationNote(value string) bool {
	return utf8.ValidString(value) && !strings.ContainsRune(value, '\x00')
}
func openReservation(status string) bool { return status == "pending" || status == "confirmed" }
func validReservationStatus(status string) bool {
	return openReservation(status) || status == "cancelled" || status == "completed" || status == "no_show"
}

func sameReservationDetails(a, b *model.Reservation) bool {
	return a.PlaceID == b.PlaceID && a.StartsAt.Equal(b.StartsAt) && a.EndsAt.Equal(b.EndsAt) && a.Status == b.Status &&
		a.Note.Valid == b.Note.Valid && (!a.Note.Valid || a.Note.String == b.Note.String)
}

func reservationError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrReservationNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch {
		case pgErr.Code == "23P01" && pgErr.ConstraintName == "ex_reservations_no_overlap":
			return ErrReservationConflict
		case pgErr.Code == "40001" || pgErr.Code == "40P01" || pgErr.Code == "55P03":
			return transactionRetryError(err)
		case pgErr.Code == "23503" && pgErr.ConstraintName == "reservations_user_id_fkey":
			return ErrUserNotFound
		case pgErr.Code == "23503" && pgErr.ConstraintName == "reservations_place_id_fkey":
			return ErrPlaceNotFound
		case pgErr.Code == "23514" && pgErr.ConstraintName == "a07_reservation_state":
			return ErrReservationStateConflict
		case pgErr.Code == "23514" && pgErr.ConstraintName == "ck_reservation_time":
			return ErrInvalidReservationInterval
		case pgErr.Code == "23514" && pgErr.ConstraintName == "reservations_status_check":
			return ErrInvalidReservationData
		case pgErr.Code == "23514" && pgErr.Message == "Blocked user cannot book a place":
			return ErrReservationUserInactive
		case pgErr.Code == "23514" && strings.HasPrefix(pgErr.Message, "Place ") && strings.HasSuffix(pgErr.Message, " already has an active session in this interval"):
			return ErrReservationConflict
		case pgErr.Code == "23514" && (strings.HasPrefix(pgErr.Message, "Cannot reserve an inactive or missing place ") ||
			(strings.HasPrefix(pgErr.Message, "Place ") && (strings.HasSuffix(pgErr.Message, " has no working computer") || strings.HasSuffix(pgErr.Message, " belongs to an inactive zone")))):
			return ErrReservationUnavailable
		}
	}
	return err
}

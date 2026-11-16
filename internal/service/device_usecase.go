package service

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strings"
	"unicode/utf8"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrInvalidDeviceID      = errors.New("ID компьютера должен быть положительным числом")
	ErrInvalidDeviceData    = errors.New("некорректные характеристики, объём памяти, место или статус компьютера")
	ErrInvalidDeviceFilter  = errors.New("некорректный фильтр компьютеров: положительный place_id и статус working, maintenance или retired")
	ErrDeviceNotFound       = errors.New("компьютер не найден")
	ErrDevicePlaceTaken     = errors.New("на этом месте уже установлен компьютер")
	ErrDeviceInventoryTaken = errors.New("инвентарный номер уже используется")
	ErrDeviceStateConflict  = errors.New("изменение компьютера конфликтует с активной сессией, бронированием или конкурентной операцией")
	ErrDeviceHasRelations   = errors.New("компьютер связан с другими объектами и не может быть удалён")
)

type CreateDeviceInput struct {
	PlaceID         int64
	InventoryCode   *string
	CPU             string
	GPU             string
	RamGB           int
	StorageGB       *int64
	OperatingSystem *string
	Status          *string
}

type UpdateDeviceInput struct {
	PlaceID            *int64
	InventoryCode      *string
	InventoryCodeSet   bool
	CPU                *string
	GPU                *string
	RamGB              *int
	StorageGB          *int64
	StorageGBSet       bool
	OperatingSystem    *string
	OperatingSystemSet bool
	Status             *string
}

type DeviceFilter struct {
	Limit, Offset int
	PlaceID       *int64
	Status        *string
}

type DeviceUseCase interface {
	CreateDevice(ctx context.Context, db database.DB, input CreateDeviceInput) (*model.Device, error)
	GetDevice(ctx context.Context, db database.DB, id int64) (*model.Device, error)
	ListDevices(ctx context.Context, db database.DB, filter DeviceFilter) ([]model.Device, error)
	UpdateDevice(ctx context.Context, db database.DB, id int64, input UpdateDeviceInput) (*model.Device, error)
	DeleteDevice(ctx context.Context, db database.DB, id int64) error
}

type deviceService struct{ zoneRepo repository.ZoneRepository }

func NewDeviceUseCase(zoneRepo repository.ZoneRepository) DeviceUseCase {
	return &deviceService{zoneRepo: zoneRepo}
}

func (s *deviceService) CreateDevice(ctx context.Context, db database.DB, input CreateDeviceInput) (*model.Device, error) {
	// Validate the wider input before narrowing it to model.Device's int16.
	if input.RamGB < 1 || input.RamGB > 32767 {
		return nil, ErrInvalidDeviceData
	}
	device := &model.Device{PlaceID: input.PlaceID, CPU: strings.TrimSpace(input.CPU),
		GPU: strings.TrimSpace(input.GPU), RamGB: int16(input.RamGB), Status: "working"}
	if input.InventoryCode != nil {
		device.InventoryCode = sql.NullString{String: *input.InventoryCode, Valid: true}
	}
	if input.StorageGB != nil {
		device.StorageGB = sql.NullInt64{Int64: *input.StorageGB, Valid: true}
	}
	if input.OperatingSystem != nil {
		device.OperatingSystem = sql.NullString{String: *input.OperatingSystem, Valid: true}
	}
	if input.Status != nil {
		device.Status = *input.Status
	}
	if err := validateDevice(device); err != nil {
		return nil, err
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return nil, deviceError(err)
	}
	defer tx.Rollback(ctx)
	// A session/booking trigger also locks this row before checking equipment.
	if _, err := s.zoneRepo.GetPlaceByIDForUpdate(ctx, tx, device.PlaceID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrPlaceNotFound
		}
		return nil, deviceError(err)
	}
	if err := s.requireEmptyDevicePlace(ctx, tx, device.PlaceID); err != nil {
		return nil, err
	}
	id, err := s.zoneRepo.CreateDevice(ctx, tx, device)
	if err != nil {
		return nil, deviceError(err)
	}
	device.DeviceID = id
	if err := tx.Commit(ctx); err != nil {
		return nil, deviceError(err)
	}
	return device, nil
}

func (s *deviceService) GetDevice(ctx context.Context, db database.DB, id int64) (*model.Device, error) {
	if id <= 0 {
		return nil, ErrInvalidDeviceID
	}
	device, err := s.zoneRepo.GetDeviceByID(ctx, db, id)
	return device, deviceError(err)
}

func (s *deviceService) ListDevices(ctx context.Context, db database.DB, filter DeviceFilter) ([]model.Device, error) {
	if filter.Limit < 1 || filter.Limit > 100 || filter.Offset < 0 {
		return nil, ErrInvalidPagination
	}
	if (filter.PlaceID != nil && *filter.PlaceID <= 0) || (filter.Status != nil && !validDeviceStatus(*filter.Status)) {
		return nil, ErrInvalidDeviceFilter
	}
	devices, err := s.zoneRepo.ListDevices(ctx, db, repository.DeviceFilter{
		Limit: filter.Limit, Offset: filter.Offset, PlaceID: filter.PlaceID, Status: filter.Status,
	})
	if err != nil {
		return nil, err
	}
	result := make([]model.Device, 0, len(devices))
	for _, device := range devices {
		result = append(result, *device)
	}
	return result, nil
}

func (s *deviceService) UpdateDevice(ctx context.Context, db database.DB, id int64, input UpdateDeviceInput) (*model.Device, error) {
	if id <= 0 {
		return nil, ErrInvalidDeviceID
	}
	if !hasDeviceChanges(input) || (input.PlaceID != nil && *input.PlaceID <= 0) ||
		(input.RamGB != nil && (*input.RamGB < 1 || *input.RamGB > 32767)) {
		return nil, ErrInvalidDeviceData
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return nil, deviceError(err)
	}
	defer tx.Rollback(ctx)
	device, err := s.lockDevice(ctx, tx, id, input.PlaceID)
	if err != nil {
		return nil, err
	}
	oldPlace, oldStatus := device.PlaceID, device.Status
	if err := applyDeviceUpdate(device, input); err != nil {
		return nil, err
	}
	moving := device.PlaceID != oldPlace
	if moving || (oldStatus == "working" && device.Status != "working") {
		if err := s.requireIdleDevicePlace(ctx, tx, oldPlace); err != nil {
			return nil, err
		}
	}
	if moving {
		if err := s.requireEmptyDevicePlace(ctx, tx, device.PlaceID); err != nil {
			return nil, err
		}
	}
	if err := s.zoneRepo.UpdateDevice(ctx, tx, device); err != nil {
		return nil, deviceError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, deviceError(err)
	}
	return device, nil
}

func (s *deviceService) DeleteDevice(ctx context.Context, db database.DB, id int64) error {
	if id <= 0 {
		return ErrInvalidDeviceID
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return deviceError(err)
	}
	defer tx.Rollback(ctx)
	device, err := s.lockDevice(ctx, tx, id, nil)
	if err != nil {
		return err
	}
	if err := s.requireIdleDevicePlace(ctx, tx, device.PlaceID); err != nil {
		return err
	}
	if err := s.zoneRepo.DeleteDevice(ctx, tx, id); err != nil {
		return deviceError(err)
	}
	return deviceError(tx.Commit(ctx))
}

func (s *deviceService) lockDevice(ctx context.Context, db database.DB, id int64, target *int64) (*model.Device, error) {
	// Read without a device lock first: every writer locks places BEFORE devices.
	snapshot, err := s.zoneRepo.GetDeviceByID(ctx, db, id)
	if err != nil {
		return nil, deviceError(err)
	}
	placeIDs := []int64{snapshot.PlaceID}
	if target != nil && *target != snapshot.PlaceID {
		placeIDs = append(placeIDs, *target)
	}
	sort.Slice(placeIDs, func(i, j int) bool { return placeIDs[i] < placeIDs[j] })
	for _, placeID := range placeIDs {
		if _, err := s.zoneRepo.GetPlaceByIDForUpdate(ctx, db, placeID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				if placeID == snapshot.PlaceID {
					return nil, ErrDeviceStateConflict
				}
				return nil, ErrPlaceNotFound
			}
			return nil, deviceError(err)
		}
	}
	device, err := s.zoneRepo.GetDeviceByIDForUpdate(ctx, db, id)
	if err != nil {
		return nil, deviceError(err)
	}
	if device.PlaceID != snapshot.PlaceID {
		// Another request moved it while we waited. Acquiring an additional place
		// lock now would violate the order; return a retryable state conflict.
		return nil, ErrDeviceStateConflict
	}
	return device, nil
}

func (s *deviceService) requireEmptyDevicePlace(ctx context.Context, db database.DB, placeID int64) error {
	_, err := s.zoneRepo.GetDeviceByPlace(ctx, db, placeID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return deviceError(err)
	}
	return ErrDevicePlaceTaken
}

func (s *deviceService) requireIdleDevicePlace(ctx context.Context, db database.DB, placeID int64) error {
	usage, err := s.zoneRepo.GetPlaceUsage(ctx, db, placeID)
	if err != nil {
		return deviceError(err)
	}
	if usage.HasActiveSession || usage.HasUpcomingReservations {
		return ErrDeviceStateConflict
	}
	return nil
}

func hasDeviceChanges(input UpdateDeviceInput) bool {
	return input.PlaceID != nil || input.CPU != nil || input.GPU != nil || input.RamGB != nil || input.Status != nil ||
		input.InventoryCode != nil || input.InventoryCodeSet || input.StorageGB != nil || input.StorageGBSet ||
		input.OperatingSystem != nil || input.OperatingSystemSet
}

func applyDeviceUpdate(device *model.Device, input UpdateDeviceInput) error {
	if input.PlaceID != nil {
		device.PlaceID = *input.PlaceID
	}
	if input.CPU != nil {
		device.CPU = strings.TrimSpace(*input.CPU)
	}
	if input.GPU != nil {
		device.GPU = strings.TrimSpace(*input.GPU)
	}
	if input.RamGB != nil {
		device.RamGB = int16(*input.RamGB)
	}
	if input.Status != nil {
		device.Status = *input.Status
	}
	if input.InventoryCodeSet || input.InventoryCode != nil {
		device.InventoryCode = sql.NullString{}
		if input.InventoryCode != nil {
			device.InventoryCode = sql.NullString{String: *input.InventoryCode, Valid: true}
		}
	}
	if input.StorageGBSet || input.StorageGB != nil {
		device.StorageGB = sql.NullInt64{}
		if input.StorageGB != nil {
			device.StorageGB = sql.NullInt64{Int64: *input.StorageGB, Valid: true}
		}
	}
	if input.OperatingSystemSet || input.OperatingSystem != nil {
		device.OperatingSystem = sql.NullString{}
		if input.OperatingSystem != nil {
			device.OperatingSystem = sql.NullString{String: *input.OperatingSystem, Valid: true}
		}
	}
	return validateDevice(device)
}

func validateDevice(device *model.Device) error {
	if device.PlaceID <= 0 || device.RamGB <= 0 || !validDeviceStatus(device.Status) ||
		!validDeviceText(device.CPU, 120, true) || !validDeviceText(device.GPU, 120, true) {
		return ErrInvalidDeviceData
	}
	if (device.InventoryCode.Valid && !validDeviceText(device.InventoryCode.String, 60, false)) ||
		(device.OperatingSystem.Valid && !validDeviceText(device.OperatingSystem.String, 100, false)) ||
		(device.StorageGB.Valid && (device.StorageGB.Int64 < 1 || device.StorageGB.Int64 > 2147483647)) {
		return ErrInvalidDeviceData
	}
	return nil
}

func validDeviceText(value string, maximum int, required bool) bool {
	return (!required || value != "") && utf8.ValidString(value) &&
		utf8.RuneCountInString(value) <= maximum && !strings.ContainsRune(value, '\x00')
}

func validDeviceStatus(status string) bool {
	return status == "working" || status == "maintenance" || status == "retired"
}

func deviceError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrDeviceNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch {
		case pgErr.Code == "23505" && pgErr.ConstraintName == "devices_place_id_key":
			return ErrDevicePlaceTaken
		case pgErr.Code == "23505" && pgErr.ConstraintName == "devices_inventory_code_key":
			return ErrDeviceInventoryTaken
		case pgErr.Code == "23503" && pgErr.ConstraintName == "devices_place_id_fkey":
			return ErrPlaceNotFound
		case pgErr.Code == "23503" || pgErr.Code == "23001":
			return ErrDeviceHasRelations
		case pgErr.Code == "23514":
			return ErrInvalidDeviceData
		case pgErr.Code == "40001" || pgErr.Code == "40P01":
			return ErrDeviceStateConflict
		}
	}
	return err
}

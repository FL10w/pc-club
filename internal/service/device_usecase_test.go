package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type deviceUnitTx struct {
	pgx.Tx
	commits, rollbacks int
	commitErr          error
}

func (tx *deviceUnitTx) Commit(context.Context) error   { tx.commits++; return tx.commitErr }
func (tx *deviceUnitTx) Rollback(context.Context) error { tx.rollbacks++; return nil }

type deviceUnitDB struct {
	database.DB
	tx       *deviceUnitTx
	beginErr error
	begins   int
}

func (db *deviceUnitDB) Begin(context.Context) (pgx.Tx, error) {
	db.begins++
	return db.tx, db.beginErr
}

type deviceUnitRepo struct {
	repository.ZoneRepository
	place   func(database.DB, int64) (*model.Place, error)
	byPlace func(database.DB, int64) (*model.Device, error)
	create  func(database.DB, *model.Device) (int64, error)
	get     func(database.DB, int64) (*model.Device, error)
	lock    func(database.DB, int64) (*model.Device, error)
	list    func(database.DB, repository.DeviceFilter) ([]*model.Device, error)
	usage   func(database.DB, int64) (repository.PlaceUsage, error)
	update  func(database.DB, *model.Device) error
	delete  func(database.DB, int64) error
}

func (r *deviceUnitRepo) GetPlaceByIDForUpdate(_ context.Context, db database.DB, id int64) (*model.Place, error) {
	if r.place == nil {
		return &model.Place{PlaceID: id, Status: "retired"}, nil
	}
	return r.place(db, id)
}
func (r *deviceUnitRepo) GetDeviceByPlace(_ context.Context, db database.DB, id int64) (*model.Device, error) {
	if r.byPlace == nil {
		return nil, pgx.ErrNoRows
	}
	return r.byPlace(db, id)
}
func (r *deviceUnitRepo) CreateDevice(_ context.Context, db database.DB, d *model.Device) (int64, error) {
	return r.create(db, d)
}
func (r *deviceUnitRepo) GetDeviceByID(_ context.Context, db database.DB, id int64) (*model.Device, error) {
	if r.get == nil {
		d := deviceUnitModel()
		return &d, nil
	}
	return r.get(db, id)
}
func (r *deviceUnitRepo) GetDeviceByIDForUpdate(_ context.Context, db database.DB, id int64) (*model.Device, error) {
	if r.lock == nil {
		d := deviceUnitModel()
		return &d, nil
	}
	return r.lock(db, id)
}
func (r *deviceUnitRepo) ListDevices(_ context.Context, db database.DB, filter repository.DeviceFilter) ([]*model.Device, error) {
	return r.list(db, filter)
}
func (r *deviceUnitRepo) GetPlaceUsage(_ context.Context, db database.DB, id int64) (repository.PlaceUsage, error) {
	if r.usage == nil {
		return repository.PlaceUsage{}, nil
	}
	return r.usage(db, id)
}
func (r *deviceUnitRepo) UpdateDevice(_ context.Context, db database.DB, d *model.Device) error {
	return r.update(db, d)
}
func (r *deviceUnitRepo) DeleteDevice(_ context.Context, db database.DB, id int64) error {
	return r.delete(db, id)
}

func deviceText(value string) *string { return &value }
func deviceID(value int64) *int64     { return &value }
func deviceRAM(value int) *int        { return &value }

func deviceUnitModel() model.Device {
	created := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	return model.Device{DeviceID: 40, PlaceID: 7, CPU: "CPU", GPU: "GPU", RamGB: 16,
		InventoryCode: sql.NullString{String: "PC-40", Valid: true}, StorageGB: sql.NullInt64{Int64: 512, Valid: true},
		OperatingSystem: sql.NullString{String: "Linux", Valid: true}, Status: "working", CreatedAt: created,
		UpdatedAt: sql.NullTime{Time: created, Valid: true}}
}

func deviceUnitInput() CreateDeviceInput {
	return CreateDeviceInput{PlaceID: 7, CPU: "CPU", GPU: "GPU", RamGB: 16}
}

func TestDeviceCreateDefaultsNullsAndInactivePlace(t *testing.T) {
	for _, status := range []*string{nil, deviceText("working"), deviceText("maintenance"), deviceText("retired")} {
		db := &deviceUnitDB{tx: &deviceUnitTx{}}
		wantStatus := "working"
		if status != nil {
			wantStatus = *status
		}
		events := []string{}
		repo := &deviceUnitRepo{
			place: func(got database.DB, id int64) (*model.Place, error) {
				if got != db.tx || id != 7 {
					t.Fatalf("place lock outside transaction/wrong ID")
				}
				events = append(events, "place")
				return &model.Place{PlaceID: id, Status: "retired"}, nil
			},
			byPlace: func(got database.DB, id int64) (*model.Device, error) {
				if got != db.tx || id != 7 {
					t.Fatal("occupancy check outside transaction")
				}
				events = append(events, "occupancy")
				return nil, pgx.ErrNoRows
			},
			create: func(got database.DB, d *model.Device) (int64, error) {
				if got != db.tx || d.PlaceID != 7 || d.CPU != "CPU" || d.GPU != "GPU" || d.RamGB != 16 || d.Status != wantStatus || d.InventoryCode.Valid || d.StorageGB.Valid || d.OperatingSystem.Valid {
					t.Fatalf("incorrect device: %+v", d)
				}
				events = append(events, "create")
				d.CreatedAt = time.Now().UTC()
				d.UpdatedAt = sql.NullTime{Time: d.CreatedAt, Valid: true}
				return 40, nil
			},
		}
		input := deviceUnitInput()
		input.CPU, input.GPU, input.Status = " CPU ", " GPU ", status
		got, err := NewDeviceUseCase(repo).CreateDevice(context.Background(), db, input)
		if err != nil || got == nil || got.DeviceID != 40 || got.CreatedAt.IsZero() || !got.UpdatedAt.Valid || db.tx.commits != 1 || !reflect.DeepEqual(events, []string{"place", "occupancy", "create"}) {
			t.Fatalf("created=%+v error=%v events=%v commits=%d", got, err, events, db.tx.commits)
		}
	}
}

func TestDeviceCreateValidatesTextAndIntegerBounds(t *testing.T) {
	for _, change := range []func(*CreateDeviceInput){
		func(i *CreateDeviceInput) { i.PlaceID = 0 }, func(i *CreateDeviceInput) { i.PlaceID = -1 },
		func(i *CreateDeviceInput) { i.CPU = " " }, func(i *CreateDeviceInput) { i.GPU = "" },
		func(i *CreateDeviceInput) { i.CPU = strings.Repeat("я", 121) }, func(i *CreateDeviceInput) { i.GPU = "gpu\x00" },
		func(i *CreateDeviceInput) { i.CPU = string([]byte{0xff}) },
		func(i *CreateDeviceInput) { i.RamGB = 0 }, func(i *CreateDeviceInput) { i.RamGB = -1 }, func(i *CreateDeviceInput) { i.RamGB = 32768 },
		func(i *CreateDeviceInput) { i.StorageGB = deviceID(0) }, func(i *CreateDeviceInput) { i.StorageGB = deviceID(-1) }, func(i *CreateDeviceInput) { i.StorageGB = deviceID(2147483648) },
		func(i *CreateDeviceInput) { i.InventoryCode = deviceText(strings.Repeat("я", 61)) },
		func(i *CreateDeviceInput) { i.OperatingSystem = deviceText(strings.Repeat("я", 101)) },
		func(i *CreateDeviceInput) { i.InventoryCode = deviceText("bad\x00code") }, func(i *CreateDeviceInput) { i.OperatingSystem = deviceText(string([]byte{0xff})) },
		func(i *CreateDeviceInput) { i.Status = deviceText("") }, func(i *CreateDeviceInput) { i.Status = deviceText("active") },
	} {
		input := deviceUnitInput()
		change(&input)
		if _, err := NewDeviceUseCase(&deviceUnitRepo{}).CreateDevice(context.Background(), nil, input); !errors.Is(err, ErrInvalidDeviceData) {
			t.Fatalf("input=%+v err=%v", input, err)
		}
	}
	db := &deviceUnitDB{tx: &deviceUnitTx{}}
	input := deviceUnitInput()
	input.CPU, input.GPU, input.RamGB = " "+strings.Repeat("я", 120)+" ", strings.Repeat("ю", 120), 32767
	input.StorageGB, input.InventoryCode, input.OperatingSystem = deviceID(2147483647), deviceText(""), deviceText("")
	repo := &deviceUnitRepo{create: func(_ database.DB, d *model.Device) (int64, error) {
		if d.RamGB != 32767 || !d.StorageGB.Valid || d.StorageGB.Int64 != 2147483647 || !d.InventoryCode.Valid || d.InventoryCode.String != "" || !d.OperatingSystem.Valid {
			t.Fatalf("valid limits lost: %+v", d)
		}
		return 40, nil
	}}
	if _, err := NewDeviceUseCase(repo).CreateDevice(context.Background(), db, input); err != nil {
		t.Fatal(err)
	}
}

func TestDeviceGetListPaginationAndFilters(t *testing.T) {
	filter := DeviceFilter{Limit: 2, Offset: 4, PlaceID: deviceID(7), Status: deviceText("working")}
	repo := &deviceUnitRepo{list: func(_ database.DB, got repository.DeviceFilter) ([]*model.Device, error) {
		if got.Limit != 2 || got.Offset != 4 || got.PlaceID == nil || *got.PlaceID != 7 || got.Status == nil || *got.Status != "working" {
			t.Fatalf("wrong filter: %+v", got)
		}
		d := deviceUnitModel()
		return []*model.Device{&d}, nil
	}}
	svc := NewDeviceUseCase(repo)
	got, err := svc.GetDevice(context.Background(), nil, 40)
	if err != nil || got.DeviceID != 40 || got.Status != "working" {
		t.Fatalf("get=%+v %v", got, err)
	}
	page, err := svc.ListDevices(context.Background(), nil, filter)
	if err != nil || len(page) != 1 || page[0].DeviceID != 40 {
		t.Fatalf("list=%+v %v", page, err)
	}
	repo.list = func(database.DB, repository.DeviceFilter) ([]*model.Device, error) { return nil, nil }
	page, err = svc.ListDevices(context.Background(), nil, filter)
	if err != nil || page == nil || len(page) != 0 {
		t.Fatalf("empty=%#v %v", page, err)
	}
	for _, id := range []int64{0, -1} {
		if _, err := svc.GetDevice(context.Background(), nil, id); !errors.Is(err, ErrInvalidDeviceID) {
			t.Fatal(err)
		}
		if _, err := svc.UpdateDevice(context.Background(), nil, id, UpdateDeviceInput{CPU: deviceText("new")}); !errors.Is(err, ErrInvalidDeviceID) {
			t.Fatal(err)
		}
		if err := svc.DeleteDevice(context.Background(), nil, id); !errors.Is(err, ErrInvalidDeviceID) {
			t.Fatal(err)
		}
	}
	for _, filter := range []DeviceFilter{{}, {Limit: 101}, {Limit: 50, Offset: -1}} {
		if _, err := svc.ListDevices(context.Background(), nil, filter); !errors.Is(err, ErrInvalidPagination) {
			t.Fatalf("pagination %+v: %v", filter, err)
		}
	}
	for _, filter := range []DeviceFilter{{Limit: 50, PlaceID: deviceID(0)}, {Limit: 50, Status: deviceText("")}, {Limit: 50, Status: deviceText("active")}} {
		if _, err := svc.ListDevices(context.Background(), nil, filter); !errors.Is(err, ErrInvalidDeviceFilter) {
			t.Fatalf("filter %+v: %v", filter, err)
		}
	}
	if _, err := svc.UpdateDevice(context.Background(), nil, 40, UpdateDeviceInput{}); !errors.Is(err, ErrInvalidDeviceData) {
		t.Fatalf("empty patch: %v", err)
	}
}

func TestDevicePatchPreservesFieldsAndClearsExplicitNulls(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input UpdateDeviceInput
		check func(*model.Device) bool
	}{
		{"specifications", UpdateDeviceInput{GPU: deviceText(" New GPU "), RamGB: deviceRAM(64)}, func(d *model.Device) bool {
			return d.GPU == "New GPU" && d.RamGB == 64 && d.CPU == "CPU" && d.InventoryCode.String == "PC-40" && d.StorageGB.Int64 == 512 && d.OperatingSystem.String == "Linux"
		}},
		{"nulls", UpdateDeviceInput{InventoryCodeSet: true, StorageGBSet: true, OperatingSystemSet: true}, func(d *model.Device) bool {
			return !d.InventoryCode.Valid && !d.StorageGB.Valid && !d.OperatingSystem.Valid && d.CPU == "CPU" && d.RamGB == 16
		}},
		{"empty strings", UpdateDeviceInput{InventoryCode: deviceText(""), OperatingSystem: deviceText("")}, func(d *model.Device) bool {
			return d.InventoryCode.Valid && d.InventoryCode.String == "" && d.OperatingSystem.Valid && d.OperatingSystem.String == "" && d.StorageGB.Int64 == 512
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := &deviceUnitDB{tx: &deviceUnitTx{}}
			events := []string{}
			repo := &deviceUnitRepo{
				get: func(got database.DB, id int64) (*model.Device, error) {
					if got != db.tx {
						t.Fatal("snapshot outside TX")
					}
					events = append(events, "snapshot")
					d := deviceUnitModel()
					return &d, nil
				},
				place: func(got database.DB, id int64) (*model.Place, error) {
					if got != db.tx || id != 7 {
						t.Fatal("wrong place lock")
					}
					events = append(events, "place")
					return &model.Place{PlaceID: id}, nil
				},
				lock: func(got database.DB, id int64) (*model.Device, error) {
					if got != db.tx || id != 40 {
						t.Fatal("wrong device lock")
					}
					events = append(events, "device")
					d := deviceUnitModel()
					return &d, nil
				},
				update: func(got database.DB, d *model.Device) error {
					if got != db.tx || !tc.check(d) || d.Status != "working" || d.PlaceID != 7 {
						t.Fatalf("incorrect partial patch %+v", d)
					}
					events = append(events, "update")
					d.UpdatedAt.Time = d.UpdatedAt.Time.Add(time.Second)
					return nil
				},
			}
			got, err := NewDeviceUseCase(repo).UpdateDevice(context.Background(), db, 40, tc.input)
			if err != nil || got == nil || !tc.check(got) || db.tx.commits != 1 || !reflect.DeepEqual(events, []string{"snapshot", "place", "device", "update"}) {
				t.Fatalf("got=%+v error=%v events=%v", got, err, events)
			}
		})
	}
}

func TestDeviceMovesLockPlacesInAscendingOrderBeforeDevice(t *testing.T) {
	db := &deviceUnitDB{tx: &deviceUnitTx{}}
	events := []string{}
	repo := &deviceUnitRepo{
		get: func(database.DB, int64) (*model.Device, error) {
			d := deviceUnitModel()
			d.PlaceID = 10
			return &d, nil
		},
		place: func(got database.DB, id int64) (*model.Place, error) {
			if got != db.tx {
				t.Fatal("place outside TX")
			}
			events = append(events, fmt.Sprintf("place:%d", id))
			return &model.Place{PlaceID: id}, nil
		},
		lock: func(database.DB, int64) (*model.Device, error) {
			events = append(events, "device")
			d := deviceUnitModel()
			d.PlaceID = 10
			return &d, nil
		},
		usage: func(_ database.DB, id int64) (repository.PlaceUsage, error) {
			if id != 10 {
				t.Fatal("must check source place")
			}
			events = append(events, "usage")
			return repository.PlaceUsage{HasHistory: true}, nil
		},
		byPlace: func(_ database.DB, id int64) (*model.Device, error) {
			if id != 3 {
				t.Fatal("must check target")
			}
			events = append(events, "target")
			return nil, pgx.ErrNoRows
		},
		update: func(_ database.DB, d *model.Device) error {
			if d.PlaceID != 3 {
				t.Fatalf("target not applied: %+v", d)
			}
			events = append(events, "update")
			return nil
		},
	}
	got, err := NewDeviceUseCase(repo).UpdateDevice(context.Background(), db, 40, UpdateDeviceInput{PlaceID: deviceID(3)})
	if err != nil || got.PlaceID != 3 || db.tx.commits != 1 || len(events) != 6 || !reflect.DeepEqual(events[:3], []string{"place:3", "place:10", "device"}) {
		t.Fatalf("move=%+v %v events=%v", got, err, events)
	}
}

func TestDeviceUsageConflictsAndConcurrentMovesRollBack(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		usage                     repository.PlaceUsage
		input                     UpdateDeviceInput
		stale, deleting, occupied bool
		want                      error
	}{
		{"active maintenance", repository.PlaceUsage{HasActiveSession: true}, UpdateDeviceInput{Status: deviceText("maintenance")}, false, false, false, ErrDeviceStateConflict},
		{"booking retirement", repository.PlaceUsage{HasUpcomingReservations: true}, UpdateDeviceInput{Status: deviceText("retired")}, false, false, false, ErrDeviceStateConflict},
		{"active move", repository.PlaceUsage{HasActiveSession: true}, UpdateDeviceInput{PlaceID: deviceID(8)}, false, false, false, ErrDeviceStateConflict},
		{"booking delete", repository.PlaceUsage{HasUpcomingReservations: true}, UpdateDeviceInput{}, false, true, false, ErrDeviceStateConflict},
		{"active delete", repository.PlaceUsage{HasActiveSession: true}, UpdateDeviceInput{}, false, true, false, ErrDeviceStateConflict},
		{"stale move", repository.PlaceUsage{}, UpdateDeviceInput{CPU: deviceText("new")}, true, false, false, ErrDeviceStateConflict},
		{"stale delete", repository.PlaceUsage{}, UpdateDeviceInput{}, true, true, false, ErrDeviceStateConflict},
		{"occupied target", repository.PlaceUsage{}, UpdateDeviceInput{PlaceID: deviceID(8)}, false, false, true, ErrDevicePlaceTaken},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := &deviceUnitDB{tx: &deviceUnitTx{}}
			repo := &deviceUnitRepo{lock: func(database.DB, int64) (*model.Device, error) {
				d := deviceUnitModel()
				if tc.stale {
					d.PlaceID = 9
				}
				return &d, nil
			}, usage: func(database.DB, int64) (repository.PlaceUsage, error) { return tc.usage, nil }}
			if tc.occupied {
				repo.byPlace = func(database.DB, int64) (*model.Device, error) { return &model.Device{DeviceID: 99}, nil }
			}
			svc := NewDeviceUseCase(repo)
			var err error
			if tc.deleting {
				err = svc.DeleteDevice(context.Background(), db, 40)
			} else {
				_, err = svc.UpdateDevice(context.Background(), db, 40, tc.input)
			}
			if !errors.Is(err, tc.want) || db.tx.commits != 0 || db.tx.rollbacks == 0 {
				t.Fatalf("err=%v commits=%d rollbacks=%d", err, db.tx.commits, db.tx.rollbacks)
			}
		})
	}
}

func TestDeviceHistoricalUsageAllowsMaintenanceMoveAndDelete(t *testing.T) {
	for _, operation := range []string{"maintenance", "move", "delete", "restore"} {
		db := &deviceUnitDB{tx: &deviceUnitTx{}}
		repo := &deviceUnitRepo{usage: func(database.DB, int64) (repository.PlaceUsage, error) {
			return repository.PlaceUsage{HasHistory: true}, nil
		}, update: func(database.DB, *model.Device) error { return nil }, delete: func(database.DB, int64) error { return nil }}
		svc := NewDeviceUseCase(repo)
		var err error
		switch operation {
		case "maintenance":
			_, err = svc.UpdateDevice(context.Background(), db, 40, UpdateDeviceInput{Status: deviceText("maintenance")})
		case "move":
			_, err = svc.UpdateDevice(context.Background(), db, 40, UpdateDeviceInput{PlaceID: deviceID(8)})
		case "delete":
			err = svc.DeleteDevice(context.Background(), db, 40)
		case "restore":
			repo.lock = func(database.DB, int64) (*model.Device, error) {
				d := deviceUnitModel()
				d.Status = "maintenance"
				return &d, nil
			}
			_, err = svc.UpdateDevice(context.Background(), db, 40, UpdateDeviceInput{Status: deviceText("working")})
		}
		if err != nil || db.tx.commits != 1 {
			t.Fatalf("%s: err=%v commits=%d", operation, err, db.tx.commits)
		}
	}
}

func TestDeviceExpectedDatabaseErrorsAndFailedWritesRollBack(t *testing.T) {
	for _, tc := range []struct{ err, want error }{
		{&pgconn.PgError{Code: "23505", ConstraintName: "devices_place_id_key"}, ErrDevicePlaceTaken},
		{&pgconn.PgError{Code: "23505", ConstraintName: "devices_inventory_code_key"}, ErrDeviceInventoryTaken},
		{&pgconn.PgError{Code: "23503", ConstraintName: "devices_place_id_fkey"}, ErrPlaceNotFound},
		{&pgconn.PgError{Code: "23514"}, ErrInvalidDeviceData},
		{&pgconn.PgError{Code: "40001"}, ErrDeviceStateConflict},
		{&pgconn.PgError{Code: "40P01"}, ErrDeviceStateConflict},
	} {
		db := &deviceUnitDB{tx: &deviceUnitTx{}}
		repo := &deviceUnitRepo{create: func(database.DB, *model.Device) (int64, error) { return 0, tc.err }}
		if _, err := NewDeviceUseCase(repo).CreateDevice(context.Background(), db, deviceUnitInput()); !errors.Is(err, tc.want) || db.tx.commits != 0 || db.tx.rollbacks == 0 {
			t.Fatalf("err=%v want=%v", err, tc.want)
		}
	}
	for _, stage := range []string{"begin", "snapshot", "place", "lock", "usage", "occupancy", "write", "commit", "invalid"} {
		t.Run(stage, func(t *testing.T) {
			failure := errors.New("storage unavailable")
			db := &deviceUnitDB{tx: &deviceUnitTx{}}
			if stage == "begin" {
				db.beginErr = failure
			}
			if stage == "commit" {
				db.tx.commitErr = failure
			}
			repo := &deviceUnitRepo{
				get: func(database.DB, int64) (*model.Device, error) {
					if stage == "snapshot" {
						return nil, failure
					}
					d := deviceUnitModel()
					return &d, nil
				},
				place: func(_ database.DB, id int64) (*model.Place, error) {
					if stage == "place" {
						return nil, failure
					}
					return &model.Place{PlaceID: id}, nil
				},
				lock: func(database.DB, int64) (*model.Device, error) {
					if stage == "lock" {
						return nil, failure
					}
					d := deviceUnitModel()
					return &d, nil
				},
				usage: func(database.DB, int64) (repository.PlaceUsage, error) {
					if stage == "usage" {
						return repository.PlaceUsage{}, failure
					}
					return repository.PlaceUsage{}, nil
				},
				byPlace: func(database.DB, int64) (*model.Device, error) {
					if stage == "occupancy" {
						return nil, failure
					}
					return nil, pgx.ErrNoRows
				},
				update: func(database.DB, *model.Device) error {
					if stage == "write" {
						return failure
					}
					return nil
				},
			}
			input := UpdateDeviceInput{PlaceID: deviceID(8)}
			want := failure
			if stage == "invalid" {
				input.GPU = deviceText("")
				want = ErrInvalidDeviceData
			}
			_, err := NewDeviceUseCase(repo).UpdateDevice(context.Background(), db, 40, input)
			if !errors.Is(err, want) || (stage != "begin" && db.tx.rollbacks == 0) || (stage != "commit" && db.tx.commits != 0) {
				t.Fatalf("stage %s: err=%v want=%v commits=%d rollbacks=%d", stage, err, want, db.tx.commits, db.tx.rollbacks)
			}
		})
	}
	repo := &deviceUnitRepo{get: func(database.DB, int64) (*model.Device, error) { return nil, pgx.ErrNoRows }}
	if _, err := NewDeviceUseCase(repo).GetDevice(context.Background(), nil, 40); !errors.Is(err, ErrDeviceNotFound) {
		t.Fatal(err)
	}
	db := &deviceUnitDB{tx: &deviceUnitTx{}}
	if err := NewDeviceUseCase(repo).DeleteDevice(context.Background(), db, 40); !errors.Is(err, ErrDeviceNotFound) {
		t.Fatal(err)
	}
	repo = &deviceUnitRepo{place: func(database.DB, int64) (*model.Place, error) { return nil, pgx.ErrNoRows }}
	if _, err := NewDeviceUseCase(repo).CreateDevice(context.Background(), &deviceUnitDB{tx: &deviceUnitTx{}}, deviceUnitInput()); !errors.Is(err, ErrPlaceNotFound) {
		t.Fatalf("missing place: %v", err)
	}
	repo = &deviceUnitRepo{byPlace: func(database.DB, int64) (*model.Device, error) { return &model.Device{DeviceID: 99}, nil }}
	if _, err := NewDeviceUseCase(repo).CreateDevice(context.Background(), &deviceUnitDB{tx: &deviceUnitTx{}}, deviceUnitInput()); !errors.Is(err, ErrDevicePlaceTaken) {
		t.Fatalf("occupied place: %v", err)
	}
}

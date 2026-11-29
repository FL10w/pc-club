//go:build integration

package service_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"strings"
	"testing"
	"time"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/repository"
	"myproject/internal/service"
	"myproject/tests/testdb"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Each fixture owns a disposable database; never install into the supplied admin database.
type sessionPGFixture struct {
	t       *testing.T
	ctx     context.Context
	pool    *pgxpool.Pool
	db      database.DB
	svc     *service.SessionService
	balance *service.BalanceService
	userID  int64
	zoneID  int64
	places  []int64
	tariff  int64
}

func newSessionPGFixture(t *testing.T, price, initialBalance string) *sessionPGFixture {
	t.Helper()
	url := os.Getenv("TEST_POSTGRES_URL")
	if url == "" {
		t.Skip("set TEST_POSTGRES_URL to a PostgreSQL admin connection with CREATEDB; each test uses a new isolated database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	admin, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close(context.Background()) })
	var random [12]byte
	if _, err := rand.Read(random[:]); err != nil {
		t.Fatal(err)
	}
	name := "pcclub_b04_" + hex.EncodeToString(random[:])
	quoted := pgx.Identifier{name}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+quoted); err != nil {
		t.Fatal(err)
	}
	var pool *pgxpool.Pool
	t.Cleanup(func() {
		if pool != nil {
			pool.Close()
		}
		// Never use a supplied database name in this destructive command.
		if !strings.HasPrefix(name, "pcclub_b04_") || len(name) != len("pcclub_b04_")+24 {
			t.Error("refusing to drop a database without the generated test name")
			return
		}
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cleanupCancel()
		if _, err := admin.Exec(cleanupCtx, "DROP DATABASE "+quoted+" WITH (FORCE)"); err != nil {
			t.Errorf("drop isolated test database: %v", err)
		}
	})
	config, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.Database = name
	config.ConnConfig.RuntimeParams["statement_timeout"] = "15000"
	config.MaxConns = 16
	pool, err = pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.AcquireFunc(ctx, func(conn *pgxpool.Conn) error {
		testdb.Install(t, ctx, conn.Conn())
		return nil
	}); err != nil {
		t.Fatalf("acquire connection for schema installation: %v", err)
	}
	users := repository.NewUserRepository()
	payments := repository.NewMoneyRepository()

	f := &sessionPGFixture{
		t: t, ctx: ctx, pool: pool, db: database.New(pool),
		svc: service.NewSessionService(repository.NewSessionRepository(), users,
			repository.NewTariffRepository(), repository.NewZoneRepository(), payments),
		balance: service.NewBalanceService(users, payments),
	}
	f.userID = f.insertID("INSERT INTO users(username,email,password_hash) VALUES ('b04','b04@example.test','unused') RETURNING user_id")
	f.zoneID = f.insertID("INSERT INTO zones(name) VALUES ('B04 zone') RETURNING zone_id")
	for i := 1; i <= 10; i++ {
		id := f.insertID("INSERT INTO places(zone_id,place_number) VALUES ($1,$2) RETURNING place_id", f.zoneID, i)
		f.places = append(f.places, id)
		f.exec("INSERT INTO devices(place_id,cpu,gpu,ram_gb) VALUES ($1,'test cpu','test gpu',16)", id)
	}
	f.tariff = f.insertID("INSERT INTO tariffs(zone_id,name,duration_minutes,price) VALUES ($1,'B04 hourly',60,$2) RETURNING tariff_id", f.zoneID, price)
	if initialBalance != "0" && initialBalance != "0.00" {
		if _, err := f.balance.TopUp(ctx, f.db, f.userID, initialBalance, "card", "fixture-funding"); err != nil {
			t.Fatalf("initial funding through B03: %v", err)
		}
	}
	return f
}

func (f *sessionPGFixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.pool.Exec(f.ctx, query, args...); err != nil {
		f.t.Fatal(err)
	}
}

func (f *sessionPGFixture) insertID(query string, args ...any) int64 {
	f.t.Helper()
	var id int64
	if err := f.pool.QueryRow(f.ctx, query, args...).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	return id
}

func (f *sessionPGFixture) start(method, discount string, place int) (*model.Session, error) {
	return f.svc.StartSession(f.ctx, f.db, f.userID, f.places[place], f.tariff, 60, discount, method)
}

func newFixtureUser(t *testing.T, f *sessionPGFixture, suffix string) int64 {
	t.Helper()
	return f.insertID("INSERT INTO users(username,email,password_hash) VALUES ($1,$2,'unused') RETURNING user_id", "a07-"+suffix, "a07-"+suffix+"@example.test")
}

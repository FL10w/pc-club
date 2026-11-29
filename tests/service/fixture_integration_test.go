//go:build integration

package service_test

import (
	"context"

	"testing"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/repository"
	"myproject/internal/service"
	"myproject/tests/testdb"

	"github.com/jackc/pgx/v5/pgxpool"
)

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
	ctx, dsn := testdb.New(t)
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.RuntimeParams["statement_timeout"] = "15000"
	config.MaxConns = 16
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	users := repository.NewUserRepository()
	payments := repository.NewMoneyRepository()

	f := &sessionPGFixture{
		t: t, ctx: ctx, pool: pool, db: pool,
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

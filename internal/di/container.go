package di

import (
	"context"
	"fmt"

	"myproject/internal/config"
	"myproject/internal/database"
	"myproject/internal/repository"
	"myproject/internal/service"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Container holds all application components.
type Container struct {
	Config         *config.Config
	DB             database.DB
	Pool           *pgxpool.Pool
	UserRepo       repository.UserRepository
	AuditRepo      repository.AuditRepository
	AuditUseCase   service.AuditUseCase
	ZoneRepo       repository.ZoneRepository
	ZoneUseCase    service.ZoneUseCase
	PlaceUseCase   service.PlaceUseCase
	DeviceUseCase  service.DeviceUseCase
	TariffRepo     repository.TariffRepository
	TariffUseCase  service.TariffUseCase
	DiscountUseCase service.DiscountUseCase
	SessionRepo    repository.SessionRepository
	MoneyRepo      repository.MoneyRepository
	UserUseCase    service.UserUseCase
	BalanceUseCase service.BalanceUseCase
	ProductUseCase service.ProductUseCase
	OrderUseCase   service.OrderUseCase
	SessionUseCase service.SessionUseCase
}

// NewContainer builds the full application dependency graph.
func NewContainer(ctx context.Context, cfg *config.Config) (*Container, error) {
	ctx, cancel := context.WithTimeout(ctx, database.StartupTimeout)
	defer cancel()
	pool, err := database.NewPool(ctx, cfg.PostgresURL)
	if err != nil {
		return nil, err
	}

	userRepo := repository.NewUserRepository()
	tariffRepo := repository.NewTariffRepository()
	sessionRepo := repository.NewSessionRepository()
	zoneRepo := repository.NewZoneRepository()
	moneyRepo := repository.NewMoneyRepository()
	auditRepo := repository.NewAuditRepository()
	db := database.New(pool)
	if err := auditRepo.VerifyFinancialAudit(ctx, db); err != nil {
		pool.Close()
		return nil, fmt.Errorf("financial audit is not ready: %w", err)
	}

	return &Container{
		Config:         cfg,
		DB:             db,
		Pool:           pool,
		UserRepo:       userRepo,
		AuditRepo:      auditRepo,
		AuditUseCase:   service.NewAuditUseCase(auditRepo),
		ZoneRepo:       zoneRepo,
		ZoneUseCase:    service.NewZoneUseCase(zoneRepo),
		PlaceUseCase:   service.NewPlaceUseCase(zoneRepo),
		DeviceUseCase:  service.NewDeviceUseCase(zoneRepo),
		TariffRepo:     tariffRepo,
		TariffUseCase:  service.NewTariffUseCase(tariffRepo,zoneRepo),
		DiscountUseCase: service.NewDiscountUseCase(tariffRepo,zoneRepo),
		SessionRepo:    sessionRepo,
		MoneyRepo:      moneyRepo,
		UserUseCase:    service.NewUserUseCase(userRepo, auditRepo, cfg.BcryptCost),
		BalanceUseCase: service.NewBalanceUseCase(userRepo, moneyRepo, auditRepo),
		ProductUseCase: service.NewProductUseCase(moneyRepo),
		OrderUseCase:   service.NewOrderUseCase(userRepo, moneyRepo, auditRepo),
		SessionUseCase: service.NewSessionUseCase(sessionRepo, userRepo, tariffRepo, zoneRepo, moneyRepo, auditRepo),
	}, nil
}

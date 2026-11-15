package di

import (
	"context"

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
	TariffRepo     repository.TariffRepository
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

	return &Container{
		Config:         cfg,
		DB:             database.New(pool),
		Pool:           pool,
		UserRepo:       userRepo,
		AuditRepo:      auditRepo,
		AuditUseCase:   service.NewAuditUseCase(auditRepo),
		ZoneRepo:       zoneRepo,
		TariffRepo:     tariffRepo,
		SessionRepo:    sessionRepo,
		MoneyRepo:      moneyRepo,
		UserUseCase:    service.NewUserUseCase(userRepo, auditRepo, cfg.BcryptCost),
		BalanceUseCase: service.NewBalanceUseCase(userRepo, moneyRepo, auditRepo),
		ProductUseCase: service.NewProductUseCase(moneyRepo),
		OrderUseCase:   service.NewOrderUseCase(userRepo, moneyRepo, auditRepo),
		SessionUseCase: service.NewSessionUseCase(sessionRepo, userRepo, tariffRepo, zoneRepo, moneyRepo, auditRepo),
	}, nil
}

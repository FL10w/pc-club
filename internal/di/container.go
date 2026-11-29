package di

import (
	"context"
	"fmt"
	"time"

	"myproject/internal/config"
	"myproject/internal/database"
	"myproject/internal/repository"
	"myproject/internal/service"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Container holds all application components.
type Container struct {
	Config       *config.Config
	DB           database.DB
	Pool         *pgxpool.Pool
	Zones        *service.ZoneService
	Places       *service.PlaceService
	Devices      *service.DeviceService
	Tariffs      *service.TariffService
	Discounts    *service.DiscountService
	Availability *service.AvailabilityService
	Reservations service.ReservationUseCase
	Users        *service.UserService
	Balance      *service.BalanceService
	Products     *service.ProductService
	Orders       *service.OrderService
	Sessions     *service.SessionService
	Reports      *service.ReportService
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
	availabilityRepo := repository.NewAvailabilityRepository()
	reservationRepo := repository.NewReservationRepository(sessionRepo)
	reportRepo := repository.NewReportRepository()
	db := database.New(pool)
	if err := auditRepo.VerifyFinancialAudit(ctx, db); err != nil {
		pool.Close()
		return nil, fmt.Errorf("financial audit is not ready: %w", err)
	}
	if err := auditRepo.VerifyRowAudit(ctx, db); err != nil {
		pool.Close()
		return nil, fmt.Errorf("row audit is not ready: %w", err)
	}

	return &Container{
		Reports:      service.NewReportService(reportRepo),
		Config:       cfg,
		DB:           db,
		Pool:         pool,
		Zones:        service.NewZoneService(zoneRepo),
		Places:       service.NewPlaceService(zoneRepo),
		Devices:      service.NewDeviceService(zoneRepo),
		Tariffs:      service.NewTariffService(tariffRepo, zoneRepo),
		Discounts:    service.NewDiscountService(tariffRepo, zoneRepo),
		Availability: service.NewAvailabilityService(availabilityRepo, zoneRepo, time.Now),
		Reservations: service.NewReservationUseCase(reservationRepo, userRepo, zoneRepo, time.Now),
		Users:        service.NewUserService(userRepo, cfg.BcryptCost),
		Balance:      service.NewBalanceService(userRepo, moneyRepo),
		Products:     service.NewProductService(moneyRepo),
		Orders:       service.NewOrderService(userRepo, moneyRepo),
		Sessions:     service.NewSessionService(sessionRepo, userRepo, tariffRepo, zoneRepo, moneyRepo),
	}, nil
}

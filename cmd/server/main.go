package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"myproject/internal/config"
	"myproject/internal/di"
)

type loginReq struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func main() {
	ctx := context.Background()
	cfg := config.MustLoad()
	container, err := di.NewContainer(ctx, cfg)
	if err != nil {
		log.Fatalf("failed to initialize container: %v", err)
	}

	mux := newServerMux(container)

	server := &http.Server{
		Addr:         cfg.ServerAddr,
		Handler:      mux,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
	}

	go func() {
		log.Printf("server listening on %s", cfg.ServerAddr)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("server error: %v", err)
		}
	}()

	// Graceful shutdown.
	shutdown := make(chan os.Signal, 1)
	signal.Notify(shutdown, os.Interrupt, syscall.SIGTERM)
	<-shutdown

	log.Println("shutting down gracefully")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		log.Fatalf("shutdown error: %v", err)
	}
	container.Pool.Close()
}

// Use the production route registration in HTTP integration tests as well.
func newServerMux(container *di.Container) *http.ServeMux {
	mux := http.NewServeMux()
	registerUserRoutes(mux, container)
	registerZoneRoutes(mux, container)
	registerPlaceRoutes(mux, container)
	registerAvailabilityRoutes(mux, container)
	registerReservationRoutes(mux, container)
	registerDeviceRoutes(mux, container)
	registerTariffRoutes(mux, container)
	registerDiscountRoutes(mux, container)
	registerProductRoutes(mux, container)
	registerOrderRoutes(mux, container)
	registerAuditRoutes(mux, container)
	registerDocsRoutes(mux)
	registerSessionRoutes(mux, container)
	mux.HandleFunc("/health", healthHandler)
	return mux
}

func healthHandler(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("ok"))
}

package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"myproject/internal/config"
	"myproject/internal/di"
	"myproject/internal/service"
)

type startSessionReq struct {
	UserID          int64  `json:"user_id"`
	PlaceID         int64  `json:"place_id"`
	TariffID        int64  `json:"tariff_id"`
	DurationMinutes int    `json:"duration_minutes"`
	DiscountCode    string `json:"discount_code"`
	PaymentMethod   string `json:"payment_method"`
}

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
	registerDeviceRoutes(mux, container)
	registerTariffRoutes(mux, container)
	registerDiscountRoutes(mux, container)
	registerProductRoutes(mux, container)
	registerOrderRoutes(mux, container)
	registerAuditRoutes(mux, container)
	registerDocsRoutes(mux)
	mux.HandleFunc("/api/sessions", handleSession(container))
	mux.HandleFunc("/health", healthHandler)
	return mux
}

func handleSession(c *di.Container) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req startSessionReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		sess, err := c.SessionUseCase.StartSession(r.Context(), c.DB, req.UserID, req.PlaceID, req.TariffID, req.DurationMinutes, req.DiscountCode, req.PaymentMethod)
		if err != nil {
			switch {
			case errors.Is(err, service.ErrInvalidUserID), errors.Is(err, service.ErrInvalidSessionInput):
				http.Error(w, err.Error(), http.StatusBadRequest)
			case errors.Is(err, service.ErrUserNotFound), errors.Is(err, service.ErrTariffNotFound):
				http.Error(w, err.Error(), http.StatusNotFound)
			case errors.Is(err, service.ErrAlreadyActiveSession),
				errors.Is(err, service.ErrPlaceUnavailable),
				errors.Is(err, service.ErrSessionPaymentConflict):
				http.Error(w, err.Error(), http.StatusConflict)
			case errors.Is(err, service.ErrDurationMismatch),
				errors.Is(err, service.ErrDiscountNotApplicable),
				errors.Is(err, service.ErrInvalidPaymentMethod),
				errors.Is(err, service.ErrPlaceNotFound),
				errors.Is(err, service.ErrUserBlocked),
				errors.Is(err, service.ErrTariffNotApplicable),
				errors.Is(err, service.ErrInvalidSessionPrice),
				errors.Is(err, service.ErrInsufficientBalance):
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			default:
				log.Printf("start session failed: %v", err)
				http.Error(w, "internal server error", http.StatusInternalServerError)
			}
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if err := json.NewEncoder(w).Encode(map[string]int64{"session_id": sess.SessionID}); err != nil {
			log.Printf("failed to encode session response: %v", err)
		}
	}
}

func healthHandler(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("ok"))
}

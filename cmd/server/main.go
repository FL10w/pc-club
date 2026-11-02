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

type createUserReq struct {
	Username string `json:"username"`
	Email    string `json:"email"`
	Password string `json:"password"`
}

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

	mux := http.NewServeMux()
	mux.HandleFunc("/api/users", handleUser(container))
	mux.HandleFunc("/api/sessions", handleSession(container))
	mux.HandleFunc("/health", healthHandler)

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

func handleUser(c *di.Container) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req createUserReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		user, err := c.UserUseCase.CreateUser(r.Context(), c.DB, req.Username, req.Email, req.Password)
		if err != nil {
			switch err {
			case service.ErrUsernameTaken, service.ErrEmailTaken, service.ErrInvalidCredentials:
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			default:
				http.Error(w, "internal server error", http.StatusInternalServerError)
			}
			return
		}
		json.NewEncoder(w).Encode(map[string]int64{"user_id": user.UserID})
	}
}

func handleSession(c *di.Container) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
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
			case errors.Is(err, service.ErrAlreadyActiveSession):
				http.Error(w, err.Error(), http.StatusConflict)
			case errors.Is(err, service.ErrDurationMismatch),
				errors.Is(err, service.ErrDiscountNotApplicable),
				errors.Is(err, service.ErrInvalidPaymentMethod),
				errors.Is(err, service.ErrPlaceNotFound),
				errors.Is(err, service.ErrInsufficientBalance):
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			default:
				http.Error(w, "internal server error", http.StatusInternalServerError)
			}
			return
		}
		json.NewEncoder(w).Encode(map[string]int64{"session_id": sess.SessionID})
	}
}

func healthHandler(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("ok"))
}

package api

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"myproject/internal/api/httpx"
)

type server struct{ db *pgxpool.Pool }

func New(db *pgxpool.Pool) http.Handler {
	s := server{db: db}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		if err := db.Ping(r.Context()); err != nil {
			httpx.Error(w, http.StatusServiceUnavailable, "database unavailable")
			return
		}
		httpx.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	registerDocsRoutes(mux)
	for path, c := range catalogs {
		s.catalogRoutes(mux, path, c)
	}
	s.businessRoutes(mux)
	s.reportRoutes(mux)
	return mux
}

func databaseError(w http.ResponseWriter, err error) {
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.Error(w, http.StatusNotFound, "record not found")
		return
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		switch pg.Code {
		case "P0002":
			httpx.Error(w, http.StatusNotFound, "record not found")
			return
		case "23503", "23505", "23P01", "40P01", "40001":
			httpx.Error(w, http.StatusConflict, pg.Message)
			return
		case "23502", "23514":
			httpx.Error(w, http.StatusBadRequest, pg.Message)
			return
		}
		if strings.HasPrefix(pg.Code, "22") {
			httpx.Error(w, http.StatusBadRequest, pg.Message)
			return
		}
	}
	log.Printf("database operation: %v", err)
	httpx.Error(w, http.StatusInternalServerError, "database operation failed")
}

func (s server) one(w http.ResponseWriter, r *http.Request, status int, query string, args ...any) {
	var data json.RawMessage
	if err := s.db.QueryRow(r.Context(), query, args...).Scan(&data); err != nil {
		databaseError(w, err)
		return
	}
	if status == http.StatusNoContent {
		w.WriteHeader(status)
		return
	}
	httpx.JSON(w, status, data)
}

func (s server) many(w http.ResponseWriter, r *http.Request, query string, args ...any) {
	items, err := s.queryRows(r.Context(), query, args...)
	if err != nil {
		databaseError(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, items)
}

func (s server) queryRows(ctx context.Context, query string, args ...any) ([]json.RawMessage, error) {
	rows, err := s.db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[json.RawMessage])
}

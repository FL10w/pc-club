package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"myproject/internal/di"
	"myproject/internal/service"
)

type auditResponse struct {
	AuditID     int64           `json:"audit_id"`
	EntityName  string          `json:"entity_name"`
	EntityID    int64           `json:"entity_id"`
	Operation   string          `json:"operation"`
	OldData     json.RawMessage `json:"old_data"`
	NewData     json.RawMessage `json:"new_data"`
	ActorUserID *int64          `json:"actor_user_id"`
	ChangedAt   time.Time       `json:"changed_at"`
}

func registerAuditRoutes(mux *http.ServeMux, c *di.Container) {
	mux.HandleFunc("/api/audit", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if c.Config == nil || len(c.Config.AuditReadToken) < 32 {
			writeUserJSONError(w, http.StatusNotFound, "not found")
			return
		}
		values := r.Header.Values("Authorization")
		var token string
		if len(values) == 1 {
			scheme, value, found := strings.Cut(values[0], " ")
			if found && strings.EqualFold(scheme, "Bearer") {
				token = value
			}
		}
		got, want := sha256.Sum256([]byte(token)), sha256.Sum256([]byte(c.Config.AuditReadToken))
		if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="financial-audit"`)
			writeUserJSONError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		if r.Method != http.MethodGet {
			userMethodNotAllowed(http.MethodGet)(w, r)
			return
		}
		entity := ""
		if names, present := r.URL.Query()["entity_name"]; present {
			if len(names) != 1 || names[0] == "" {
				writeUserJSONError(w, http.StatusBadRequest, "provide entity_name once and nonempty")
				return
			}
			entity = names[0]
		}
		limit, err := paginationValue(r, "limit", 50, 1, 100)
		if err != nil {
			writeUserJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		offset, err := paginationValue(r, "offset", 0, 0, -1)
		if err != nil {
			writeUserJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		entries, err := c.AuditUseCase.ListFinancial(r.Context(), c.DB, entity, limit, offset)
		if err != nil {
			if errors.Is(err, service.ErrInvalidAuditEntity) || errors.Is(err, service.ErrInvalidPagination) {
				writeUserJSONError(w, http.StatusBadRequest, err.Error())
			} else {
				log.Printf("list financial audit failed: %v", err)
				writeUserJSONError(w, http.StatusInternalServerError, "internal server error")
			}
			return
		}
		response := make([]auditResponse, 0, len(entries))
		for _, entry := range entries {
			var oldData, newData json.RawMessage
			if entry.OldData != "" {
				oldData = json.RawMessage(entry.OldData)
			}
			if entry.NewData != "" {
				newData = json.RawMessage(entry.NewData)
			}
			var actor *int64
			if entry.ActorUserID.Valid {
				id := entry.ActorUserID.Int64
				actor = &id
			}
			response = append(response, auditResponse{
				AuditID: entry.AuditID, EntityName: entry.EntityName, EntityID: entry.EntityID,
				Operation: entry.Operation, OldData: oldData,
				NewData: newData, ActorUserID: actor, ChangedAt: entry.ChangedAt,
			})
		}
		writeUserJSON(w, http.StatusOK, response)
	})
}

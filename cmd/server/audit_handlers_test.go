package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"myproject/internal/config"
	"myproject/internal/database"
	"myproject/internal/di"
	"myproject/internal/model"
	"myproject/internal/service"
)

const auditTestToken = "test-only-audit-token-0123456789abcdef"

type auditHTTPStub struct {
	list func(string, int, int) ([]model.AuditLog, error)
}

func (s auditHTTPStub) ListFinancial(_ context.Context, _ database.DB, entity string, limit, offset int) ([]model.AuditLog, error) {
	return s.list(entity, limit, offset)
}

func auditTestMux(token string, stub auditHTTPStub) *http.ServeMux {
	mux := http.NewServeMux()
	registerAuditRoutes(mux, &di.Container{Config: &config.Config{AuditReadToken: token}, AuditUseCase: stub})
	return mux
}

func auditTestRequest(mux *http.ServeMux, method, path, token string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w
}

func TestAuditRouteIsDisabledOrRequiresTokenBeforeReading(t *testing.T) {
	for _, tc := range []struct {
		name, configured, supplied string
		status                     int
	}{
		{"disabled", "", auditTestToken, 404},
		{"short configured token", "short", "short", 404},
		{"missing token", auditTestToken, "", 401},
		{"wrong token", auditTestToken, "wrong", 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := auditTestMux(tc.configured, auditHTTPStub{list: func(string, int, int) ([]model.AuditLog, error) {
				t.Fatal("unauthorized request reached the service")
				return nil, nil
			}})
			w := auditTestRequest(mux, "GET", "/api/audit?limit=invalid", tc.supplied)
			if w.Code != tc.status || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("unexpected gate response: %d %s", w.Code, w.Body.String())
			}
		})
	}
	// URL tokens and ambiguous headers are never accepted.
	mux := auditTestMux(auditTestToken, auditHTTPStub{})
	w := auditTestRequest(mux, "GET", "/api/audit?token="+auditTestToken, "")
	if w.Code != 401 {
		t.Fatalf("query token accepted: %d", w.Code)
	}
	r := httptest.NewRequest("GET", "/api/audit", nil)
	r.Header.Add("Authorization", "Bearer "+auditTestToken)
	r.Header.Add("Authorization", "Bearer "+auditTestToken)
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != 401 {
		t.Fatalf("duplicate headers accepted: %d", w.Code)
	}
}

func TestAuditRouteReturnsJSONSnapshotsAndNulls(t *testing.T) {
	when := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	mux := auditTestMux(auditTestToken, auditHTTPStub{list: func(entity string, limit, offset int) ([]model.AuditLog, error) {
		if entity != "payments" || limit != 2 || offset != 3 {
			t.Fatalf("arguments: %s/%d/%d", entity, limit, offset)
		}
		return []model.AuditLog{
			{AuditID: 2, EntityName: "payments", EntityID: 10, Operation: "UPDATE", OldData: `{"status":"pending"}`, NewData: `{"status":"succeeded","amount":10.29}`, ActorUserID: sql.NullInt64{Int64: 7, Valid: true}, ChangedAt: when},
			{AuditID: 1, EntityName: "payments", EntityID: 10, Operation: "INSERT", NewData: `{"status":"pending"}`, ChangedAt: when},
		}, nil
	}})
	w := auditTestRequest(mux, "GET", "/api/audit?entity_name=payments&limit=2&offset=3", auditTestToken)
	var got []map[string]json.RawMessage
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got) != 2 {
		t.Fatalf("response: %d %s", w.Code, w.Body.String())
	}
	if string(got[0]["old_data"]) != `{"status":"pending"}` || string(got[0]["actor_user_id"]) != "7" || string(got[1]["old_data"]) != "null" || string(got[1]["actor_user_id"]) != "null" {
		t.Fatalf("snapshots/nulls changed: %s", w.Body.String())
	}
	for _, entry := range got {
		if len(entry) != 8 {
			t.Fatalf("fields: %v", entry)
		}
	}
}

func TestAuditRoutePaginationEmptyAndErrors(t *testing.T) {
	for _, tc := range []struct {
		name, path string
		err        error
		status     int
	}{
		{"empty", "/api/audit", nil, 200},
		{"unknown entity", "/api/audit?entity_name=users", service.ErrInvalidAuditEntity, 400},
		{"database error", "/api/audit", errors.New("private PostgreSQL credentials"), 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := auditTestMux(auditTestToken, auditHTTPStub{list: func(_ string, limit, offset int) ([]model.AuditLog, error) {
				if limit != 50 || offset != 0 {
					t.Fatal("incorrect defaults")
				}
				return nil, tc.err
			}})
			w := auditTestRequest(mux, "GET", tc.path, auditTestToken)
			if w.Code != tc.status || strings.Contains(w.Body.String(), "credentials") {
				t.Fatalf("response: %d %s", w.Code, w.Body.String())
			}
			if tc.status == 200 && strings.TrimSpace(w.Body.String()) != "[]" {
				t.Fatal(w.Body.String())
			}
		})
	}
	for _, query := range []string{"limit=0", "limit=101", "limit=x", "limit=", "limit=1&limit=2", "offset=-1", "offset=x", "offset=", "offset=1&offset=2", "offset=9999999999999999999999", "entity_name=", "entity_name=payments&entity_name=payments"} {
		mux := auditTestMux(auditTestToken, auditHTTPStub{list: func(string, int, int) ([]model.AuditLog, error) {
			t.Fatal("invalid query reached service")
			return nil, nil
		}})
		if w := auditTestRequest(mux, "GET", "/api/audit?"+query, auditTestToken); w.Code != 400 {
			t.Fatalf("query %s: %d", query, w.Code)
		}
	}
	for _, method := range []string{"POST", "PATCH", "DELETE", "PUT", "HEAD"} {
		w := auditTestRequest(auditTestMux(auditTestToken, auditHTTPStub{}), method, "/api/audit", auditTestToken)
		if w.Code != 405 || w.Header().Get("Allow") != "GET" {
			t.Fatalf("method %s: %d", method, w.Code)
		}
	}
}

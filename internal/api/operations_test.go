package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"

	"artifact-registry/internal/security"
)

func TestUpdateTaskRequestSchemaValidation(t *testing.T) {
	r := chi.NewRouter()
	api := humachi.New(r, huma.DefaultConfig("Test API", "1.0.0"))

	type updateTaskBody struct {
		Name         string         `json:"name" required:"true"`
		Type         string         `json:"type,omitempty"`
		Enabled      bool           `json:"enabled"`
		ScheduleType string         `json:"schedule_type" required:"true"`
		ScheduleExpr string         `json:"schedule_expr,omitempty"`
		Properties   map[string]any `json:"properties,omitempty"`
	}

	var got updateTaskBody
	huma.Register(api, huma.Operation{
		OperationID: "tasks-update-test",
		Method:      http.MethodPut,
		Path:        "/api/v1/tasks/{id}",
	}, func(_ context.Context, in *struct {
		ID   string `path:"id"`
		Body updateTaskBody
	}) (*struct{ Body updateTaskBody }, error) {
		got = in.Body
		return &struct{ Body updateTaskBody }{Body: in.Body}, nil
	})

	payload, _ := json.Marshal(map[string]any{
		"name":          "Nightly Compact",
		"type":          "blobstore.compact",
		"enabled":       false,
		"schedule_type": "cron",
		"schedule_expr": "0 3 * * *",
		"properties": map[string]any{
			"blobstore":       "redos-nexus",
			"older_than_days": 0,
		},
	})
	req := httptest.NewRequest(http.MethodPut, "/api/v1/tasks/00000000-0000-0000-0000-000000000001", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if got.Name != "Nightly Compact" || got.Type != "blobstore.compact" || got.Enabled || got.ScheduleType != "cron" || got.ScheduleExpr != "0 3 * * *" {
		t.Errorf("unexpected decoded task body: %+v", got)
	}
	if got.Properties["blobstore"] != "redos-nexus" {
		t.Errorf("unexpected properties: %+v", got.Properties)
	}
}

func TestOperationsHandlersNilServiceGuards(t *testing.T) {
	srv := &Server{ops: &OperationsServices{}}
	adminPrincipal := &security.Principal{
		Username:    "admin",
		Permissions: []string{"ar:*"},
	}

	reqCSV := httptest.NewRequest(http.MethodPost, "/api/v1/cleanup-policies/dry-run", bytes.NewReader([]byte(`{}`)))
	reqCSV = reqCSV.WithContext(context.WithValue(reqCSV.Context(), ctxPrincipalKey, adminPrincipal))
	recCSV := httptest.NewRecorder()
	srv.handleCleanupDryRunCSV(recCSV, reqCSV)
	if recCSV.Code != http.StatusServiceUnavailable {
		t.Fatalf("handleCleanupDryRunCSV with nil Cleanup = %d, want 503", recCSV.Code)
	}

	reqZIP := httptest.NewRequest(http.MethodGet, "/api/v1/system/support-zip", nil)
	reqZIP = reqZIP.WithContext(context.WithValue(reqZIP.Context(), ctxPrincipalKey, adminPrincipal))
	recZIP := httptest.NewRecorder()
	srv.handleSupportZIP(recZIP, reqZIP)
	if recZIP.Code != http.StatusServiceUnavailable {
		t.Fatalf("handleSupportZIP with nil repoRT = %d, want 503", recZIP.Code)
	}
}

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"artifact-registry/internal/blobstore"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
)

func TestUpdateBlobStoreQuotaSchemaValidation(t *testing.T) {
	r := chi.NewRouter()
	api := humachi.New(r, huma.DefaultConfig("Test API", "1.0.0"))

	var got blobstore.SoftQuotaConfig
	huma.Register(api, huma.Operation{
		OperationID: "blobstores-update-test",
		Method:      http.MethodPut,
		Path:        "/api/v1/blobstores/{name}",
	}, func(_ context.Context, in *struct {
		Name string `path:"name"`
		Body struct {
			SoftQuota blobstore.SoftQuotaConfig `json:"soft_quota"`
		}
	}) (*struct {
		Body blobstore.SoftQuotaConfig
	}, error) {
		if err := normalizeAndValidateSoftQuota(&in.Body.SoftQuota); err != nil {
			return nil, huma.Error400BadRequest(err.Error())
		}
		got = in.Body.SoftQuota
		return &struct{ Body blobstore.SoftQuotaConfig }{Body: got}, nil
	})

	t.Run("set spaceUsedQuota", func(t *testing.T) {
		payload, _ := json.Marshal(map[string]any{
			"soft_quota": map[string]any{
				"type":  "spaceUsedQuota",
				"limit": int64(50) * 1024 * 1024 * 1024,
			},
		})
		req := httptest.NewRequest(http.MethodPut, "/api/v1/blobstores/default", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if got.Type != "spaceUsedQuota" || got.Limit != int64(50)*1024*1024*1024 {
			t.Errorf("unexpected decoded quota: %+v", got)
		}
	})

	t.Run("clear quota", func(t *testing.T) {
		payload, _ := json.Marshal(map[string]any{
			"soft_quota": map[string]any{},
		})
		req := httptest.NewRequest(http.MethodPut, "/api/v1/blobstores/default", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if got.Type != "" || got.Limit != 0 {
			t.Errorf("expected empty quota, got: %+v", got)
		}
	})

	t.Run("reject zero limit when type set", func(t *testing.T) {
		payload, _ := json.Marshal(map[string]any{
			"soft_quota": map[string]any{
				"type":  "spaceRemainingQuota",
				"limit": 0,
			},
		})
		req := httptest.NewRequest(http.MethodPut, "/api/v1/blobstores/default", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", rec.Code, rec.Body.String())
		}
	})
}

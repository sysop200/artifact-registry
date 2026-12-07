package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"artifact-registry/internal/repository"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
)

func TestUpdateRepositoryRequestSchemaValidation(t *testing.T) {
	r := chi.NewRouter()
	api := humachi.New(r, huma.DefaultConfig("Test API", "1.0.0"))

	var got repository.UpdateRepositoryRequest
	huma.Register(api, huma.Operation{
		OperationID: "repositories-update-test",
		Method:      http.MethodPut,
		Path:        "/api/v1/repositories/{name}",
	}, func(_ context.Context, in *struct {
		Name string `path:"name"`
		Body repository.UpdateRepositoryRequest
	}) (*struct{ Body repository.UpdateRepositoryRequest }, error) {
		got = in.Body
		return &struct{ Body repository.UpdateRepositoryRequest }{Body: in.Body}, nil
	})

	cases := []struct {
		name           string
		payload        map[string]any
		wantStatus     int
		wantClearRule  bool
		wantProxyURL   string
		wantMirrorURL  string
	}{
		{
			name: "proxy update with clear_routing_rule=true",
			payload: map[string]any{
				"online":             true,
				"clear_routing_rule": true,
				"config": map[string]any{
					"strict_content_type_validation": false,
					"proxy": map[string]any{
						"remote_url":                 "https://mirror.example.org/redos/8.0/",
						"content_max_age_minutes":    1440,
						"metadata_max_age_minutes":   1440,
						"negative_cache_enabled":     true,
						"negative_cache_ttl_minutes": 1440,
						"auto_block":                 true,
						"blocked":                    false,
					},
					"rpm": map[string]any{
						"repodata_depth": 0,
						"gpg_sign":       false,
					},
				},
			},
			wantStatus:    http.StatusOK,
			wantClearRule: true,
			wantProxyURL:  "https://mirror.example.org/redos/8.0/",
		},
		{
			name: "mirroring update with new remote_url",
			payload: map[string]any{
				"online":             true,
				"clear_routing_rule": false,
				"config": map[string]any{
					"strict_content_type_validation": false,
					"mirroring": map[string]any{
						"remote_url":           "https://mirror.example.org/redos/8.0/",
						"signing_mode":         "upstream_verbatim",
						"prune":                false,
						"concurrency":          4,
						"max_bandwidth_mbps":   0,
						"continue_on_error":    false,
						"verify_upstream_gpg":  false,
						"architectures":        []string{"x86_64"},
						"exclude_debuginfo":    false,
						"exclude_source":       false,
						"keep_last_n_versions": 0,
					},
					"rpm": map[string]any{
						"repodata_depth": 0,
						"gpg_sign":       false,
					},
				},
			},
			wantStatus:    http.StatusOK,
			wantClearRule: false,
			wantMirrorURL: "https://mirror.example.org/redos/8.0/",
		},
		{
			name: "unknown clear_routing field is rejected by huma schema",
			payload: map[string]any{
				"online":        true,
				"clear_routing": true,
				"config": map[string]any{
					"strict_content_type_validation": false,
					"proxy": map[string]any{
						"remote_url": "https://mirror.example.org/redos/8.0/",
					},
				},
			},
			wantStatus: http.StatusUnprocessableEntity,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got = repository.UpdateRepositoryRequest{}
			body, err := json.Marshal(tc.payload)
			if err != nil {
				t.Fatalf("marshal payload: %v", err)
			}
			req := httptest.NewRequest(http.MethodPut, "/api/v1/repositories/test-repo", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.wantStatus != http.StatusOK {
				return
			}
			if got.ClearRouting != tc.wantClearRule {
				t.Errorf("ClearRouting = %v, want %v", got.ClearRouting, tc.wantClearRule)
			}
			if tc.wantProxyURL != "" && (got.Config.Proxy == nil || got.Config.Proxy.RemoteURL != tc.wantProxyURL) {
				t.Errorf("Proxy.RemoteURL = %+v, want %q", got.Config.Proxy, tc.wantProxyURL)
			}
			if tc.wantMirrorURL != "" && (got.Config.Mirroring == nil || got.Config.Mirroring.RemoteURL != tc.wantMirrorURL) {
				t.Errorf("Mirroring.RemoteURL = %+v, want %q", got.Config.Mirroring, tc.wantMirrorURL)
			}
		})
	}
}

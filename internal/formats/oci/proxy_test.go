package oci

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"artifact-registry/internal/httpclient"
	"artifact-registry/internal/repository"
)

func TestFetchVerifiedUpstreamBlob(t *testing.T) {
	goodPayload := []byte("verified-oci-layer-content")
	sum := sha256.Sum256(goodPayload)
	goodDigest := "sha256:" + hex.EncodeToString(sum[:])

	var servePayload []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(servePayload)
	}))
	defer srv.Close()

	hc, err := httpclient.New(httpclient.Options{
		Timeout:       10 * time.Second,
		DialTimeout:   5 * time.Second,
		AllowLoopback: true,
	})
	if err != nil {
		t.Fatalf("new httpclient: %v", err)
	}

	h := &Handler{
		rt: &repository.PluginRuntime{
			HTTPClient: hc,
		},
	}
	repo := &repository.Repository{
		Name: "oci-proxy-test",
		Type: repository.TypeProxy,
		Config: repository.RepositoryConfig{
			Proxy: &repository.ProxyConfig{
				RemoteURL: srv.URL,
			},
		},
	}

	// 1. Валидный digest -> успех, содержимое файла совпадает
	servePayload = goodPayload
	f, cleanup, err := h.fetchVerifiedUpstreamBlob(context.Background(), repo, "/v2/lib/app/blobs/"+goodDigest, goodDigest)
	if err != nil {
		t.Fatalf("expected valid blob fetch, got err: %v", err)
	}
	gotBytes, _ := io.ReadAll(f)
	cleanup()
	if string(gotBytes) != string(goodPayload) {
		t.Fatalf("unexpected blob bytes: %q", string(gotBytes))
	}

	// 2. Подменённый payload при том же digest -> ошибка mismatch
	servePayload = []byte("tampered-payload")
	_, cleanup2, err := h.fetchVerifiedUpstreamBlob(context.Background(), repo, "/v2/lib/app/blobs/"+goodDigest, goodDigest)
	if cleanup2 != nil {
		cleanup2()
	}
	if err == nil || !strings.Contains(err.Error(), "digest mismatch") {
		t.Fatalf("expected digest mismatch error, got %v", err)
	}
}

package oci

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"artifact-registry/internal/config"
	"artifact-registry/internal/httpclient"
	"artifact-registry/internal/repository"
	"artifact-registry/internal/security"

	"github.com/golang-jwt/jwt/v5"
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

func TestOCIAuthenticateRequestRejectsHS512(t *testing.T) {
	box, err := security.LoadOrCreateMasterKey("", t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateMasterKey: %v", err)
	}
	sec := security.NewService(nil, config.SecurityConfig{}, t.TempDir(), box, slog.New(slog.NewTextHandler(io.Discard, nil)))
	h := &Handler{
		rt: &repository.PluginRuntime{
			Sec: sec,
		},
	}

	claims := ociTokenClaims{
		Username: "attacker",
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(5 * time.Minute)),
		},
	}
	hs512Tok, err := jwt.NewWithClaims(jwt.SigningMethodHS512, claims).SignedString(h.tokenSecret())
	if err != nil {
		t.Fatalf("sign hs512: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/v2/", nil)
	req.Header.Set("Authorization", "Bearer "+hs512Tok)
	if _, err := h.authenticateRequest(context.Background(), req); err == nil {
		t.Fatal("expected HS512 OCI JWT to be rejected when HS256 is pinned")
	}

	hs256Tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(h.tokenSecret())
	if err != nil {
		t.Fatalf("sign hs256: %v", err)
	}
	req2 := httptest.NewRequest(http.MethodGet, "/v2/", nil)
	req2.Header.Set("Authorization", "Bearer "+hs256Tok)
	res, err := h.authenticateRequest(context.Background(), req2)
	if err != nil || res == nil || res.Username != "attacker" {
		t.Fatalf("expected valid HS256 OCI JWT to succeed, got res=%+v err=%v", res, err)
	}
}

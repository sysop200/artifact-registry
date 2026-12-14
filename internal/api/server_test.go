package api

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"artifact-registry/internal/config"
	"artifact-registry/internal/database"
	"artifact-registry/internal/repository"
	"artifact-registry/internal/security"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
)

func TestServerStartPortConflict(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	tcpAddr := ln.Addr().(*net.TCPAddr)
	cfg := &config.Config{
		Server: config.ServerConfig{
			Host:              "127.0.0.1",
			Port:              tcpAddr.Port,
			ReadHeaderTimeout: 5 * time.Second,
			IdleTimeout:       30 * time.Second,
		},
	}
	s := &Server{
		cfg:    cfg,
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		httpServer: &http.Server{
			Addr:              cfg.Addr(),
			Handler:           http.NewServeMux(),
			ReadHeaderTimeout: cfg.Server.ReadHeaderTimeout,
			IdleTimeout:       cfg.Server.IdleTimeout,
		},
	}

	if err := s.Start(); err == nil {
		_ = s.Shutdown(context.Background())
		t.Fatal("expected Server.Start() to fail synchronously when port is already bound")
	}
}

func TestMapDomainErrMasksInternalErrors(t *testing.T) {
	mapped := mapDomainErr(errors.New("pgx: internal database detail"))
	if !strings.Contains(mapped.Error(), "внутренняя ошибка сервера") || strings.Contains(mapped.Error(), "internal database detail") {
		t.Fatalf("expected masked 500 error, got: %v", mapped)
	}
	if got := mapDomainErr(repository.ErrPayloadTooLarge); !strings.Contains(got.Error(), "превышает допустимый лимит") {
		t.Fatalf("expected ErrPayloadTooLarge message, got: %v", got)
	}
	if got := mapDomainErr(repository.ErrQuotaExceeded); !strings.Contains(got.Error(), "квота") {
		t.Fatalf("expected ErrQuotaExceeded message, got: %v", got)
	}
}

func TestSystemReadOnlyRequiresPermission(t *testing.T) {
	r := chi.NewRouter()
	humaAPI := humachi.New(r, huma.DefaultConfig("Test", "1.0"))
	s := &Server{
		db: &database.DB{Freeze: &database.FreezeGuard{}},
	}
	s.registerSystemRoutes(humaAPI)

	// 1. Без принципала -> 401
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/system/read-only", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated request, got %d", rec.Code)
	}

	// 2. Анонимный принципал -> 401
	anonReq := httptest.NewRequest(http.MethodGet, "/api/v1/system/read-only", nil)
	anonReq = anonReq.WithContext(context.WithValue(anonReq.Context(), ctxPrincipalKey, &security.Principal{
		Username:    "anonymous",
		Anonymous:   true,
		Permissions: []string{"ar:repos:raw:*:read"},
	}))
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, anonReq)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for anonymous user, got %d", rec.Code)
	}

	// 3. Пользователь без ar:settings:read -> 403
	userReq := httptest.NewRequest(http.MethodGet, "/api/v1/system/read-only", nil)
	userReq = userReq.WithContext(context.WithValue(userReq.Context(), ctxPrincipalKey, &security.Principal{
		Username:    "reader",
		Permissions: []string{"ar:repos:*:*:read"},
	}))
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, userReq)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for user without ar:settings:read, got %d", rec.Code)
	}

	// 4. Пользователь с ar:settings:read -> 200
	adminReq := httptest.NewRequest(http.MethodGet, "/api/v1/system/read-only", nil)
	adminReq = adminReq.WithContext(context.WithValue(adminReq.Context(), ctxPrincipalKey, &security.Principal{
		Username:    "ops",
		Permissions: []string{"ar:settings:read"},
	}))
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, adminReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"frozen":false`) {
		t.Fatalf("expected 200 with frozen=false, got %d body=%s", rec.Code, rec.Body.String())
	}
}

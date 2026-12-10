package api

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"artifact-registry/internal/config"
	"artifact-registry/internal/repository"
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

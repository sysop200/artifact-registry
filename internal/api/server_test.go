package api

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"testing"
	"time"

	"artifact-registry/internal/config"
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

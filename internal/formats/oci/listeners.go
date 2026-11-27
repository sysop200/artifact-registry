package oci

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"artifact-registry/internal/config"
	"artifact-registry/internal/database"
	"artifact-registry/internal/repository"
)

type runningListener struct {
	port   int
	tls    bool
	server *http.Server
}

// ListenerManager управляет опциональными выделенными HTTP/HTTPS портами для отдельных oci-репозиториев (ТЗ §4.2 Вариант 1).
type ListenerManager struct {
	cfg    *config.Config
	rt     *repository.PluginRuntime
	db     *database.DB
	logger *slog.Logger

	mu      sync.Mutex
	byRepo  map[string][]*runningListener
}

func NewListenerManager(cfg *config.Config, rt *repository.PluginRuntime, db *database.DB, logger *slog.Logger) *ListenerManager {
	return &ListenerManager{
		cfg:    cfg,
		rt:     rt,
		db:     db,
		logger: logger,
		byRepo: make(map[string][]*runningListener),
	}
}

// SyncAll запускает выделенные порты для всех загруженных oci-репозиториев.
func (lm *ListenerManager) SyncAll() {
	for _, r := range lm.rt.Manager.List() {
		if r.Format == FormatName {
			cp := r
			lm.SyncRepo("created", &cp)
		}
	}
}

// SyncRepo обновляет (перезапускает или останавливает) выделенные порты для одного oci-репозитория.
func (lm *ListenerManager) SyncRepo(event string, repo *repository.Repository) {
	if repo == nil || repo.Format != FormatName {
		return
	}
	lm.mu.Lock()
	defer lm.mu.Unlock()

	// Останавливаем старые слушатели этого репозитория
	lm.stopRepoLocked(repo.Name)

	if event == "deleted" || !repo.Online || repo.Config.OCI == nil {
		return
	}

	handler := NewHandler(lm.rt, lm.db, repo.Name)

	if port := repo.Config.OCI.HTTPPort; port > 0 && port != lm.cfg.Server.Port {
		if rl, err := lm.startListener(repo.Name, port, false, handler); err == nil {
			lm.byRepo[repo.Name] = append(lm.byRepo[repo.Name], rl)
		} else {
			lm.logger.Error("failed to bind dedicated OCI HTTP port", "repo", repo.Name, "port", port, "error", err)
		}
	}
	if port := repo.Config.OCI.HTTPSPort; port > 0 && port != lm.cfg.Server.Port && lm.cfg.Server.TLS.CertFile != "" {
		if rl, err := lm.startListener(repo.Name, port, true, handler); err == nil {
			lm.byRepo[repo.Name] = append(lm.byRepo[repo.Name], rl)
		} else {
			lm.logger.Error("failed to bind dedicated OCI HTTPS port", "repo", repo.Name, "port", port, "error", err)
		}
	}
}

func (lm *ListenerManager) startListener(repoName string, port int, useTLS bool, handler http.Handler) (*runningListener, error) {
	addr := fmt.Sprintf("%s:%d", lm.cfg.Server.Host, port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	srv := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: lm.cfg.Server.ReadHeaderTimeout,
		IdleTimeout:       lm.cfg.Server.IdleTimeout,
	}
	go func() {
		var serveErr error
		if useTLS {
			serveErr = srv.ServeTLS(ln, lm.cfg.Server.TLS.CertFile, lm.cfg.Server.TLS.KeyFile)
		} else {
			serveErr = srv.Serve(ln)
		}
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			lm.logger.Error("dedicated OCI listener stopped with error", "repo", repoName, "addr", addr, "error", serveErr)
		}
	}()
	lm.logger.Info("started dedicated OCI repository listener", "repo", repoName, "addr", addr, "tls", useTLS)
	return &runningListener{port: port, tls: useTLS, server: srv}, nil
}

func (lm *ListenerManager) stopRepoLocked(repoName string) {
	list := lm.byRepo[repoName]
	delete(lm.byRepo, repoName)
	for _, rl := range list {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = rl.server.Shutdown(ctx)
		cancel()
	}
}

// ShutdownAll корректно останавливает все выделенные порты OCI.
func (lm *ListenerManager) ShutdownAll(ctx context.Context) {
	lm.mu.Lock()
	defer lm.mu.Unlock()
	for name, list := range lm.byRepo {
		for _, rl := range list {
			_ = rl.server.Shutdown(ctx)
		}
		delete(lm.byRepo, name)
	}
}

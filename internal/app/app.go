package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"artifact-registry/internal/api"
	"artifact-registry/internal/blobstore"
	filebs "artifact-registry/internal/blobstore/file"
	"artifact-registry/internal/cleanup"
	"artifact-registry/internal/config"
	"artifact-registry/internal/database"
	"artifact-registry/internal/email"
	"artifact-registry/internal/events"
	"artifact-registry/internal/formats"
	"artifact-registry/internal/formats/apt"
	"artifact-registry/internal/formats/oci"
	"artifact-registry/internal/formats/rpm"
	"artifact-registry/internal/httpclient"
	"artifact-registry/internal/mirror"
	"artifact-registry/internal/repository"
	"artifact-registry/internal/repository/routing"
	"artifact-registry/internal/scheduler"
	"artifact-registry/internal/search"
	"artifact-registry/internal/security"
	"artifact-registry/internal/selector"
	"artifact-registry/internal/ssl"
	"artifact-registry/internal/support"
	"artifact-registry/internal/webhook"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Application — корневой контейнер зависимостей и жизненного цикла Artifact Registry.
type Application struct {
	Config       *config.Config
	Logger       *slog.Logger
	LogHub       *support.LogHub
	Lifecycle    *LifecycleManager
	DB           *database.DB
	SecretBox    *security.SecretBox
	BlobMgr      *blobstore.Manager
	Bus          *events.Bus
	Security     *security.Service
	RepoRT       *repository.PluginRuntime
	OCIListeners *oci.ListenerManager
	SearchSvc    *search.Service
	Ops          *api.OperationsServices
	Server       *api.Server

	metricsCancel context.CancelFunc
}

func NewLogger(cfg config.LoggingConfig) *slog.Logger {
	l, _ := newLoggerWithHub(cfg)
	return l
}

func newLoggerWithHub(cfg config.LoggingConfig) (*slog.Logger, *support.LogHub) {
	var level slog.Level
	switch strings.ToLower(cfg.Level) {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	default:
		level = slog.LevelInfo
	}

	hub := support.NewLogHub(level, 1000)

	out := os.Stdout
	if cfg.File != "" {
		_ = os.MkdirAll(filepath.Dir(cfg.File), 0o750)
		if f, err := os.OpenFile(cfg.File, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640); err == nil {
			out = f
		}
	}

	opts := &slog.HandlerOptions{Level: hub.LevelVar()}
	var base slog.Handler
	if strings.EqualFold(cfg.Format, "json") {
		base = slog.NewJSONHandler(out, opts)
	} else {
		base = slog.NewTextHandler(out, opts)
	}
	return slog.New(support.NewTeeHandler(base, hub)), hub
}

func New(cfg *config.Config, spaFS fs.FS) *Application {
	logger, logHub := newLoggerWithHub(cfg.Logging)
	lm := NewLifecycleManager(logger)
	lm.SetRollbackTimeout(cfg.Server.ShutdownTimeout)
	a := &Application{
		Config:    cfg,
		Logger:    logger,
		LogHub:    logHub,
		Lifecycle: lm,
	}

	// Фаза 1: Config & Directories
	lm.Register(Component{
		Name:  "directories",
		Phase: PhaseConfig,
		Start: func(_ context.Context) error {
			for _, dir := range []string{
				cfg.Storage.DataDir,
				filepath.Join(cfg.Storage.DataDir, "blobs"),
				filepath.Join(cfg.Storage.DataDir, "logs"),
				filepath.Join(cfg.Storage.DataDir, "tmp"),
			} {
				if err := os.MkdirAll(dir, 0o750); err != nil {
					return fmt.Errorf("create dir %s: %w", dir, err)
				}
			}
			return nil
		},
	})

	// Фаза 2: Database & Goose Migrations
	lm.Register(Component{
		Name:  "postgresql",
		Phase: PhaseDatabase,
		Start: func(ctx context.Context) error {
			db, err := database.Connect(ctx, cfg.Database, logger)
			if err != nil {
				return err
			}
			if err := db.Migrate(ctx); err != nil {
				db.Close()
				return err
			}
			a.DB = db
			return nil
		},
		Stop: func(_ context.Context) error {
			if a.DB != nil {
				a.DB.Close()
			}
			return nil
		},
	})

	// Фаза 3: Crypto & Master Key
	lm.Register(Component{
		Name:  "crypto",
		Phase: PhaseCrypto,
		Start: func(_ context.Context) error {
			box, err := security.LoadOrCreateMasterKey(cfg.Security.MasterKey, cfg.Storage.DataDir)
			if err != nil {
				return err
			}
			a.SecretBox = box
			logger.Info("secrets master key initialized", "key_id", box.KeyID())
			return nil
		},
	})

	// Фаза 4: FileBlobStore Manager
	lm.Register(Component{
		Name:  "blobstores",
		Phase: PhaseBlobStores,
		Start: func(ctx context.Context) error {
			factory := func(id uuid.UUID, name, rootPath string, quota blobstore.SoftQuotaConfig, idx blobstore.SoftDeleteIndex, initCount, initSize int64) (blobstore.BlobStore, error) {
				return filebs.New(filebs.Options{
					ID:          id,
					Name:        name,
					RootPath:    rootPath,
					FsyncWrites: cfg.Storage.FsyncWrites,
					SoftQuota:   quota,
					DeleteIndex: idx,
					InitCount:   initCount,
					InitSize:    initSize,
				})
			}
			mgr := blobstore.NewManager(a.DB, logger, cfg.Storage.DataDir, factory)
			if err := mgr.LoadAll(ctx, cfg.Storage.DefaultBlobStoreName, cfg.Storage.DefaultBlobStorePath); err != nil {
				return err
			}
			a.BlobMgr = mgr

			mCtx, cancel := context.WithCancel(context.Background())
			a.metricsCancel = cancel
			go func() {
				ticker := time.NewTicker(30 * time.Second)
				defer ticker.Stop()
				for {
					select {
					case <-mCtx.Done():
						return
					case <-ticker.C:
						mgr.FlushMetrics(context.Background())
					}
				}
			}()
			return nil
		},
		Stop: func(ctx context.Context) error {
			if a.metricsCancel != nil {
				a.metricsCancel()
			}
			if a.BlobMgr != nil {
				a.BlobMgr.FlushMetrics(ctx)
			}
			return nil
		},
	})

	// Фаза 5: EventBus & SSE Hub
	lm.Register(Component{
		Name:  "eventbus",
		Phase: PhaseEventBus,
		Start: func(_ context.Context) error {
			a.Bus = events.NewBus()
			a.LogHub.SetBus(a.Bus)
			return nil
		},
		Stop: func(_ context.Context) error {
			if a.Bus != nil {
				a.Bus.Close()
			}
			return nil
		},
	})

	// Фаза 6: Security & RBAC Bootstrap
	lm.Register(Component{
		Name:  "security",
		Phase: PhaseSecurity,
		Start: func(ctx context.Context) error {
			svc := security.NewService(a.DB, cfg.Security, cfg.Storage.DataDir, a.SecretBox, logger)
			if err := svc.Bootstrap(ctx); err != nil {
				return err
			}
			a.Security = svc
			return nil
		},
	})

	// Фаза 7: Repositories, Format Plugins (raw, apt, rpm), ProxyEngine, BrowseNode, Search
	lm.Register(Component{
		Name:  "repositories",
		Phase: PhaseRepositories,
		Start: func(ctx context.Context) error {
			httpClient, err := httpclient.New(httpclient.Options{
				Timeout:           cfg.Outbound.Timeout,
				DialTimeout:       cfg.Outbound.DialTimeout,
				UserAgent:         cfg.Outbound.UserAgent,
				AllowPrivateCIDRs: cfg.Outbound.AllowPrivateCIDRs,
				AllowLoopback:     cfg.Outbound.AllowLoopback,
			})
			if err != nil {
				return fmt.Errorf("init outbound http client: %w", err)
			}
			reg := formats.NewDefaultRegistry()
			repoMgr := repository.NewManager(a.DB, a.BlobMgr, a.Security, a.Bus, reg, cfg.Server.BaseURL, logger)
			contentSvc := repository.NewContentService(a.DB, a.BlobMgr, a.Bus, cfg.Server.BaseURL, logger)
			proxyEng, err := repository.NewProxyEngine(repoMgr, contentSvc, httpClient, logger)
			if err != nil {
				contentSvc.Close()
				return err
			}
			proxyEng.SetEventBus(a.Bus)
			browseSvc := repository.NewBrowseService(a.DB, a.Bus, logger)
			searchSvc := search.NewService(a.DB, repoMgr, a.Bus, cfg.Server.BaseURL, logger)

			if err := repoMgr.LoadAll(ctx); err != nil {
				browseSvc.Close()
				searchSvc.Close()
				proxyEng.Close()
				contentSvc.Close()
				return err
			}

			a.RepoRT = &repository.PluginRuntime{
				Manager:    repoMgr,
				Content:    contentSvc,
				Proxy:      proxyEng,
				Browse:     browseSvc,
				BlobMgr:    a.BlobMgr,
				HTTPClient: httpClient,
				Sec:        a.Security,
				Bus:        a.Bus,
				Logger:     logger,
				BaseURL:    cfg.Server.BaseURL,
			}
			a.OCIListeners = oci.NewListenerManager(cfg, a.RepoRT, a.DB, logger)
			repoMgr.SetRepoChangeHook(a.OCIListeners.SyncRepo)
			a.OCIListeners.SyncAll()
			a.SearchSvc = searchSvc
			return nil
		},
		Stop: func(ctx context.Context) error {
			if a.OCIListeners != nil {
				a.OCIListeners.ShutdownAll(ctx)
			}
			if a.SearchSvc != nil {
				a.SearchSvc.Close()
			}
			if a.RepoRT != nil {
				if a.RepoRT.Browse != nil {
					a.RepoRT.Browse.Close()
				}
				if a.RepoRT.Proxy != nil {
					a.RepoRT.Proxy.Close()
				}
				if a.RepoRT.Content != nil {
					a.RepoRT.Content.Close()
				}
			}
			return nil
		},
	})

	// Фаза 8: Policies, SSL TrustStore, Outbound Proxy, SMTP, Webhooks & Cron Scheduler
	lm.Register(Component{
		Name:  "scheduler-and-operations",
		Phase: PhaseScheduler,
		Start: func(ctx context.Context) error {
			routingSvc := routing.NewService(a.DB)
			if err := routingSvc.LoadAll(ctx); err != nil {
				return fmt.Errorf("load routing rules: %w", err)
			}
			selectorSvc := selector.NewService(a.DB)
			cleanupSvc := cleanup.NewService(a.DB, a.RepoRT)
			sslSvc := ssl.NewService(a.DB, a.RepoRT.HTTPClient)
			if err := sslSvc.ReloadTrustStore(ctx); err != nil {
				logger.Warn("failed to reload custom ssl truststore", "error", err)
			}

			// Загружаем сохранённый Outbound HTTP Proxy и динамический Anti-SSRF whitelist
			var proxyRaw []byte
			if err := a.DB.Pool.QueryRow(ctx, `SELECT value FROM system_settings WHERE key = 'http_proxy'`).Scan(&proxyRaw); err != nil {
				if !errors.Is(err, pgx.ErrNoRows) {
					logger.Warn("failed to load saved outbound http settings", "error", err)
				}
			} else {
				var ps httpclient.ProxySettings
				if err := json.Unmarshal(proxyRaw, &ps); err != nil {
					logger.Warn("failed to unmarshal saved outbound http settings", "error", err)
				} else if err := a.RepoRT.HTTPClient.SetProxyConfig(ps); err != nil {
					logger.Warn("failed to apply saved outbound http settings", "error", err)
				}
			}

			emailSvc := email.NewService(a.DB, a.Security, sslSvc, a.RepoRT.HTTPClient)
			whSvc := webhook.NewService(a.DB, a.Security, a.Bus, a.RepoRT.HTTPClient, logger)
			if err := whSvc.LoadAll(ctx); err != nil {
				return fmt.Errorf("load webhooks: %w", err)
			}

			mirrorSvc := mirror.NewService(a.DB, a.RepoRT, a.BlobMgr, a.RepoRT.HTTPClient, a.SearchSvc, a.Bus, logger)
			mirrorSvc.RegisterDriver(rpm.NewMirrorDriver(a.RepoRT))
			mirrorSvc.RegisterDriver(apt.NewMirrorDriver(a.RepoRT))
			mirrorSvc.RecoverInterruptedRuns(ctx)

			sched := scheduler.New(a.DB, a.Bus, cfg.Storage.DataDir, logger)
			scheduler.RegisterBuiltinTasksV1(sched, a.DB, a.BlobMgr, a.RepoRT, a.SearchSvc, cleanupSvc, cfg.Storage.DataDir)
			sched.RegisterTaskType(scheduler.TaskTypeInfo{
				Type:        "repository.mirror-sync",
				DisplayName: "Синхронизация зеркала (Mirroring Sync)",
				Description: "Выполняет инкрементальную синхронизацию указанного mirroring-репозитория (properties.repository) или всех активных зеркал (*).",
			}, func(tctx context.Context, props map[string]any, logf func(string, ...any)) (string, error) {
				target, _ := props["repository"].(string)
				target = strings.TrimSpace(target)
				repos := a.RepoRT.Manager.List()
				var synced, failed int
				for _, r := range repos {
					if r.Type != repository.TypeMirroring || !r.Online {
						continue
					}
					if target != "" && target != "*" && r.Name != target {
						continue
					}
					logf("запуск синхронизации mirroring-репозитория %q (%s)...", r.Name, r.Format)
					run, err := mirrorSvc.RunSyncBlocking(tctx, r.Name, "cron", "scheduler")
					if err != nil {
						failed++
						logf("ошибка синхронизации %q: %v", r.Name, err)
						continue
					}
					if run != nil {
						logf("репозиторий %q: status=%s downloaded=%d skipped=%d pruned=%d failed=%d",
							r.Name, run.Status, run.Downloaded, run.Skipped, run.Pruned, run.FailedCount)
						if run.Status == mirror.StatusFailed {
							failed++
						} else {
							synced++
						}
					}
				}
				if failed > 0 {
					return fmt.Sprintf("синхронизировано: %d, с ошибками: %d", synced, failed), fmt.Errorf("%d mirroring repos failed", failed)
				}
				return fmt.Sprintf("синхронизировано зеркал: %d", synced), nil
			})
			if err := sched.Start(ctx); err != nil {
				whSvc.Close()
				return fmt.Errorf("start scheduler: %w", err)
			}

			a.Ops = &api.OperationsServices{
				Selector:  selectorSvc,
				Routing:   routingSvc,
				Cleanup:   cleanupSvc,
				Scheduler: sched,
				Mirror:    mirrorSvc,
				SSL:       sslSvc,
				Email:     emailSvc,
				Webhook:   whSvc,
				LogHub:    a.LogHub,
			}
			return nil
		},
		Stop: func(ctx context.Context) error {
			if a.Ops != nil {
				if a.Ops.Mirror != nil {
					a.Ops.Mirror.StopAll(ctx)
				}
				if a.Ops.Scheduler != nil {
					_ = a.Ops.Scheduler.Stop(ctx)
				}
				if a.Ops.Webhook != nil {
					a.Ops.Webhook.Close()
				}
			}
			return nil
		},
	})

	// Фаза 9: HTTP/TLS Server + OpenAPI 3.1 + Embedded SPA
	lm.Register(Component{
		Name:  "http-server",
		Phase: PhaseHTTP,
		Start: func(_ context.Context) error {
			a.Server = api.NewServer(cfg, a.DB, a.BlobMgr, a.Security, a.Bus, a.RepoRT, a.SearchSvc, a.Ops, lm, spaFS, logger)
			return a.Server.Start()
		},
		Stop: func(ctx context.Context) error {
			if a.Server != nil {
				return a.Server.Shutdown(ctx)
			}
			return nil
		},
	})

	return a
}

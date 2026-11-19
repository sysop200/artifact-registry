package app

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"path/filepath"

	"artifact-registry/internal/config"
	"artifact-registry/internal/domain"
	"artifact-registry/internal/infrastructure/database"
	"artifact-registry/internal/infrastructure/storage"
	"artifact-registry/internal/modules/apt"
	"artifact-registry/internal/modules/docker"
	"artifact-registry/internal/modules/helm"
	"artifact-registry/internal/modules/maven"
	"artifact-registry/internal/modules/npm"
	"artifact-registry/internal/modules/nuget"
	"artifact-registry/internal/modules/pypi"
	"artifact-registry/internal/modules/rpm"
	"artifact-registry/internal/security/audit"
	"artifact-registry/internal/security/auth"
	"artifact-registry/internal/security/gpg"
	"artifact-registry/internal/security/rbac"
	httptransport "artifact-registry/internal/transport/http"
	"artifact-registry/internal/webui"
)

// Application объединяет сервисы ядра, безопасность, транспорт и инфраструктурные адаптеры.
type Application struct {
	Config           *config.Config
	BlobStore        storage.BlobStore
	DB               *database.PostgresDB
	Engine           *domain.RepositoryEngine
	GarbageCollector *domain.GarbageCollector
	AuditLog         *audit.Logger
	GPGSigner        *gpg.Signer
	OCIHandler       *docker.Handler
	NPMHandler       *npm.Handler
	PyPIHandler      *pypi.Handler
	NuGetHandler     *nuget.Handler
	HelmHandler      *helm.Handler
	MavenHandler     *maven.Handler
	APTHandler       *apt.Handler
	RPMHandler       *rpm.Handler
	HTTPServer       *http.Server
}

// NewApplication инициализирует все слои приложения, сборщик мусора, GPG-подписант, Web UI и модули форматов.
func NewApplication(ctx context.Context, cfg *config.Config) (*Application, error) {
	var store storage.BlobStore
	var err error

	switch cfg.Storage.Driver {
	case "filesystem":
		store, err = storage.NewFilesystemStore(cfg.Storage.Filesystem.BasePath)
		if err != nil {
			return nil, fmt.Errorf("initialize filesystem store: %w", err)
		}
		log.Printf("Инициализировано локальное хранилище блобов: %s", cfg.Storage.Filesystem.BasePath)

	case "s3":
		store, err = storage.NewS3Store(
			ctx,
			cfg.Storage.S3.Endpoint,
			cfg.Storage.S3.AccessKey,
			cfg.Storage.S3.SecretKey,
			cfg.Storage.S3.Bucket,
			cfg.Storage.S3.UseSSL,
		)
		if err != nil {
			return nil, fmt.Errorf("initialize s3 store: %w", err)
		}
		log.Printf("Инициализировано S3 хранилище блобов на %s (bucket: %s)", cfg.Storage.S3.Endpoint, cfg.Storage.S3.Bucket)

	default:
		return nil, fmt.Errorf("unsupported storage driver: %s", cfg.Storage.Driver)
	}

	db, err := database.NewPostgresDB(ctx, cfg.Database)
	if err != nil {
		return nil, fmt.Errorf("initialize postgres database: %w", err)
	}
	log.Printf("Подключение к PostgreSQL успешно установлено (%s:%d/%s)", cfg.Database.Host, cfg.Database.Port, cfg.Database.DBName)

	if err := bootstrapAdminUser(ctx, db, cfg.Security.BootstrapAdmin); err != nil {
		return nil, fmt.Errorf("bootstrap admin user: %w", err)
	}

	keyPath := cfg.Security.GPGKeyPath
	if keyPath == "" {
		keyPath = filepath.Join(cfg.Storage.Filesystem.BasePath, "keys", "repository-signing.asc")
	}
	gpgSigner, err := gpg.NewOrLoadSigner(keyPath, "Artifact Registry Signing Key", "Repository Metadata Signer", "registry@corp.local")
	if err != nil {
		return nil, fmt.Errorf("initialize gpg signer: %w", err)
	}

	engine := domain.NewRepositoryEngine(db, store)
	gc := domain.NewGarbageCollector(db, store, cfg.Storage.GCGracePeriod)
	gc.StartScheduler(cfg.Storage.GCInterval)

	enforcer := rbac.NewEnforcer(cfg.Security.AllowAnonymousRead)
	auditLog := audit.NewLogger(db, 1024)

	webUIHandler, err := webui.NewHandler()
	if err != nil {
		return nil, fmt.Errorf("initialize embedded web ui: %w", err)
	}

	var ociHandler *docker.Handler
	var ociHTTPHandler http.Handler
	if cfg.Modules.Docker {
		uploadDir := filepath.Join(cfg.Storage.Filesystem.BasePath, "oci-uploads")
		ociHandler, err = docker.NewHandler(db, store, engine, enforcer, auditLog, uploadDir)
		if err != nil {
			return nil, fmt.Errorf("initialize docker/oci module: %w", err)
		}
		ociHTTPHandler = ociHandler
		log.Println("Модуль формата OCI / Docker Registry V2 активирован.")
	}

	var npmHandler *npm.Handler
	var npmHTTPHandler http.Handler
	if cfg.Modules.NPM {
		npmHandler = npm.NewHandler(db, store, enforcer, auditLog)
		npmHTTPHandler = npmHandler
		log.Println("Модуль формата NPM Registry активирован.")
	}

	var pypiHandler *pypi.Handler
	var pypiHTTPHandler http.Handler
	if cfg.Modules.PyPI {
		pypiHandler = pypi.NewHandler(db, store, enforcer, auditLog)
		pypiHTTPHandler = pypiHandler
		log.Println("Модуль формата PyPI (Simple API) активирован.")
	}

	var nugetHandler *nuget.Handler
	var nugetHTTPHandler http.Handler
	if cfg.Modules.NuGet {
		nugetHandler = nuget.NewHandler(db, store, enforcer, auditLog)
		nugetHTTPHandler = nugetHandler
		log.Println("Модуль формата NuGet Server API v3 активирован.")
	}

	var helmHandler *helm.Handler
	var helmHTTPHandler http.Handler
	if cfg.Modules.Helm {
		helmHandler = helm.NewHandler(db, store, enforcer, auditLog)
		helmHTTPHandler = helmHandler
		log.Println("Модуль формата Helm Chart Repository активирован.")
	}

	var mavenHandler *maven.Handler
	var mavenHTTPHandler http.Handler
	if cfg.Modules.Maven {
		mavenHandler = maven.NewHandler(db, store, enforcer, auditLog)
		mavenHTTPHandler = mavenHandler
		log.Println("Модуль формата Maven 2/3 Repository активирован.")
	}

	var aptHandler *apt.Handler
	var aptHTTPHandler http.Handler
	if cfg.Modules.APT {
		aptHandler = apt.NewHandler(db, store, enforcer, auditLog, gpgSigner)
		aptHTTPHandler = aptHandler
		log.Println("Модуль формата APT / DEB Repository активирован.")
	}

	var rpmHandler *rpm.Handler
	var rpmHTTPHandler http.Handler
	if cfg.Modules.RPM {
		rpmHandler = rpm.NewHandler(db, store, enforcer, auditLog, gpgSigner)
		rpmHTTPHandler = rpmHandler
		log.Println("Модуль формата RPM / YUM / DNF Repository активирован.")
	}

	handler := httptransport.NewRouter(
		db, engine, gc, gpgSigner, enforcer, auditLog, webUIHandler,
		ociHTTPHandler, npmHTTPHandler, pypiHTTPHandler, nugetHTTPHandler,
		helmHTTPHandler, mavenHTTPHandler, aptHTTPHandler, rpmHTTPHandler,
	)

	httpSrv := &http.Server{
		Addr:              fmt.Sprintf("%s:%d", cfg.Server.Host, cfg.Server.Port),
		Handler:           handler,
		ReadHeaderTimeout: cfg.Server.ReadTimeout,
		ReadTimeout:       cfg.Server.ReadTimeout,
		WriteTimeout:      cfg.Server.WriteTimeout,
	}

	return &Application{
		Config:           cfg,
		BlobStore:        store,
		DB:               db,
		Engine:           engine,
		GarbageCollector: gc,
		AuditLog:         auditLog,
		GPGSigner:        gpgSigner,
		OCIHandler:       ociHandler,
		NPMHandler:       npmHandler,
		PyPIHandler:      pypiHandler,
		NuGetHandler:     nugetHandler,
		HelmHandler:      helmHandler,
		MavenHandler:     mavenHandler,
		APTHandler:       aptHandler,
		RPMHandler:       rpmHandler,
		HTTPServer:       httpSrv,
	}, nil
}

func bootstrapAdminUser(ctx context.Context, db *database.PostgresDB, cfg config.BootstrapAdminCfg) error {
	if !cfg.Enabled {
		return nil
	}

	count, err := db.CountUsers(ctx)
	if err != nil {
		return fmt.Errorf("count users: %w", err)
	}
	if count > 0 {
		return nil
	}

	hash, err := auth.HashPassword(cfg.Password)
	if err != nil {
		return fmt.Errorf("hash bootstrap admin password: %w", err)
	}

	_, err = db.Pool.Exec(ctx, `
		INSERT INTO users (id, username, password_hash, email, role, is_active, must_change_password, created_at, updated_at)
		VALUES (gen_random_uuid(), $1, $2, $3, $4, TRUE, TRUE, NOW(), NOW())
		ON CONFLICT (username) DO NOTHING
	`, cfg.Username, hash, cfg.Email, domain.RoleAdmin)
	if err != nil {
		return fmt.Errorf("create bootstrap admin: %w", err)
	}

	log.Printf("[SECURITY] Инициализирован администратор по умолчанию '%s'. Требуется смена пароля при первом входе.", cfg.Username)
	return nil
}

// Close корректно останавливает планировщик GC, воркеры индексации и закрывает соединения.
func (a *Application) Close() {
	if a.GarbageCollector != nil {
		a.GarbageCollector.Stop()
	}
	if a.RPMHandler != nil {
		a.RPMHandler.Close()
	}
	if a.APTHandler != nil {
		a.APTHandler.Close()
	}
	if a.OCIHandler != nil {
		_ = a.OCIHandler.Close()
	}
	if a.AuditLog != nil {
		a.AuditLog.Close()
		log.Println("Очередь журнала аудита сброшена и остановлена.")
	}
	if a.DB != nil && a.DB.Pool != nil {
		a.DB.Pool.Close()
		log.Println("Пул соединений PostgreSQL закрыт.")
	}
}

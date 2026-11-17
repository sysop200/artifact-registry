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
	"artifact-registry/internal/modules/docker"
	"artifact-registry/internal/modules/npm"
	"artifact-registry/internal/security/audit"
	"artifact-registry/internal/security/auth"
	"artifact-registry/internal/security/rbac"
	httptransport "artifact-registry/internal/transport/http"
)

// Application объединяет сервисы ядра, безопасность, транспорт и инфраструктурные адаптеры.
type Application struct {
	Config     *config.Config
	BlobStore  storage.BlobStore
	DB         *database.PostgresDB
	Engine     *domain.RepositoryEngine
	AuditLog   *audit.Logger
	OCIHandler *docker.Handler
	NPMHandler *npm.Handler
	HTTPServer *http.Server
}

// NewApplication инициализирует все слои приложения.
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

	engine := domain.NewRepositoryEngine(db, store)
	enforcer := rbac.NewEnforcer(cfg.Security.AllowAnonymousRead)
	auditLog := audit.NewLogger(db, 1024)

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

	handler := httptransport.NewRouter(db, engine, enforcer, auditLog, ociHTTPHandler, npmHTTPHandler)

	httpSrv := &http.Server{
		Addr:              fmt.Sprintf("%s:%d", cfg.Server.Host, cfg.Server.Port),
		Handler:           handler,
		ReadHeaderTimeout: cfg.Server.ReadTimeout,
		ReadTimeout:       cfg.Server.ReadTimeout,
		WriteTimeout:      cfg.Server.WriteTimeout,
	}

	return &Application{
		Config:     cfg,
		BlobStore:  store,
		DB:         db,
		Engine:     engine,
		AuditLog:   auditLog,
		OCIHandler: ociHandler,
		NPMHandler: npmHandler,
		HTTPServer: httpSrv,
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

	admin := &domain.User{
		Username:           cfg.Username,
		PasswordHash:       hash,
		Email:              cfg.Email,
		Role:               domain.RoleAdmin,
		IsActive:           true,
		MustChangePassword: true,
	}

	if err := db.CreateUser(ctx, admin); err != nil {
		return fmt.Errorf("create bootstrap admin: %w", err)
	}

	log.Printf("[SECURITY] Создан администратор по умолчанию '%s'. Требуется смена пароля при первом входе.", cfg.Username)
	return nil
}

// Close корректно останавливает воркеры и закрывает соединения.
func (a *Application) Close() {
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

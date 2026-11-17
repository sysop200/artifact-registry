package database

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"artifact-registry/internal/config"
	"artifact-registry/internal/domain"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresDB управляет пулом соединений к PostgreSQL.
type PostgresDB struct {
	Pool *pgxpool.Pool
}

// OCIManifest описывает метаданные контейнерного манифеста в БД.
type OCIManifest struct {
	ID           uuid.UUID
	RepositoryID uuid.UUID
	ImageName    string
	Reference    string
	Digest       string
	MediaType    string
	SizeBytes    int64
	BlobSHA256   string
	CreatedAt    time.Time
}

// NPMPackageVersion описывает опубликованную версию NPM-пакета в БД.
type NPMPackageVersion struct {
	ID              uuid.UUID
	RepositoryID    uuid.UUID
	PackageName     string
	Version         string
	DistTag         string
	TarballFilename string
	BlobSHA256      string
	MetadataJSON    []byte
	CreatedAt       time.Time
}

// NewPostgresDB создает пул соединений и инициализирует схему БД.
func NewPostgresDB(ctx context.Context, cfg config.DatabaseConfig) (*PostgresDB, error) {
	connStr := fmt.Sprintf(
		"postgres://%s:%s@%s:%d/%s?sslmode=%s&pool_max_conns=%d&pool_min_conns=%d",
		cfg.User, cfg.Password, cfg.Host, cfg.Port, cfg.DBName, cfg.SSLMode, cfg.MaxOpenConns, cfg.MaxIdleConns,
	)

	poolConfig, err := pgxpool.ParseConfig(connStr)
	if err != nil {
		return nil, fmt.Errorf("parse postgres config: %w", err)
	}

	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		return nil, fmt.Errorf("create postgres connection pool: %w", err)
	}

	if err := pool.Ping(ctx); err != nil {
		return nil, fmt.Errorf("ping postgres: %w", err)
	}

	db := &PostgresDB{Pool: pool}
	if err := db.initSchema(ctx); err != nil {
		return nil, fmt.Errorf("init schema: %w", err)
	}

	return db, nil
}

// initSchema создает и обновляет необходимые таблицы при старте сервиса.
func (db *PostgresDB) initSchema(ctx context.Context) error {
	schema := `
	CREATE TABLE IF NOT EXISTS repositories (
		id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
		key VARCHAR(64) UNIQUE NOT NULL,
		format VARCHAR(32) NOT NULL,
		type VARCHAR(16) NOT NULL,
		is_immutable BOOLEAN NOT NULL DEFAULT FALSE,
		allow_anonymous BOOLEAN NOT NULL DEFAULT TRUE,
		upstream_url TEXT NOT NULL DEFAULT '',
		group_member_keys TEXT[] DEFAULT '{}',
		created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
	);

	ALTER TABLE repositories ADD COLUMN IF NOT EXISTS allow_anonymous BOOLEAN NOT NULL DEFAULT TRUE;

	CREATE TABLE IF NOT EXISTS artifacts (
		id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
		sha256_hash VARCHAR(64) UNIQUE NOT NULL,
		md5_hash VARCHAR(32) NOT NULL,
		size_bytes BIGINT NOT NULL,
		storage_path TEXT NOT NULL,
		created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
	);

	CREATE TABLE IF NOT EXISTS repository_artifacts (
		id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
		repository_id UUID NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
		artifact_id UUID NOT NULL REFERENCES artifacts(id) ON DELETE RESTRICT,
		path TEXT NOT NULL,
		created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		CONSTRAINT uq_repo_artifact_path UNIQUE (repository_id, path)
	);

	CREATE INDEX IF NOT EXISTS idx_repo_artifacts_repo_id ON repository_artifacts(repository_id);
	CREATE INDEX IF NOT EXISTS idx_repo_artifacts_path ON repository_artifacts(path);

	CREATE TABLE IF NOT EXISTS users (
		id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
		username VARCHAR(64) UNIQUE NOT NULL,
		password_hash TEXT NOT NULL,
		email VARCHAR(255) NOT NULL,
		role VARCHAR(32) NOT NULL,
		is_active BOOLEAN NOT NULL DEFAULT TRUE,
		must_change_password BOOLEAN NOT NULL DEFAULT FALSE,
		created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
	);

	CREATE TABLE IF NOT EXISTS tokens (
		id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
		user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		name VARCHAR(128) NOT NULL,
		token_hash VARCHAR(64) UNIQUE NOT NULL,
		role VARCHAR(32) NOT NULL,
		expires_at TIMESTAMPTZ,
		created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
	);

	CREATE INDEX IF NOT EXISTS idx_tokens_hash ON tokens(token_hash);

	CREATE TABLE IF NOT EXISTS audit_logs (
		id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
		timestamp TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		actor_id UUID,
		actor_username VARCHAR(64) NOT NULL,
		action VARCHAR(32) NOT NULL,
		repository_key VARCHAR(64) NOT NULL DEFAULT '',
		artifact_sha256 VARCHAR(64) NOT NULL DEFAULT '',
		path TEXT NOT NULL DEFAULT '',
		client_ip VARCHAR(64) NOT NULL DEFAULT '',
		user_agent TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_audit_logs_timestamp ON audit_logs(timestamp DESC);
	CREATE INDEX IF NOT EXISTS idx_audit_logs_actor ON audit_logs(actor_username);
	CREATE INDEX IF NOT EXISTS idx_audit_logs_repo ON audit_logs(repository_key);

	CREATE TABLE IF NOT EXISTS oci_manifests (
		id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
		repository_id UUID NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
		image_name TEXT NOT NULL,
		reference TEXT NOT NULL,
		digest VARCHAR(71) NOT NULL,
		media_type TEXT NOT NULL,
		size_bytes BIGINT NOT NULL,
		blob_sha256 VARCHAR(64) NOT NULL,
		created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		CONSTRAINT uq_oci_manifest_ref UNIQUE (repository_id, image_name, reference)
	);

	CREATE INDEX IF NOT EXISTS idx_oci_manifests_digest ON oci_manifests(repository_id, image_name, digest);

	-- Таблица версий пакетов NPM Registry
	CREATE TABLE IF NOT EXISTS npm_packages (
		id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
		repository_id UUID NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
		package_name TEXT NOT NULL,
		version VARCHAR(128) NOT NULL,
		dist_tag VARCHAR(64) NOT NULL DEFAULT 'latest',
		tarball_filename TEXT NOT NULL,
		blob_sha256 VARCHAR(64) NOT NULL,
		metadata_json JSONB NOT NULL,
		created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		CONSTRAINT uq_npm_pkg_version UNIQUE (repository_id, package_name, version)
	);

	CREATE INDEX IF NOT EXISTS idx_npm_packages_name ON npm_packages(repository_id, package_name);
	CREATE INDEX IF NOT EXISTS idx_npm_packages_tarball ON npm_packages(repository_id, package_name, tarball_filename);
	`
	_, err := db.Pool.Exec(ctx, schema)
	return err
}

// GetRepositoryByKey находит репозиторий по ключу.
func (db *PostgresDB) GetRepositoryByKey(ctx context.Context, key string) (*domain.Repository, error) {
	row := db.Pool.QueryRow(ctx, `
		SELECT id, key, format, type, is_immutable, allow_anonymous, upstream_url, group_member_keys, created_at, updated_at
		FROM repositories WHERE key = $1
	`, key)

	var repo domain.Repository
	err := row.Scan(
		&repo.ID, &repo.Key, &repo.Format, &repo.Type,
		&repo.IsImmutable, &repo.AllowAnonymous, &repo.UpstreamURL, &repo.GroupMemberKeys,
		&repo.CreatedAt, &repo.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrRepositoryNotFound
		}
		return nil, fmt.Errorf("query repository: %w", err)
	}

	return &repo, nil
}

// ListRepositories возвращает список всех настроенных репозиториев.
func (db *PostgresDB) ListRepositories(ctx context.Context) ([]domain.Repository, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT id, key, format, type, is_immutable, allow_anonymous, upstream_url, group_member_keys, created_at, updated_at
		FROM repositories ORDER BY key ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("list repositories: %w", err)
	}
	defer rows.Close()

	var repos []domain.Repository
	for rows.Next() {
		var r domain.Repository
		if err := rows.Scan(
			&r.ID, &r.Key, &r.Format, &r.Type,
			&r.IsImmutable, &r.AllowAnonymous, &r.UpstreamURL, &r.GroupMemberKeys,
			&r.CreatedAt, &r.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan repository row: %w", err)
		}
		repos = append(repos, r)
	}
	return repos, rows.Err()
}

// CreateRepository сохраняет конфигурацию нового репозитория.
func (db *PostgresDB) CreateRepository(ctx context.Context, repo *domain.Repository) error {
	if repo.ID == uuid.Nil {
		repo.ID = uuid.New()
	}
	now := time.Now().UTC()
	repo.CreatedAt = now
	repo.UpdatedAt = now

	_, err := db.Pool.Exec(ctx, `
		INSERT INTO repositories (id, key, format, type, is_immutable, allow_anonymous, upstream_url, group_member_keys, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
	`, repo.ID, repo.Key, repo.Format, repo.Type, repo.IsImmutable, repo.AllowAnonymous, repo.UpstreamURL, repo.GroupMemberKeys, repo.CreatedAt, repo.UpdatedAt)
	if err != nil {
		return fmt.Errorf("insert repository: %w", err)
	}

	return nil
}

// LinkArtifactToRepository регистрирует физический блоб и связывает его с логическим путем репозитория в транзакции.
func (db *PostgresDB) LinkArtifactToRepository(ctx context.Context, repoID uuid.UUID, path string, art *domain.Artifact) error {
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var artifactID uuid.UUID
	err = tx.QueryRow(ctx, `
		INSERT INTO artifacts (id, sha256_hash, md5_hash, size_bytes, storage_path, created_at)
		VALUES ($1, $2, $3, $4, $5, NOW())
		ON CONFLICT (sha256_hash) DO UPDATE
		SET sha256_hash = EXCLUDED.sha256_hash
		RETURNING id
	`, art.ID, art.SHA256, art.MD5, art.SizeBytes, art.StoragePath).Scan(&artifactID)
	if err != nil {
		return fmt.Errorf("upsert artifact blob metadata: %w", err)
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO repository_artifacts (id, repository_id, artifact_id, path, created_at)
		VALUES ($1, $2, $3, $4, NOW())
		ON CONFLICT (repository_id, path) DO UPDATE
		SET artifact_id = EXCLUDED.artifact_id, created_at = NOW()
	`, uuid.New(), repoID, artifactID, path)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return domain.ErrArtifactAlreadyExists
		}
		return fmt.Errorf("link artifact to repository: %w", err)
	}

	return tx.Commit(ctx)
}

// GetArtifactByPath возвращает метаданные блоба по пути в репозитории.
func (db *PostgresDB) GetArtifactByPath(ctx context.Context, repoID uuid.UUID, path string) (*domain.Artifact, error) {
	row := db.Pool.QueryRow(ctx, `
		SELECT a.id, a.sha256_hash, a.md5_hash, a.size_bytes, a.storage_path, a.created_at
		FROM artifacts a
		INNER JOIN repository_artifacts ra ON ra.artifact_id = a.id
		WHERE ra.repository_id = $1 AND ra.path = $2
	`, repoID, path)

	var art domain.Artifact
	err := row.Scan(&art.ID, &art.SHA256, &art.MD5, &art.SizeBytes, &art.StoragePath, &art.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrArtifactNotFound
		}
		return nil, fmt.Errorf("get artifact by path: %w", err)
	}

	return &art, nil
}

// SaveOCIManifest сохраняет или обновляет манифест OCI с проверкой immutability.
func (db *PostgresDB) SaveOCIManifest(ctx context.Context, m *OCIManifest, isImmutable bool) error {
	if m.ID == uuid.Nil {
		m.ID = uuid.New()
	}

	if isImmutable {
		_, err := db.Pool.Exec(ctx, `
			INSERT INTO oci_manifests (id, repository_id, image_name, reference, digest, media_type, size_bytes, blob_sha256, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NOW())
		`, m.ID, m.RepositoryID, m.ImageName, m.Reference, m.Digest, m.MediaType, m.SizeBytes, m.BlobSHA256)
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return domain.ErrArtifactAlreadyExists
			}
			return fmt.Errorf("insert immutable oci manifest: %w", err)
		}
		return nil
	}

	_, err := db.Pool.Exec(ctx, `
		INSERT INTO oci_manifests (id, repository_id, image_name, reference, digest, media_type, size_bytes, blob_sha256, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NOW())
		ON CONFLICT (repository_id, image_name, reference) DO UPDATE
		SET digest = EXCLUDED.digest,
		    media_type = EXCLUDED.media_type,
		    size_bytes = EXCLUDED.size_bytes,
		    blob_sha256 = EXCLUDED.blob_sha256,
		    created_at = NOW()
	`, m.ID, m.RepositoryID, m.ImageName, m.Reference, m.Digest, m.MediaType, m.SizeBytes, m.BlobSHA256)
	if err != nil {
		return fmt.Errorf("upsert oci manifest: %w", err)
	}
	return nil
}

// GetOCIManifest ищет манифест по тегу (reference) или по его дайджесту (sha256:...).
func (db *PostgresDB) GetOCIManifest(ctx context.Context, repoID uuid.UUID, imageName, referenceOrDigest string) (*OCIManifest, error) {
	row := db.Pool.QueryRow(ctx, `
		SELECT id, repository_id, image_name, reference, digest, media_type, size_bytes, blob_sha256, created_at
		FROM oci_manifests
		WHERE repository_id = $1 AND image_name = $2 AND (reference = $3 OR digest = $3)
		LIMIT 1
	`, repoID, imageName, referenceOrDigest)

	var m OCIManifest
	err := row.Scan(&m.ID, &m.RepositoryID, &m.ImageName, &m.Reference, &m.Digest, &m.MediaType, &m.SizeBytes, &m.BlobSHA256, &m.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrArtifactNotFound
		}
		return nil, fmt.Errorf("get oci manifest: %w", err)
	}
	return &m, nil
}

// SaveNPMPackageVersion сохраняет метаданные версии NPM-пакета с проверкой immutability.
func (db *PostgresDB) SaveNPMPackageVersion(ctx context.Context, pkg *NPMPackageVersion, isImmutable bool) error {
	if pkg.ID == uuid.Nil {
		pkg.ID = uuid.New()
	}

	if isImmutable {
		_, err := db.Pool.Exec(ctx, `
			INSERT INTO npm_packages (id, repository_id, package_name, version, dist_tag, tarball_filename, blob_sha256, metadata_json, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NOW())
		`, pkg.ID, pkg.RepositoryID, pkg.PackageName, pkg.Version, pkg.DistTag, pkg.TarballFilename, pkg.BlobSHA256, pkg.MetadataJSON)
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return domain.ErrArtifactAlreadyExists
			}
			return fmt.Errorf("insert immutable npm package: %w", err)
		}
		return nil
	}

	_, err := db.Pool.Exec(ctx, `
		INSERT INTO npm_packages (id, repository_id, package_name, version, dist_tag, tarball_filename, blob_sha256, metadata_json, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NOW())
		ON CONFLICT (repository_id, package_name, version) DO UPDATE
		SET dist_tag = EXCLUDED.dist_tag,
		    tarball_filename = EXCLUDED.tarball_filename,
		    blob_sha256 = EXCLUDED.blob_sha256,
		    metadata_json = EXCLUDED.metadata_json,
		    created_at = NOW()
	`, pkg.ID, pkg.RepositoryID, pkg.PackageName, pkg.Version, pkg.DistTag, pkg.TarballFilename, pkg.BlobSHA256, pkg.MetadataJSON)
	if err != nil {
		return fmt.Errorf("upsert npm package: %w", err)
	}
	return nil
}

// ListNPMPackageVersions возвращает все сохраненные версии указанного пакета в репозитории.
func (db *PostgresDB) ListNPMPackageVersions(ctx context.Context, repoID uuid.UUID, packageName string) ([]NPMPackageVersion, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT id, repository_id, package_name, version, dist_tag, tarball_filename, blob_sha256, metadata_json, created_at
		FROM npm_packages
		WHERE repository_id = $1 AND package_name = $2
		ORDER BY created_at ASC
	`, repoID, packageName)
	if err != nil {
		return nil, fmt.Errorf("list npm package versions: %w", err)
	}
	defer rows.Close()

	var list []NPMPackageVersion
	for rows.Next() {
		var p NPMPackageVersion
		if err := rows.Scan(&p.ID, &p.RepositoryID, &p.PackageName, &p.Version, &p.DistTag, &p.TarballFilename, &p.BlobSHA256, &p.MetadataJSON, &p.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan npm package row: %w", err)
		}
		list = append(list, p)
	}
	return list, rows.Err()
}

// GetNPMTarball возвращает запись о пакете по имени файла тарбола.
func (db *PostgresDB) GetNPMTarball(ctx context.Context, repoID uuid.UUID, packageName, tarballFilename string) (*NPMPackageVersion, error) {
	row := db.Pool.QueryRow(ctx, `
		SELECT id, repository_id, package_name, version, dist_tag, tarball_filename, blob_sha256, metadata_json, created_at
		FROM npm_packages
		WHERE repository_id = $1 AND package_name = $2 AND tarball_filename = $3
		LIMIT 1
	`, repoID, packageName, tarballFilename)

	var p NPMPackageVersion
	err := row.Scan(&p.ID, &p.RepositoryID, &p.PackageName, &p.Version, &p.DistTag, &p.TarballFilename, &p.BlobSHA256, &p.MetadataJSON, &p.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrArtifactNotFound
		}
		return nil, fmt.Errorf("get npm tarball: %w", err)
	}
	return &p, nil
}

// CountUsers возвращает количество пользователей в системе.
func (db *PostgresDB) CountUsers(ctx context.Context) (int, error) {
	var count int
	err := db.Pool.QueryRow(ctx, `SELECT COUNT(*) FROM users`).Scan(&count)
	return count, err
}

// CreateUser регистрирует нового пользователя.
func (db *PostgresDB) CreateUser(ctx context.Context, u *domain.User) error {
	if u.ID == uuid.Nil {
		u.ID = uuid.New()
	}
	now := time.Now().UTC()
	u.CreatedAt = now
	u.UpdatedAt = now

	_, err := db.Pool.Exec(ctx, `
		INSERT INTO users (id, username, password_hash, email, role, is_active, must_change_password, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
	`, u.ID, u.Username, u.PasswordHash, u.Email, u.Role, u.IsActive, u.MustChangePassword, u.CreatedAt, u.UpdatedAt)
	if err != nil {
		return fmt.Errorf("insert user: %w", err)
	}
	return nil
}

// GetUserByUsername ищет пользователя по логину.
func (db *PostgresDB) GetUserByUsername(ctx context.Context, username string) (*domain.User, error) {
	row := db.Pool.QueryRow(ctx, `
		SELECT id, username, password_hash, email, role, is_active, must_change_password, created_at, updated_at
		FROM users WHERE username = $1
	`, username)

	var u domain.User
	err := row.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Email, &u.Role, &u.IsActive, &u.MustChangePassword, &u.CreatedAt, &u.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrUnauthorized
		}
		return nil, fmt.Errorf("query user: %w", err)
	}
	return &u, nil
}

// UpdateUserPassword обновляет хэш пароля и сбрасывает флаг обязательной смены пароля.
func (db *PostgresDB) UpdateUserPassword(ctx context.Context, userID uuid.UUID, newPasswordHash string) error {
	_, err := db.Pool.Exec(ctx, `
		UPDATE users
		SET password_hash = $1, must_change_password = FALSE, updated_at = NOW()
		WHERE id = $2
	`, newPasswordHash, userID)
	if err != nil {
		return fmt.Errorf("update user password: %w", err)
	}
	return nil
}

// CreateToken сохраняет новый Personal Access Token.
func (db *PostgresDB) CreateToken(ctx context.Context, t *domain.Token) error {
	if t.ID == uuid.Nil {
		t.ID = uuid.New()
	}
	t.CreatedAt = time.Now().UTC()

	_, err := db.Pool.Exec(ctx, `
		INSERT INTO tokens (id, user_id, name, token_hash, role, expires_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`, t.ID, t.UserID, t.Name, t.TokenHash, t.Role, t.ExpiresAt, t.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert token: %w", err)
	}
	return nil
}

// GetActorByTokenHash находит токен и связанного активного пользователя.
func (db *PostgresDB) GetActorByTokenHash(ctx context.Context, tokenHash string) (*domain.Actor, error) {
	row := db.Pool.QueryRow(ctx, `
		SELECT u.id, u.username, t.role, u.must_change_password, u.is_active, t.expires_at
		FROM tokens t
		INNER JOIN users u ON u.id = t.user_id
		WHERE t.token_hash = $1
	`, tokenHash)

	var userID uuid.UUID
	var username string
	var role domain.Role
	var mustChange bool
	var isActive bool
	var expiresAt *time.Time

	if err := row.Scan(&userID, &username, &role, &mustChange, &isActive, &expiresAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrUnauthorized
		}
		return nil, fmt.Errorf("query token actor: %w", err)
	}

	if !isActive {
		return nil, domain.ErrForbidden
	}
	if expiresAt != nil && time.Now().UTC().After(*expiresAt) {
		return nil, domain.ErrUnauthorized
	}

	return &domain.Actor{
		UserID:             &userID,
		Username:           username,
		Role:               role,
		MustChangePassword: mustChange,
		IsAnonymous:        false,
	}, nil
}

// InsertAuditEvent записывает неизменяемое событие в журнал аудита.
func (db *PostgresDB) InsertAuditEvent(ctx context.Context, ev *domain.AuditEvent) error {
	_, err := db.Pool.Exec(ctx, `
		INSERT INTO audit_logs (id, timestamp, actor_id, actor_username, action, repository_key, artifact_sha256, path, client_ip, user_agent)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
	`, ev.ID, ev.Timestamp, ev.ActorID, ev.ActorUsername, ev.Action, ev.RepositoryKey, ev.ArtifactSHA256, ev.Path, ev.ClientIP, ev.UserAgent)
	return err
}

var _ = json.Marshal

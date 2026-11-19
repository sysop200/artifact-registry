package database

import (
	"context"
	"errors"
	"fmt"
	"strings"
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

// PyPIPackageFile описывает файл дистрибутива Python-пакета (.whl / .tar.gz) в БД.
type PyPIPackageFile struct {
	ID             uuid.UUID
	RepositoryID   uuid.UUID
	NormalizedName string
	RawName        string
	Version        string
	Filename       string
	RequiresPython string
	BlobSHA256     string
	SizeBytes      int64
	CreatedAt      time.Time
}

// NuGetPackage описывает опубликованную версию пакета NuGet (.nupkg) в БД.
type NuGetPackage struct {
	ID                uuid.UUID
	RepositoryID      uuid.UUID
	NormalizedID      string
	OriginalID        string
	NormalizedVersion string
	OriginalVersion   string
	NuspecXML         string
	BlobSHA256        string
	SizeBytes         int64
	CreatedAt         time.Time
}

// HelmChart описывает опубликованную версию чарта Kubernetes в БД.
type HelmChart struct {
	ID           uuid.UUID
	RepositoryID uuid.UUID
	ChartName    string
	Version      string
	AppVersion   string
	Description  string
	Filename     string
	DigestSHA256 string
	SizeBytes    int64
	CreatedAt    time.Time
}

// MavenArtifact описывает артефакт или файл метаданных в репозитории Maven 2/3.
type MavenArtifact struct {
	ID           uuid.UUID
	RepositoryID uuid.UUID
	ArtifactPath string
	IsSnapshot   bool
	BlobSHA256   string
	BlobMD5      string
	SizeBytes    int64
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// APTPackage описывает загруженный .deb пакет в репозитории APT.
type APTPackage struct {
	ID            uuid.UUID
	RepositoryID  uuid.UUID
	Distribution  string
	Component     string
	Architecture  string
	PackageName   string
	Version       string
	PoolPath      string
	ControlStanza string
	BlobSHA256    string
	BlobMD5       string
	SizeBytes     int64
	CreatedAt     time.Time
}

// APTReleaseIndex хранит сгенерированные и подписанные индексные файлы APT для дистрибутива.
type APTReleaseIndex struct {
	RepositoryID    uuid.UUID
	Distribution    string
	Component       string
	Architecture    string
	PackagesPlain   []byte
	PackagesGz      []byte
	ReleasePlain    []byte
	ReleaseGPG      []byte
	InReleaseSigned []byte
	UpdatedAt       time.Time
}

// RPMPackage описывает загруженный .rpm пакет в репозитории YUM/DNF.
type RPMPackage struct {
	ID           uuid.UUID
	RepositoryID uuid.UUID
	Name         string
	Epoch        int
	Version      string
	Release      string
	Arch         string
	Summary      string
	Description  string
	Filename     string
	BlobSHA256   string
	SizeBytes    int64
	CreatedAt    time.Time
}

// RPMRepoMetadata хранит сгенерированные и GPG-подписанные файлы repodata/ для DNF/YUM.
type RPMRepoMetadata struct {
	RepositoryID  uuid.UUID
	RepomdXML     []byte
	RepomdAsc     []byte
	PrimaryXMLGz  []byte
	PrimarySHA256 string
	UpdatedAt     time.Time
}

// RepositoryArtifactItem описывает элемент списка артефактов репозитория для Web UI.
type RepositoryArtifactItem struct {
	Path      string    `json:"path"`
	SHA256    string    `json:"sha256"`
	MD5       string    `json:"md5"`
	SizeBytes int64     `json:"size_bytes"`
	CreatedAt time.Time `json:"created_at"`
}

// ListRepositoryArtifacts возвращает список артефактов репозитория (объединяя общую таблицу привязок и OCI-манифесты).
func (db *PostgresDB) ListRepositoryArtifacts(ctx context.Context, repoID uuid.UUID, limit int) ([]RepositoryArtifactItem, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}

	rows, err := db.Pool.Query(ctx, `
		SELECT path, sha256, md5, size_bytes, created_at FROM (
			SELECT ra.path AS path, a.storage_path AS sha256, a.md5_hash AS md5, a.size_bytes AS size_bytes, ra.created_at AS created_at
			FROM repository_artifacts ra
			JOIN artifacts a ON a.id = ra.artifact_id
			WHERE ra.repository_id = $1
			UNION ALL
			SELECT (image_name || ':' || reference) AS path, blob_sha256 AS sha256, '' AS md5, size_bytes, created_at
			FROM oci_manifests
			WHERE repository_id = $1
		) AS items
		ORDER BY created_at DESC
		LIMIT $2
	`, repoID, limit)
	if err != nil {
		return nil, fmt.Errorf("list repository artifacts: %w", err)
	}
	defer rows.Close()

	var items []RepositoryArtifactItem
	for rows.Next() {
		var it RepositoryArtifactItem
		if err := rows.Scan(&it.Path, &it.SHA256, &it.MD5, &it.SizeBytes, &it.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan repository artifact item: %w", err)
		}
		items = append(items, it)
	}
	return items, rows.Err()
}

// ListUsers возвращает список всех учетных записей (без хэшей паролей) для панели администрирования.
func (db *PostgresDB) ListUsers(ctx context.Context) ([]domain.User, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT id, username, email, role, is_active, must_change_password, created_at, updated_at
		FROM users
		ORDER BY username ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()

	var users []domain.User
	for rows.Next() {
		var u domain.User
		if err := rows.Scan(&u.ID, &u.Username, &u.Email, &u.Role, &u.IsActive, &u.MustChangePassword, &u.CreatedAt, &u.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan user row: %w", err)
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

// ListAuditLogs возвращает последние события журнала аудита с опциональной фильтрацией по репозиторию и пользователю.
func (db *PostgresDB) ListAuditLogs(ctx context.Context, repoKey, actorUsername string, limit int) ([]domain.AuditEvent, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}

	rows, err := db.Pool.Query(ctx, `
		SELECT id, timestamp, actor_id, actor_username, action, repository_key, artifact_sha256, path, client_ip, user_agent
		FROM audit_logs
		WHERE ($1 = '' OR repository_key = $1)
		  AND ($2 = '' OR actor_username = $2)
		ORDER BY timestamp DESC
		LIMIT $3
	`, strings.TrimSpace(repoKey), strings.TrimSpace(actorUsername), limit)
	if err != nil {
		return nil, fmt.Errorf("list audit logs: %w", err)
	}
	defer rows.Close()

	var events []domain.AuditEvent
	for rows.Next() {
		var ev domain.AuditEvent
		if err := rows.Scan(
			&ev.ID, &ev.Timestamp, &ev.ActorID, &ev.ActorUsername,
			&ev.Action, &ev.RepositoryKey, &ev.ArtifactSHA256, &ev.Path,
			&ev.ClientIP, &ev.UserAgent,
		); err != nil {
			return nil, fmt.Errorf("scan audit log row: %w", err)
		}
		events = append(events, ev)
	}
	return events, rows.Err()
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

	CREATE TABLE IF NOT EXISTS pypi_packages (
		id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
		repository_id UUID NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
		normalized_name VARCHAR(255) NOT NULL,
		raw_name VARCHAR(255) NOT NULL,
		version VARCHAR(128) NOT NULL,
		filename TEXT NOT NULL,
		requires_python TEXT NOT NULL DEFAULT '',
		blob_sha256 VARCHAR(64) NOT NULL,
		size_bytes BIGINT NOT NULL,
		created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		CONSTRAINT uq_pypi_pkg_filename UNIQUE (repository_id, normalized_name, filename)
	);

	CREATE INDEX IF NOT EXISTS idx_pypi_packages_norm_name ON pypi_packages(repository_id, normalized_name);

	-- Таблица пакетов NuGet (v3 flatcontainer и публикация v2/package)
	CREATE TABLE IF NOT EXISTS nuget_packages (
		id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
		repository_id UUID NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
		normalized_id VARCHAR(255) NOT NULL,
		original_id VARCHAR(255) NOT NULL,
		normalized_version VARCHAR(128) NOT NULL,
		original_version VARCHAR(128) NOT NULL,
		nuspec_xml TEXT NOT NULL DEFAULT '',
		blob_sha256 VARCHAR(64) NOT NULL,
		size_bytes BIGINT NOT NULL,
		created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		CONSTRAINT uq_nuget_pkg_version UNIQUE (repository_id, normalized_id, normalized_version)
	);

	CREATE INDEX IF NOT EXISTS idx_nuget_packages_id ON nuget_packages(repository_id, normalized_id);

	-- Таблица чартов Helm (index.yaml и архивы .tgz)
	CREATE TABLE IF NOT EXISTS helm_charts (
		id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
		repository_id UUID NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
		chart_name VARCHAR(128) NOT NULL,
		version VARCHAR(128) NOT NULL,
		app_version VARCHAR(128) NOT NULL DEFAULT '',
		description TEXT NOT NULL DEFAULT '',
		filename TEXT NOT NULL,
		digest_sha256 VARCHAR(64) NOT NULL,
		size_bytes BIGINT NOT NULL,
		created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		CONSTRAINT uq_helm_chart_version UNIQUE (repository_id, chart_name, version)
	);

	CREATE INDEX IF NOT EXISTS idx_helm_charts_repo ON helm_charts(repository_id, chart_name);
	CREATE INDEX IF NOT EXISTS idx_helm_charts_filename ON helm_charts(repository_id, filename);

	-- Таблица артефактов Maven 2/3 (.jar, .pom, maven-metadata.xml и контрольные суммы)
	CREATE TABLE IF NOT EXISTS maven_artifacts (
		id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
		repository_id UUID NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
		artifact_path TEXT NOT NULL,
		is_snapshot BOOLEAN NOT NULL DEFAULT FALSE,
		blob_sha256 VARCHAR(64) NOT NULL,
		blob_md5 VARCHAR(32) NOT NULL,
		size_bytes BIGINT NOT NULL,
		created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		CONSTRAINT uq_maven_artifact_path UNIQUE (repository_id, artifact_path)
	);

	CREATE INDEX IF NOT EXISTS idx_maven_artifacts_path ON maven_artifacts(repository_id, artifact_path);

	-- Таблица пакетов Debian / Astra Linux (.deb)
	CREATE TABLE IF NOT EXISTS apt_packages (
		id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
		repository_id UUID NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
		distribution VARCHAR(64) NOT NULL DEFAULT 'stable',
		component VARCHAR(64) NOT NULL DEFAULT 'main',
		architecture VARCHAR(32) NOT NULL,
		package_name VARCHAR(255) NOT NULL,
		version VARCHAR(128) NOT NULL,
		pool_path TEXT NOT NULL,
		control_stanza TEXT NOT NULL,
		blob_sha256 VARCHAR(64) NOT NULL,
		blob_md5 VARCHAR(32) NOT NULL,
		size_bytes BIGINT NOT NULL,
		created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		CONSTRAINT uq_apt_pkg_version UNIQUE (repository_id, distribution, component, architecture, package_name, version)
	);

	CREATE INDEX IF NOT EXISTS idx_apt_packages_lookup ON apt_packages(repository_id, distribution, component, architecture);
	CREATE INDEX IF NOT EXISTS idx_apt_packages_pool ON apt_packages(repository_id, pool_path);

	-- Таблица сгенерированных и GPG-подписанных индексов APT (Packages, Release, InRelease)
	CREATE TABLE IF NOT EXISTS apt_release_indexes (
		repository_id UUID NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
		distribution VARCHAR(64) NOT NULL,
		component VARCHAR(64) NOT NULL,
		architecture VARCHAR(32) NOT NULL,
		packages_plain BYTEA NOT NULL,
		packages_gz BYTEA NOT NULL,
		release_plain BYTEA NOT NULL,
		release_gpg BYTEA NOT NULL,
		inrelease_signed BYTEA NOT NULL,
		updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		PRIMARY KEY (repository_id, distribution, component, architecture)
	);
	-- Таблица пакетов RPM (RHEL / Rocky / Fedora / РЕД ОС)
	CREATE TABLE IF NOT EXISTS rpm_packages (
		id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
		repository_id UUID NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
		name VARCHAR(255) NOT NULL,
		epoch INTEGER NOT NULL DEFAULT 0,
		version VARCHAR(128) NOT NULL,
		release VARCHAR(128) NOT NULL,
		arch VARCHAR(32) NOT NULL,
		summary TEXT NOT NULL DEFAULT '',
		description TEXT NOT NULL DEFAULT '',
		filename TEXT NOT NULL,
		blob_sha256 VARCHAR(64) NOT NULL,
		size_bytes BIGINT NOT NULL,
		created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		CONSTRAINT uq_rpm_pkg_nevra UNIQUE (repository_id, name, epoch, version, release, arch)
	);

	CREATE INDEX IF NOT EXISTS idx_rpm_packages_repo ON rpm_packages(repository_id, name);
	CREATE INDEX IF NOT EXISTS idx_rpm_packages_filename ON rpm_packages(repository_id, filename);

	-- Таблица сгенерированных метаданных repodata/ (repomd.xml, repomd.xml.asc, primary.xml.gz)
	CREATE TABLE IF NOT EXISTS rpm_repo_metadata (
		repository_id UUID PRIMARY KEY REFERENCES repositories(id) ON DELETE CASCADE,
		repomd_xml BYTEA NOT NULL,
		repomd_asc BYTEA NOT NULL,
		primary_xml_gz BYTEA NOT NULL,
		primary_sha256 VARCHAR(64) NOT NULL,
		updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
	);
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

// SavePyPIPackageFile сохраняет метаданные файла дистрибутива PyPI с проверкой immutability.
func (db *PostgresDB) SavePyPIPackageFile(ctx context.Context, f *PyPIPackageFile, isImmutable bool) error {
	if f.ID == uuid.Nil {
		f.ID = uuid.New()
	}

	if isImmutable {
		_, err := db.Pool.Exec(ctx, `
			INSERT INTO pypi_packages (id, repository_id, normalized_name, raw_name, version, filename, requires_python, blob_sha256, size_bytes, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, NOW())
		`, f.ID, f.RepositoryID, f.NormalizedName, f.RawName, f.Version, f.Filename, f.RequiresPython, f.BlobSHA256, f.SizeBytes)
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return domain.ErrArtifactAlreadyExists
			}
			return fmt.Errorf("insert immutable pypi package file: %w", err)
		}
		return nil
	}

	_, err := db.Pool.Exec(ctx, `
		INSERT INTO pypi_packages (id, repository_id, normalized_name, raw_name, version, filename, requires_python, blob_sha256, size_bytes, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, NOW())
		ON CONFLICT (repository_id, normalized_name, filename) DO UPDATE
		SET version = EXCLUDED.version,
		    requires_python = EXCLUDED.requires_python,
		    blob_sha256 = EXCLUDED.blob_sha256,
		    size_bytes = EXCLUDED.size_bytes,
		    created_at = NOW()
	`, f.ID, f.RepositoryID, f.NormalizedName, f.RawName, f.Version, f.Filename, f.RequiresPython, f.BlobSHA256, f.SizeBytes)
	if err != nil {
		return fmt.Errorf("upsert pypi package file: %w", err)
	}
	return nil
}

// ListPyPIProjects возвращает список всех нормализованных имен пакетов в репозитории.
func (db *PostgresDB) ListPyPIProjects(ctx context.Context, repoID uuid.UUID) ([]string, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT DISTINCT normalized_name
		FROM pypi_packages
		WHERE repository_id = $1
		ORDER BY normalized_name ASC
	`, repoID)
	if err != nil {
		return nil, fmt.Errorf("list pypi projects: %w", err)
	}
	defer rows.Close()

	var projects []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan pypi project name: %w", err)
		}
		projects = append(projects, name)
	}
	return projects, rows.Err()
}

// ListPyPIPackageFiles возвращает все файлы дистрибутива для указанного пакета PyPI.
func (db *PostgresDB) ListPyPIPackageFiles(ctx context.Context, repoID uuid.UUID, normalizedName string) ([]PyPIPackageFile, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT id, repository_id, normalized_name, raw_name, version, filename, requires_python, blob_sha256, size_bytes, created_at
		FROM pypi_packages
		WHERE repository_id = $1 AND normalized_name = $2
		ORDER BY created_at ASC
	`, repoID, normalizedName)
	if err != nil {
		return nil, fmt.Errorf("list pypi package files: %w", err)
	}
	defer rows.Close()

	var files []PyPIPackageFile
	for rows.Next() {
		var f PyPIPackageFile
		if err := rows.Scan(&f.ID, &f.RepositoryID, &f.NormalizedName, &f.RawName, &f.Version, &f.Filename, &f.RequiresPython, &f.BlobSHA256, &f.SizeBytes, &f.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan pypi file row: %w", err)
		}
		files = append(files, f)
	}
	return files, rows.Err()
}

// GetPyPIPackageFile возвращает метаданные конкретного файла дистрибутива PyPI.
func (db *PostgresDB) GetPyPIPackageFile(ctx context.Context, repoID uuid.UUID, normalizedName, filename string) (*PyPIPackageFile, error) {
	row := db.Pool.QueryRow(ctx, `
		SELECT id, repository_id, normalized_name, raw_name, version, filename, requires_python, blob_sha256, size_bytes, created_at
		FROM pypi_packages
		WHERE repository_id = $1 AND normalized_name = $2 AND filename = $3
		LIMIT 1
	`, repoID, normalizedName, filename)

	var f PyPIPackageFile
	err := row.Scan(&f.ID, &f.RepositoryID, &f.NormalizedName, &f.RawName, &f.Version, &f.Filename, &f.RequiresPython, &f.BlobSHA256, &f.SizeBytes, &f.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrArtifactNotFound
		}
		return nil, fmt.Errorf("get pypi package file: %w", err)
	}
	return &f, nil
}

// SaveNuGetPackage сохраняет метаданные пакета NuGet с проверкой immutability.
func (db *PostgresDB) SaveNuGetPackage(ctx context.Context, pkg *NuGetPackage, isImmutable bool) error {
	if pkg.ID == uuid.Nil {
		pkg.ID = uuid.New()
	}

	if isImmutable {
		_, err := db.Pool.Exec(ctx, `
			INSERT INTO nuget_packages (id, repository_id, normalized_id, original_id, normalized_version, original_version, nuspec_xml, blob_sha256, size_bytes, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, NOW())
		`, pkg.ID, pkg.RepositoryID, pkg.NormalizedID, pkg.OriginalID, pkg.NormalizedVersion, pkg.OriginalVersion, pkg.NuspecXML, pkg.BlobSHA256, pkg.SizeBytes)
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return domain.ErrArtifactAlreadyExists
			}
			return fmt.Errorf("insert immutable nuget package: %w", err)
		}
		return nil
	}

	_, err := db.Pool.Exec(ctx, `
		INSERT INTO nuget_packages (id, repository_id, normalized_id, original_id, normalized_version, original_version, nuspec_xml, blob_sha256, size_bytes, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, NOW())
		ON CONFLICT (repository_id, normalized_id, normalized_version) DO UPDATE
		SET original_id = EXCLUDED.original_id,
		    original_version = EXCLUDED.original_version,
		    nuspec_xml = EXCLUDED.nuspec_xml,
		    blob_sha256 = EXCLUDED.blob_sha256,
		    size_bytes = EXCLUDED.size_bytes,
		    created_at = NOW()
	`, pkg.ID, pkg.RepositoryID, pkg.NormalizedID, pkg.OriginalID, pkg.NormalizedVersion, pkg.OriginalVersion, pkg.NuspecXML, pkg.BlobSHA256, pkg.SizeBytes)
	if err != nil {
		return fmt.Errorf("upsert nuget package: %w", err)
	}
	return nil
}

// ListNuGetVersions возвращает список всех нормализованных версий пакета NuGet.
func (db *PostgresDB) ListNuGetVersions(ctx context.Context, repoID uuid.UUID, normalizedID string) ([]string, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT normalized_version
		FROM nuget_packages
		WHERE repository_id = $1 AND normalized_id = $2
		ORDER BY created_at ASC
	`, repoID, normalizedID)
	if err != nil {
		return nil, fmt.Errorf("list nuget versions: %w", err)
	}
	defer rows.Close()

	var versions []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, fmt.Errorf("scan nuget version: %w", err)
		}
		versions = append(versions, v)
	}
	return versions, rows.Err()
}

// GetNuGetPackage возвращает конкретную версию пакета NuGet.
func (db *PostgresDB) GetNuGetPackage(ctx context.Context, repoID uuid.UUID, normalizedID, normalizedVersion string) (*NuGetPackage, error) {
	row := db.Pool.QueryRow(ctx, `
		SELECT id, repository_id, normalized_id, original_id, normalized_version, original_version, nuspec_xml, blob_sha256, size_bytes, created_at
		FROM nuget_packages
		WHERE repository_id = $1 AND normalized_id = $2 AND normalized_version = $3
		LIMIT 1
	`, repoID, normalizedID, normalizedVersion)

	var p NuGetPackage
	err := row.Scan(&p.ID, &p.RepositoryID, &p.NormalizedID, &p.OriginalID, &p.NormalizedVersion, &p.OriginalVersion, &p.NuspecXML, &p.BlobSHA256, &p.SizeBytes, &p.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrArtifactNotFound
		}
		return nil, fmt.Errorf("get nuget package: %w", err)
	}
	return &p, nil
}

// SaveHelmChart сохраняет метаданные чарта Helm с проверкой правила immutability.
func (db *PostgresDB) SaveHelmChart(ctx context.Context, c *HelmChart, isImmutable bool) error {
	if c.ID == uuid.Nil {
		c.ID = uuid.New()
	}

	if isImmutable {
		_, err := db.Pool.Exec(ctx, `
			INSERT INTO helm_charts (id, repository_id, chart_name, version, app_version, description, filename, digest_sha256, size_bytes, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, NOW())
		`, c.ID, c.RepositoryID, c.ChartName, c.Version, c.AppVersion, c.Description, c.Filename, c.DigestSHA256, c.SizeBytes)
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return domain.ErrArtifactAlreadyExists
			}
			return fmt.Errorf("insert immutable helm chart: %w", err)
		}
		return nil
	}

	_, err := db.Pool.Exec(ctx, `
		INSERT INTO helm_charts (id, repository_id, chart_name, version, app_version, description, filename, digest_sha256, size_bytes, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, NOW())
		ON CONFLICT (repository_id, chart_name, version) DO UPDATE
		SET app_version = EXCLUDED.app_version,
		    description = EXCLUDED.description,
		    filename = EXCLUDED.filename,
		    digest_sha256 = EXCLUDED.digest_sha256,
		    size_bytes = EXCLUDED.size_bytes,
		    created_at = NOW()
	`, c.ID, c.RepositoryID, c.ChartName, c.Version, c.AppVersion, c.Description, c.Filename, c.DigestSHA256, c.SizeBytes)
	if err != nil {
		return fmt.Errorf("upsert helm chart: %w", err)
	}
	return nil
}

// ListHelmCharts возвращает все чарты репозитория для генерации index.yaml.
func (db *PostgresDB) ListHelmCharts(ctx context.Context, repoID uuid.UUID) ([]HelmChart, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT id, repository_id, chart_name, version, app_version, description, filename, digest_sha256, size_bytes, created_at
		FROM helm_charts
		WHERE repository_id = $1
		ORDER BY chart_name ASC, created_at DESC
	`, repoID)
	if err != nil {
		return nil, fmt.Errorf("list helm charts: %w", err)
	}
	defer rows.Close()

	var charts []HelmChart
	for rows.Next() {
		var c HelmChart
		if err := rows.Scan(&c.ID, &c.RepositoryID, &c.ChartName, &c.Version, &c.AppVersion, &c.Description, &c.Filename, &c.DigestSHA256, &c.SizeBytes, &c.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan helm chart row: %w", err)
		}
		charts = append(charts, c)
	}
	return charts, rows.Err()
}

// GetHelmChartByFilename находит запись чарта по имени .tgz файла.
func (db *PostgresDB) GetHelmChartByFilename(ctx context.Context, repoID uuid.UUID, filename string) (*HelmChart, error) {
	row := db.Pool.QueryRow(ctx, `
		SELECT id, repository_id, chart_name, version, app_version, description, filename, digest_sha256, size_bytes, created_at
		FROM helm_charts
		WHERE repository_id = $1 AND filename = $2
		LIMIT 1
	`, repoID, filename)

	var c HelmChart
	err := row.Scan(&c.ID, &c.RepositoryID, &c.ChartName, &c.Version, &c.AppVersion, &c.Description, &c.Filename, &c.DigestSHA256, &c.SizeBytes, &c.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrArtifactNotFound
		}
		return nil, fmt.Errorf("get helm chart by filename: %w", err)
	}
	return &c, nil
}

// SaveMavenArtifact сохраняет метаданные файла Maven с учетом immutability и исключения для SNAPSHOT/метаданных.
func (db *PostgresDB) SaveMavenArtifact(ctx context.Context, m *MavenArtifact, isImmutable bool) error {
	if m.ID == uuid.Nil {
		m.ID = uuid.New()
	}

	// В immutable-репозитории блокируем перезапись только финальных (не SNAPSHOT) артефактов
	if isImmutable && !m.IsSnapshot {
		_, err := db.Pool.Exec(ctx, `
			INSERT INTO maven_artifacts (id, repository_id, artifact_path, is_snapshot, blob_sha256, blob_md5, size_bytes, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, NOW(), NOW())
		`, m.ID, m.RepositoryID, m.ArtifactPath, m.IsSnapshot, m.BlobSHA256, m.BlobMD5, m.SizeBytes)
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return domain.ErrArtifactAlreadyExists
			}
			return fmt.Errorf("insert immutable maven artifact: %w", err)
		}
		return nil
	}

	_, err := db.Pool.Exec(ctx, `
		INSERT INTO maven_artifacts (id, repository_id, artifact_path, is_snapshot, blob_sha256, blob_md5, size_bytes, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, NOW(), NOW())
		ON CONFLICT (repository_id, artifact_path) DO UPDATE
		SET is_snapshot = EXCLUDED.is_snapshot,
		    blob_sha256 = EXCLUDED.blob_sha256,
		    blob_md5 = EXCLUDED.blob_md5,
		    size_bytes = EXCLUDED.size_bytes,
		    updated_at = NOW()
	`, m.ID, m.RepositoryID, m.ArtifactPath, m.IsSnapshot, m.BlobSHA256, m.BlobMD5, m.SizeBytes)
	if err != nil {
		return fmt.Errorf("upsert maven artifact: %w", err)
	}
	return nil
}

// GetMavenArtifact находит файл Maven по полному относительному пути в репозитории.
func (db *PostgresDB) GetMavenArtifact(ctx context.Context, repoID uuid.UUID, artifactPath string) (*MavenArtifact, error) {
	row := db.Pool.QueryRow(ctx, `
		SELECT id, repository_id, artifact_path, is_snapshot, blob_sha256, blob_md5, size_bytes, created_at, updated_at
		FROM maven_artifacts
		WHERE repository_id = $1 AND artifact_path = $2
		LIMIT 1
	`, repoID, artifactPath)

	var m MavenArtifact
	err := row.Scan(&m.ID, &m.RepositoryID, &m.ArtifactPath, &m.IsSnapshot, &m.BlobSHA256, &m.BlobMD5, &m.SizeBytes, &m.CreatedAt, &m.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrArtifactNotFound
		}
		return nil, fmt.Errorf("get maven artifact: %w", err)
	}
	return &m, nil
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

// SaveAPTPackage сохраняет метаданные .deb пакета с проверкой правила immutability.
func (db *PostgresDB) SaveAPTPackage(ctx context.Context, p *APTPackage, isImmutable bool) error {
	if p.ID == uuid.Nil {
		p.ID = uuid.New()
	}

	if isImmutable {
		_, err := db.Pool.Exec(ctx, `
			INSERT INTO apt_packages (id, repository_id, distribution, component, architecture, package_name, version, pool_path, control_stanza, blob_sha256, blob_md5, size_bytes, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, NOW())
		`, p.ID, p.RepositoryID, p.Distribution, p.Component, p.Architecture, p.PackageName, p.Version, p.PoolPath, p.ControlStanza, p.BlobSHA256, p.BlobMD5, p.SizeBytes)
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return domain.ErrArtifactAlreadyExists
			}
			return fmt.Errorf("insert immutable apt package: %w", err)
		}
		return nil
	}

	_, err := db.Pool.Exec(ctx, `
		INSERT INTO apt_packages (id, repository_id, distribution, component, architecture, package_name, version, pool_path, control_stanza, blob_sha256, blob_md5, size_bytes, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, NOW())
		ON CONFLICT (repository_id, distribution, component, architecture, package_name, version) DO UPDATE
		SET pool_path = EXCLUDED.pool_path,
		    control_stanza = EXCLUDED.control_stanza,
		    blob_sha256 = EXCLUDED.blob_sha256,
		    blob_md5 = EXCLUDED.blob_md5,
		    size_bytes = EXCLUDED.size_bytes,
		    created_at = NOW()
	`, p.ID, p.RepositoryID, p.Distribution, p.Component, p.Architecture, p.PackageName, p.Version, p.PoolPath, p.ControlStanza, p.BlobSHA256, p.BlobMD5, p.SizeBytes)
	if err != nil {
		return fmt.Errorf("upsert apt package: %w", err)
	}
	return nil
}

// ListAPTPackages возвращает все .deb пакеты репозитория для пересборки индексов.
func (db *PostgresDB) ListAPTPackages(ctx context.Context, repoID uuid.UUID) ([]APTPackage, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT id, repository_id, distribution, component, architecture, package_name, version, pool_path, control_stanza, blob_sha256, blob_md5, size_bytes, created_at
		FROM apt_packages
		WHERE repository_id = $1
		ORDER BY distribution ASC, component ASC, architecture ASC, package_name ASC, version ASC
	`, repoID)
	if err != nil {
		return nil, fmt.Errorf("list apt packages: %w", err)
	}
	defer rows.Close()

	var list []APTPackage
	for rows.Next() {
		var p APTPackage
		if err := rows.Scan(&p.ID, &p.RepositoryID, &p.Distribution, &p.Component, &p.Architecture, &p.PackageName, &p.Version, &p.PoolPath, &p.ControlStanza, &p.BlobSHA256, &p.BlobMD5, &p.SizeBytes, &p.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan apt package: %w", err)
		}
		list = append(list, p)
	}
	return list, rows.Err()
}

// GetAPTPackageByPoolPath находит .deb пакет по относительному пути в пуле (`pool/main/f/foo/foo_1.0_amd64.deb`).
func (db *PostgresDB) GetAPTPackageByPoolPath(ctx context.Context, repoID uuid.UUID, poolPath string) (*APTPackage, error) {
	row := db.Pool.QueryRow(ctx, `
		SELECT id, repository_id, distribution, component, architecture, package_name, version, pool_path, control_stanza, blob_sha256, blob_md5, size_bytes, created_at
		FROM apt_packages
		WHERE repository_id = $1 AND pool_path = $2
		LIMIT 1
	`, repoID, poolPath)

	var p APTPackage
	err := row.Scan(&p.ID, &p.RepositoryID, &p.Distribution, &p.Component, &p.Architecture, &p.PackageName, &p.Version, &p.PoolPath, &p.ControlStanza, &p.BlobSHA256, &p.BlobMD5, &p.SizeBytes, &p.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrArtifactNotFound
		}
		return nil, fmt.Errorf("get apt package by pool path: %w", err)
	}
	return &p, nil
}

// SaveAPTReleaseIndex сохраняет сгенерированные и GPG-подписанные индексы APT.
func (db *PostgresDB) SaveAPTReleaseIndex(ctx context.Context, idx *APTReleaseIndex) error {
	_, err := db.Pool.Exec(ctx, `
		INSERT INTO apt_release_indexes (repository_id, distribution, component, architecture, packages_plain, packages_gz, release_plain, release_gpg, inrelease_signed, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, NOW())
		ON CONFLICT (repository_id, distribution, component, architecture) DO UPDATE
		SET packages_plain = EXCLUDED.packages_plain,
		    packages_gz = EXCLUDED.packages_gz,
		    release_plain = EXCLUDED.release_plain,
		    release_gpg = EXCLUDED.release_gpg,
		    inrelease_signed = EXCLUDED.inrelease_signed,
		    updated_at = NOW()
	`, idx.RepositoryID, idx.Distribution, idx.Component, idx.Architecture, idx.PackagesPlain, idx.PackagesGz, idx.ReleasePlain, idx.ReleaseGPG, idx.InReleaseSigned)
	if err != nil {
		return fmt.Errorf("save apt release index: %w", err)
	}
	return nil
}

// GetAPTReleaseIndex возвращает индексные файлы для указанного дистрибутива, компонента и архитектуры.
func (db *PostgresDB) GetAPTReleaseIndex(ctx context.Context, repoID uuid.UUID, dist, comp, arch string) (*APTReleaseIndex, error) {
	row := db.Pool.QueryRow(ctx, `
		SELECT repository_id, distribution, component, architecture, packages_plain, packages_gz, release_plain, release_gpg, inrelease_signed, updated_at
		FROM apt_release_indexes
		WHERE repository_id = $1 AND distribution = $2 AND component = $3 AND architecture = $4
		LIMIT 1
	`, repoID, dist, comp, arch)

	var idx APTReleaseIndex
	err := row.Scan(&idx.RepositoryID, &idx.Distribution, &idx.Component, &idx.Architecture, &idx.PackagesPlain, &idx.PackagesGz, &idx.ReleasePlain, &idx.ReleaseGPG, &idx.InReleaseSigned, &idx.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrArtifactNotFound
		}
		return nil, fmt.Errorf("get apt release index: %w", err)
	}
	return &idx, nil
}

// GetAPTReleaseByDist возвращает первый доступный индекс для дистрибутива (для файлов Release / InRelease / Release.gpg).
func (db *PostgresDB) GetAPTReleaseByDist(ctx context.Context, repoID uuid.UUID, dist string) (*APTReleaseIndex, error) {
	row := db.Pool.QueryRow(ctx, `
		SELECT repository_id, distribution, component, architecture, packages_plain, packages_gz, release_plain, release_gpg, inrelease_signed, updated_at
		FROM apt_release_indexes
		WHERE repository_id = $1 AND distribution = $2
		ORDER BY updated_at DESC
		LIMIT 1
	`, repoID, dist)

	var idx APTReleaseIndex
	err := row.Scan(&idx.RepositoryID, &idx.Distribution, &idx.Component, &idx.Architecture, &idx.PackagesPlain, &idx.PackagesGz, &idx.ReleasePlain, &idx.ReleaseGPG, &idx.InReleaseSigned, &idx.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrArtifactNotFound
		}
		return nil, fmt.Errorf("get apt release by dist: %w", err)
	}
	return &idx, nil
}

// SaveRPMPackage сохраняет метаданные .rpm пакета с проверкой правила immutability.
func (db *PostgresDB) SaveRPMPackage(ctx context.Context, p *RPMPackage, isImmutable bool) error {
	if p.ID == uuid.Nil {
		p.ID = uuid.New()
	}

	if isImmutable {
		_, err := db.Pool.Exec(ctx, `
			INSERT INTO rpm_packages (id, repository_id, name, epoch, version, release, arch, summary, description, filename, blob_sha256, size_bytes, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, NOW())
		`, p.ID, p.RepositoryID, p.Name, p.Epoch, p.Version, p.Release, p.Arch, p.Summary, p.Description, p.Filename, p.BlobSHA256, p.SizeBytes)
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return domain.ErrArtifactAlreadyExists
			}
			return fmt.Errorf("insert immutable rpm package: %w", err)
		}
		return nil
	}

	_, err := db.Pool.Exec(ctx, `
		INSERT INTO rpm_packages (id, repository_id, name, epoch, version, release, arch, summary, description, filename, blob_sha256, size_bytes, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, NOW())
		ON CONFLICT (repository_id, name, epoch, version, release, arch) DO UPDATE
		SET summary = EXCLUDED.summary,
		    description = EXCLUDED.description,
		    filename = EXCLUDED.filename,
		    blob_sha256 = EXCLUDED.blob_sha256,
		    size_bytes = EXCLUDED.size_bytes,
		    created_at = NOW()
	`, p.ID, p.RepositoryID, p.Name, p.Epoch, p.Version, p.Release, p.Arch, p.Summary, p.Description, p.Filename, p.BlobSHA256, p.SizeBytes)
	if err != nil {
		return fmt.Errorf("upsert rpm package: %w", err)
	}
	return nil
}

// ListRPMPackages возвращает все .rpm пакеты репозитория для генерации repodata/primary.xml.gz.
func (db *PostgresDB) ListRPMPackages(ctx context.Context, repoID uuid.UUID) ([]RPMPackage, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT id, repository_id, name, epoch, version, release, arch, summary, description, filename, blob_sha256, size_bytes, created_at
		FROM rpm_packages
		WHERE repository_id = $1
		ORDER BY name ASC, version ASC, release ASC
	`, repoID)
	if err != nil {
		return nil, fmt.Errorf("list rpm packages: %w", err)
	}
	defer rows.Close()

	var list []RPMPackage
	for rows.Next() {
		var p RPMPackage
		if err := rows.Scan(&p.ID, &p.RepositoryID, &p.Name, &p.Epoch, &p.Version, &p.Release, &p.Arch, &p.Summary, &p.Description, &p.Filename, &p.BlobSHA256, &p.SizeBytes, &p.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan rpm package: %w", err)
		}
		list = append(list, p)
	}
	return list, rows.Err()
}

// GetRPMPackageByFilename находит .rpm пакет по имени файла.
func (db *PostgresDB) GetRPMPackageByFilename(ctx context.Context, repoID uuid.UUID, filename string) (*RPMPackage, error) {
	row := db.Pool.QueryRow(ctx, `
		SELECT id, repository_id, name, epoch, version, release, arch, summary, description, filename, blob_sha256, size_bytes, created_at
		FROM rpm_packages
		WHERE repository_id = $1 AND filename = $2
		LIMIT 1
	`, repoID, filename)

	var p RPMPackage
	err := row.Scan(&p.ID, &p.RepositoryID, &p.Name, &p.Epoch, &p.Version, &p.Release, &p.Arch, &p.Summary, &p.Description, &p.Filename, &p.BlobSHA256, &p.SizeBytes, &p.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrArtifactNotFound
		}
		return nil, fmt.Errorf("get rpm package by filename: %w", err)
	}
	return &p, nil
}

// SaveRPMRepoMetadata сохраняет сгенерированные и GPG-подписанные метаданные repodata/.
func (db *PostgresDB) SaveRPMRepoMetadata(ctx context.Context, meta *RPMRepoMetadata) error {
	_, err := db.Pool.Exec(ctx, `
		INSERT INTO rpm_repo_metadata (repository_id, repomd_xml, repomd_asc, primary_xml_gz, primary_sha256, updated_at)
		VALUES ($1, $2, $3, $4, $5, NOW())
		ON CONFLICT (repository_id) DO UPDATE
		SET repomd_xml = EXCLUDED.repomd_xml,
		    repomd_asc = EXCLUDED.repomd_asc,
		    primary_xml_gz = EXCLUDED.primary_xml_gz,
		    primary_sha256 = EXCLUDED.primary_sha256,
		    updated_at = NOW()
	`, meta.RepositoryID, meta.RepomdXML, meta.RepomdAsc, meta.PrimaryXMLGz, meta.PrimarySHA256)
	if err != nil {
		return fmt.Errorf("save rpm repo metadata: %w", err)
	}
	return nil
}

// GetRPMRepoMetadata возвращает метаданные repodata/ для репозитория.
func (db *PostgresDB) GetRPMRepoMetadata(ctx context.Context, repoID uuid.UUID) (*RPMRepoMetadata, error) {
	row := db.Pool.QueryRow(ctx, `
		SELECT repository_id, repomd_xml, repomd_asc, primary_xml_gz, primary_sha256, updated_at
		FROM rpm_repo_metadata
		WHERE repository_id = $1
		LIMIT 1
	`, repoID)

	var m RPMRepoMetadata
	err := row.Scan(&m.RepositoryID, &m.RepomdXML, &m.RepomdAsc, &m.PrimaryXMLGz, &m.PrimarySHA256, &m.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrArtifactNotFound
		}
		return nil, fmt.Errorf("get rpm repo metadata: %w", err)
	}
	return &m, nil
}

const gcAdvisoryLockID int64 = 782341905

// TryAcquireGCLock пытается захватить распределенную блокировку PostgreSQL для сборщика мусора.
func (db *PostgresDB) TryAcquireGCLock(ctx context.Context) (bool, error) {
	var acquired bool
	err := db.Pool.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, gcAdvisoryLockID).Scan(&acquired)
	if err != nil {
		return false, fmt.Errorf("acquire gc advisory lock: %w", err)
	}
	return acquired, nil
}

// ReleaseGCLock освобождает распределенную блокировку PostgreSQL.
func (db *PostgresDB) ReleaseGCLock(ctx context.Context) {
	_, _ = db.Pool.Exec(ctx, `SELECT pg_advisory_unlock($1)`, gcAdvisoryLockID)
}

// GetReferencedBlobDigests собирает множество всех активных SHA-256 дайджестов из всех существующих таблиц модулей.
func (db *PostgresDB) GetReferencedBlobDigests(ctx context.Context) (map[string]struct{}, error) {
	// Кандидаты пар (таблица, колонка) по всем форматам артефактов
	type tableCol struct {
		table  string
		column string
	}
	candidates := []tableCol{
		{"oci_manifests", "digest"},
		{"npm_packages", "blob_sha256"},
		{"npm_versions", "blob_sha256"},
		{"pypi_packages", "blob_sha256"},
		{"pypi_files", "blob_sha256"},
		{"nuget_packages", "blob_sha256"},
		{"helm_charts", "digest_sha256"},
		{"helm_charts", "blob_sha256"},
		{"maven_artifacts", "blob_sha256"},
		{"apt_packages", "blob_sha256"},
		{"rpm_packages", "blob_sha256"},
	}

	// Базовый запрос по общей таблице привязок (охватывает Raw и все модули, вызывающие LinkArtifactToRepository)
	subqueries := []string{
		`SELECT a.storage_path AS digest FROM repository_artifacts ra JOIN artifacts a ON a.id = ra.artifact_id`,
	}

	// Проверяем через information_schema, какие из таблиц и колонок реально существуют в текущей схеме БД
	for _, c := range candidates {
		var exists bool
		err := db.Pool.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1
				FROM information_schema.columns
				WHERE table_schema = 'public'
				  AND table_name = $1
				  AND column_name = $2
			)
		`, c.table, c.column).Scan(&exists)
		if err != nil {
			return nil, fmt.Errorf("check schema for %s.%s: %w", c.table, c.column, err)
		}
		if exists {
			subqueries = append(subqueries, fmt.Sprintf(`SELECT %s AS digest FROM %s`, c.column, c.table))
		}
	}

	query := fmt.Sprintf(`
		SELECT DISTINCT digest FROM (
			%s
		) AS refs
		WHERE digest IS NOT NULL AND digest <> ''
	`, strings.Join(subqueries, "\n\t\t\tUNION\n\t\t\t"))

	rows, err := db.Pool.Query(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("query referenced blob digests: %w", err)
	}
	defer rows.Close()

	refs := make(map[string]struct{})
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, fmt.Errorf("scan referenced digest: %w", err)
		}
		refs[strings.ToLower(strings.TrimSpace(d))] = struct{}{}
	}
	return refs, rows.Err()
}

// DeleteOrphanArtifactRecords удаляет из таблицы artifacts записи, на которые больше нет ссылок в repository_artifacts.
func (db *PostgresDB) DeleteOrphanArtifactRecords(ctx context.Context, sha256List []string) (int64, error) {
	if len(sha256List) == 0 {
		return 0, nil
	}
	tag, err := db.Pool.Exec(ctx, `
		DELETE FROM artifacts a
		WHERE a.storage_path = ANY($1)
		  AND NOT EXISTS (
		      SELECT 1 FROM repository_artifacts ra WHERE ra.artifact_id = a.id
		  )
	`, sha256List)
	if err != nil {
		return 0, fmt.Errorf("delete orphan artifact records: %w", err)
	}
	return tag.RowsAffected(), nil
}

// UpdateRepositoryGroupMembers обновляет упорядоченный список участников виртуального репозитория (group).
func (db *PostgresDB) UpdateRepositoryGroupMembers(ctx context.Context, key string, memberKeys []string) error {
	if memberKeys == nil {
		memberKeys = []string{}
	}
	tag, err := db.Pool.Exec(ctx, `
		UPDATE repositories
		SET group_member_keys = $1, updated_at = NOW()
		WHERE key = $2 AND type = 'group'
	`, memberKeys, key)
	if err != nil {
		return fmt.Errorf("update repository group members: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrRepositoryNotFound
	}
	return nil
}
